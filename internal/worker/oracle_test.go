package worker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// oracle reads the questions of a Rust test and writes the answers it gets for them.
func oracle[Q, A any](t *testing.T, answer func(Q) A) {
	t.Helper()
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	data, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var questions Q
	if err := json.Unmarshal(data, &questions); err != nil {
		t.Fatal(err)
	}
	if data, err = json.Marshal(answer(questions)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

type configQuestions struct {
	File    string   `json:"file"`
	Home    string   `json:"home"`
	Configs []string `json:"configs"`
}

type normalized struct {
	settings
	Jobs string `json:"jobs"`
}

// TestOracleConfigs answers with what each config means, or null for one the worker refuses.
func TestOracleConfigs(t *testing.T) {
	oracle(t, func(q configQuestions) []*normalized {
		answers := make([]*normalized, len(q.Configs))
		for i, config := range q.Configs {
			cfg, err := parse([]byte(config), q.File, q.Home)
			if err != nil {
				continue
			}
			for _, p := range cfg.Projects {
				for task, job := range p.Jobs {
					job.Timeout = new(job.seconds())
					p.Jobs[task] = job
				}
			}
			answers[i] = &normalized{cfg, cfg.jobs}
		}
		return answers
	})
}

type wireQuestions struct {
	Heartbeats  []json.RawMessage `json:"heartbeats"`
	Claims      []json.RawMessage `json:"claims"`
	Parts       []json.RawMessage `json:"parts"`
	Completions []json.RawMessage `json:"completions"`
	Inventories []json.RawMessage `json:"inventories"`
	Replies     []string          `json:"replies"`
	Outputs     []string          `json:"outputs"`
	Assignments []string          `json:"assignments"`
	Texts       []string          `json:"texts"`
}

type labelAnswer struct {
	Text string `json:"text"`
	Fits bool   `json:"fits"`
}

type replyAnswer struct {
	reply
	Idle bool `json:"idle"`
}

type wireAnswers struct {
	Heartbeats  []heartbeat    `json:"heartbeats"`
	Claims      []claimRequest `json:"claims"`
	Parts       []part         `json:"parts"`
	Completions []completion   `json:"completions"`
	Digests     []string       `json:"digests"`
	Replies     []*replyAnswer `json:"replies"`
	Outputs     []*bool        `json:"outputs"`
	Assignments []*assignment  `json:"assignments"`
	Refused     []bool         `json:"refused"`
	Labels      []labelAnswer  `json:"labels"`
	Errors      []string       `json:"errors"`
}

// TestOracleWire answers with the JSON the Go worker sends for the same values, and with what it reads in the Hub's bodies.
func TestOracleWire(t *testing.T) {
	oracle(t, func(q wireQuestions) wireAnswers {
		out := wireAnswers{
			Heartbeats: build[heartbeat](t, q.Heartbeats), Claims: build[claimRequest](t, q.Claims),
			Parts: build[part](t, q.Parts), Completions: build[completion](t, q.Completions),
		}
		ends := map[outcome]outcome{"success": succeeded, "failure": failed, "cancel": cancelled, "timeout": timedOut}
		for i := range out.Completions {
			out.Completions[i].State = ends[out.Completions[i].State]
		}
		for _, items := range build[[]inventory](t, q.Inventories) {
			update := heartbeat{Inventory: &items}
			(&worker{}).digestInventory(&update)
			out.Digests = append(out.Digests, update.InventoryDigest)
		}
		for _, body := range q.Replies {
			var r reply
			if err := json.Unmarshal([]byte(body), &r); err != nil {
				out.Replies = append(out.Replies, nil)
				continue
			}
			out.Replies = append(out.Replies, &replyAnswer{r, r.idle()})
		}
		for _, body := range q.Outputs {
			var r struct{ Cancel bool }
			if err := json.Unmarshal([]byte(body), &r); err != nil {
				out.Outputs = append(out.Outputs, nil)
				continue
			}
			out.Outputs = append(out.Outputs, &r.Cancel)
		}
		for _, body := range q.Assignments {
			job, err := claimed(t, body)
			out.Assignments, out.Refused = append(out.Assignments, job), append(out.Refused, err != nil)
		}
		for _, text := range q.Texts {
			clipped, fits := label(text)
			out.Labels, out.Errors = append(out.Labels, labelAnswer{clipped, fits}), append(out.Errors, short(text))
		}
		return out
	})
}

func build[T any](t *testing.T, messages []json.RawMessage) []T {
	t.Helper()
	built := make([]T, len(messages))
	for i, values := range messages {
		fill(t, values, reflect.ValueOf(&built[i]).Elem())
	}
	return built
}

// fill sets the fields of a struct in their order, so the Rust test never says what they are called in JSON.
func fill(t *testing.T, data json.RawMessage, into reflect.Value) {
	t.Helper()
	if into.Kind() == reflect.Pointer && string(data) != "null" {
		into.Set(reflect.New(into.Type().Elem()))
		into = into.Elem()
	}
	isStruct := into.Kind() == reflect.Struct
	if !isStruct && (into.Kind() != reflect.Slice || into.Type().Elem().Kind() != reflect.Struct) {
		if err := json.Unmarshal(data, into.Addr().Interface()); err != nil {
			t.Fatal(err)
		}
		return
	}
	var values []json.RawMessage
	if err := json.Unmarshal(data, &values); err != nil {
		t.Fatal(err)
	}
	if !isStruct {
		into.Set(reflect.MakeSlice(into.Type(), len(values), len(values)))
	} else if len(values) != into.NumField() {
		t.Fatalf("%d values for the %d fields of %s", len(values), into.NumField(), into.Type())
	}
	for i, value := range values {
		if isStruct {
			fill(t, value, into.Field(i))
		} else {
			fill(t, value, into.Index(i))
		}
	}
}

func claimed(t *testing.T, body string) (*assignment, error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		if _, err := rw.Write([]byte(body)); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	return client{url: server.URL}.claim(t.Context(), "request", 0)
}
