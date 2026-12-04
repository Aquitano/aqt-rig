// Package report sends this machine's status to the URL machine.yaml names, once after every init,
// sync, apply and upgrade.
package report

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"time"
)

// Event is the command whose run a report follows.
type Event string

const (
	Sync    Event = "sync"
	Apply   Event = "apply"
	Upgrade Event = "upgrade"
	Init    Event = "init"
)

// Source says whether the timer started the run or someone else did.
type Source string

const (
	Scheduled Source = "scheduled"
	Manual    Source = "manual"
)

// Timeout ends a report that takes longer. Nothing retries it: the next run reports again.
const Timeout = 10 * time.Second

// CollectTimeout ends the programs that collecting the status runs, such as the scheduler's,
// when they take longer; the part they concern then says so.
const CollectTimeout = time.Minute

// Report is one POST: the status JSON as the body, and who sends it after which run.
type Report struct {
	URL string
	// Token goes in the Authorization header; empty sends none.
	Token   string
	Event   Event
	Source  Source
	Version string
	Body    []byte
}

// Send posts the report and returns why it failed: no answer within Timeout, or an answer
// other than 2xx. A redirect is an answer other than 2xx, so the token never follows one.
func Send(ctx context.Context, client *http.Client, r Report) error {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.URL, bytes.NewReader(r.Body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "aqt-rig/"+r.Version)
	req.Header.Set("X-Aqt-Rig-Event", string(r.Event))
	req.Header.Set("X-Aqt-Rig-Source", string(r.Source))
	if r.Token != "" {
		req.Header.Set("Authorization", "Bearer "+r.Token)
	}
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirect.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%s answered %s", r.URL, resp.Status)
	}
	return nil
}

// ReadToken reads the first line of the token file. A missing file is no token.
func ReadToken(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the report token: %w", err)
	}
	line, _, _ := strings.Cut(string(data), "\n")
	return strings.TrimSpace(line), nil
}
