package report_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/report"
	"github.com/Aquitano/aqt-rig/internal/status"
)

// TestOracleReports sends each report to the server the question names.
func TestOracleReports(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var question struct {
		Sent []struct {
			URL, TokenFile, Version string
			Event                   report.Event
			Source                  report.Source
			Body                    string
		}
		Uncollected []struct{ ID, Version, Why string }
	}
	if err := json.Unmarshal(in, &question); err != nil {
		t.Fatal(err)
	}
	var answer struct{ Errors, Uncollected []string }
	for _, sent := range question.Sent {
		token, err := report.ReadToken(sent.TokenFile)
		if err == nil {
			err = report.Send(context.Background(), &http.Client{}, report.Report{
				URL: sent.URL, Token: token, Event: sent.Event, Source: sent.Source, Version: sent.Version, Body: []byte(sent.Body),
			})
		}
		text := ""
		if err != nil {
			text = err.Error()
		}
		answer.Errors = append(answer.Errors, text)
	}
	for _, u := range question.Uncollected {
		body, err := json.MarshalIndent(status.Uncollected{
			SchemaVersion: status.SchemaVersion, Machine: status.Sender{ID: u.ID, AqtRigVersion: u.Version}, Error: u.Why,
		}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		answer.Uncollected = append(answer.Uncollected, string(body)+"\n")
	}
	out, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
