package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

// The host's full record can contain credentials and response bodies.
// Decode only the fields needed for the observer's own wire format.
type usage struct {
	RequestID, SessionID, Provider, Model, Alias, ResponseModel string
	Latency, TTFT                                               time.Duration
	Failed, Stream                                              bool
	Failure                                                     struct{ StatusCode int }
	Detail                                                      struct{ InputTokens, OutputTokens, CachedTokens int64 }
}

type measurement struct {
	ID       string `json:"id"`
	Session  string `json:"session,omitempty"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Alias    string `json:"alias,omitempty"`
	Latency  int64  `json:"ms"`
	First    int64  `json:"first,omitempty"`
	Failed   bool   `json:"failed"`
	Code     int    `json:"code,omitempty"`
	Input    int64  `json:"input"`
	Output   int64  `json:"output"`
	Cached   int64  `json:"cached"`
}

type batch struct {
	Records []measurement `json:"records"`
	Dropped uint64        `json:"dropped"`
}

type observer struct {
	inbox   chan measurement
	dropped atomic.Uint64
	stop    context.CancelFunc
}

var label = regexp.MustCompile(`^[[:alnum:]][[:alnum:]._/+():-]{0,159}$`)
var sessionID = regexp.MustCompile(`(?i)^(codex|claude):[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func safeName(s string) string {
	if label.MatchString(s) {
		return s
	}
	return "unknown"
}

func (o *observer) record(raw []byte) {
	var u usage
	if err := json.Unmarshal(raw, &u); err != nil {
		o.dropped.Add(1)
		return
	}
	if u.RequestID == "" {
		u.RequestID = rand.Text()
	}
	model := u.ResponseModel
	if model == "" {
		model = u.Model
	}
	m := measurement{
		ID: digest(u.RequestID), Provider: safeName(u.Provider), Model: safeName(model),
		Latency: max(0, u.Latency.Milliseconds()), Failed: u.Failed,
		Input: max(0, u.Detail.InputTokens), Output: max(0, u.Detail.OutputTokens), Cached: max(0, u.Detail.CachedTokens),
	}
	if sessionID.MatchString(u.SessionID) {
		m.Session = digest(strings.ToLower(u.SessionID))
	}
	if label.MatchString(u.Alias) && u.Alias != model {
		m.Alias = u.Alias
	}
	if u.Failed && u.Failure.StatusCode >= 400 && u.Failure.StatusCode < 600 {
		m.Code = u.Failure.StatusCode
	}
	if !u.Failed && u.Stream && u.TTFT > 0 {
		m.First = max(1, u.TTFT.Milliseconds())
	}
	select {
	case o.inbox <- m:
	default:
		o.dropped.Add(1)
	}
}

func startObserver() (*observer, error) {
	target, err := url.Parse(os.Getenv("RIG_HUB_URL"))
	if err != nil || target.Hostname() == "" || target.User != nil || target.RawQuery != "" || target.Fragment != "" || (target.Path != "" && target.Path != "/") {
		return nil, errors.New("invalid hub origin")
	}
	local := target.Hostname() == "localhost" || target.Hostname() == "127.0.0.1" || target.Hostname() == "::1"
	if target.Scheme != "https" && !(local && target.Scheme == "http") {
		return nil, errors.New("use HTTPS outside loopback")
	}
	target.Path = "/api/router/observe"
	key, err := os.ReadFile(os.Getenv("RIG_HUB_OBSERVER_TOKEN_FILE"))
	if err != nil || len(bytes.TrimSpace(key)) == 0 {
		return nil, errors.New("missing observer token")
	}
	ctx, cancel := context.WithCancel(context.Background())
	o := &observer{inbox: make(chan measurement, 512), stop: cancel}
	go o.forward(ctx, target.String(), strings.TrimSpace(string(key)))
	return o, nil
}

func (o *observer) forward(ctx context.Context, endpoint, key string) {
	client := http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	heartbeat := time.NewTimer(time.Second)
	defer heartbeat.Stop()
	for {
		records := make([]measurement, 0, 64)
		select {
		case <-ctx.Done():
			return
		case first := <-o.inbox:
			records = append(records, first)
		case <-heartbeat.C:
			heartbeat.Reset(20 * time.Second)
		}
		for len(o.inbox) > 0 && len(records) < cap(records) {
			records = append(records, <-o.inbox)
		}
		data, err := json.Marshal(batch{Records: records, Dropped: o.dropped.Load()})
		if err != nil {
			o.dropped.Add(uint64(len(records)))
			continue
		}
		delivered := false
		for attempt := 0; attempt < 2; attempt++ {
			if attempt > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
			if err != nil {
				break
			}
			req.Header.Set("Authorization", "Bearer "+key)
			req.Header.Set("Content-Type", "application/json")
			res, err := client.Do(req)
			if err != nil {
				continue
			}
			_ = res.Body.Close()
			if res.StatusCode == http.StatusNoContent {
				delivered = true
				break
			}
			if res.StatusCode < 500 {
				break
			}
		}
		if !delivered {
			o.dropped.Add(uint64(len(records)))
		}
	}
}
