package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
)

type heartbeat struct {
	Slots           int          `json:"slots"`
	Reserve         float64      `json:"reserve"`
	OnBattery       bool         `json:"onBattery"`
	Sample          sample       `json:"sample"`
	TurnstashID     string       `json:"turnstashId,omitempty"`
	Active          []string     `json:"active"`
	Offers          []offer      `json:"offers"`
	ConfigHead      *string      `json:"configHead,omitempty"`
	Inventory       *[]inventory `json:"inventory,omitempty"`
	InventoryError  string       `json:"inventoryError,omitempty"`
	InventoryDigest string       `json:"inventoryDigest,omitempty"`
	Version         string       `json:"workerVersion,omitempty"`
}

// label fits text to the hub's rule for a label: 1 to 200 UTF-16 code units once JavaScript's trim has removed
// the white space around it. It returns the text as the hub stores it, clipped to fit, and whether it fit unclipped.
func label(text string) (string, bool) {
	text = strings.TrimFunc(text, jsSpace)
	units := 0
	for i, r := range text {
		if units += utf16.RuneLen(r); units > 200 {
			return strings.TrimRightFunc(text[:i], jsSpace), false
		}
	}
	return text, text != ""
}

// JavaScript's trim removes U+FEFF and keeps U+0085, the reverse of unicode.IsSpace.
func jsSpace(r rune) bool {
	return r == '\uFEFF' || r != '\u0085' && unicode.IsSpace(r)
}

type reply struct {
	Cancel          []string `json:"cancel"`
	Reserved        bool     `json:"reserved"`
	Queued          *bool    `json:"queued"`
	InventoryDigest string   `json:"inventoryDigest"`
	ClaimWait       int      `json:"claimWait"`
}

// A hub that holds a claim open, or leaves out queued, expects a claim after every heartbeat.
func (r reply) idle() bool {
	return r.Reserved || (r.ClaimWait == 0 && r.Queued != nil && !*r.Queued)
}

type offer struct {
	Project string `json:"project"`
	Task    string `json:"task"`
	Head    string `json:"head"`
	Timeout int    `json:"timeout"`
	Fetch   bool   `json:"fetch"`
}

type assignment struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Task    string `json:"task"`
	Commit  string `json:"commit"`
	Patch   []byte `json:"patch"`
}

type claimRequest struct {
	RequestID string `json:"requestId"`
	Wait      int    `json:"wait,omitempty"`
}

type part struct {
	Log        string `json:"log"`
	Sequence   int    `json:"sequence"`
	Publishing bool   `json:"publishing"`
}

type outcome string

const (
	succeeded outcome = "succeeded"
	failed    outcome = "failed"
	cancelled outcome = "cancelled"
	timedOut  outcome = "timed-out"
)

type completion struct {
	State    outcome `json:"state"`
	ExitCode int     `json:"exitCode"`
	Error    *string `json:"error"`
}

type client struct {
	url, token string
}

var httpClient = &http.Client{
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Retries reuse the exact claim ID or log sequence even when only the reply was lost.
func (c client) post(ctx context.Context, path string, body, result any, retries int) error {
	data, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	for i := 0; ; i++ {
		retry, err := c.send(ctx, path, data, result)
		if !retry || i == retries {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After((250 * time.Millisecond) << i):
		}
	}
}

func (c client) send(ctx context.Context, path string, data []byte, result any) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/api/worker/"+path, bytes.NewReader(data))
	if err != nil {
		return false, fmt.Errorf("prepare %s: %w", path, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return true, fmt.Errorf("send %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if code := resp.StatusCode; code < 200 || code >= 300 {
		err := fmt.Errorf("%s: %s", path, resp.Status)
		var failure struct{ Error string }
		if raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10)); json.Unmarshal(raw, &failure) == nil && failure.Error != "" {
			err = fmt.Errorf("%w: %s", err, failure.Error)
		}
		return code == 429 || code >= 500, err
	}
	if result == nil {
		return false, nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 6<<20))
	if err != nil {
		return true, fmt.Errorf("read %s: %w", path, err)
	}
	if err := json.Unmarshal(raw, result); err != nil {
		return false, fmt.Errorf("decode %s: %w", path, err)
	}
	return false, nil
}

func (c client) claim(ctx context.Context, requestID string, wait int) (*assignment, error) {
	var job *assignment
	if err := c.post(ctx, "claim", claimRequest{RequestID: requestID, Wait: wait}, &job, 2); err != nil {
		return nil, err
	}
	if job != nil && (!jobID.MatchString(job.ID) || !commitID.MatchString(job.Commit) || len(job.Patch) > 4<<20) {
		return nil, errors.New("invalid job ID, commit or patch size")
	}
	return job, nil
}
