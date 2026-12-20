package rigts

import (
	"bytes"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/rigdata"
	"github.com/Aquitano/aqt-rig/internal/state"
)

var updateAgentSchemas = flag.Bool("update-agent-schemas", false, "refresh the agents module's bundled schemas from upstream")

func TestBundledAgentSchemas(t *testing.T) {
	t.Parallel()
	files := shippedFiles("agents")
	for _, s := range agentSchemas {
		name := "schemas/" + s.name + ".ts"
		const prefix = "export type Schema = "
		header, literal, ok := bytes.Cut(files[name], []byte(prefix))
		if !ok {
			t.Fatalf("missing %s schema literal", s.name)
		}
		if *updateAgentSchemas {
			data, err := s.fetch(t.Context(), schemaClient())
			if err != nil {
				t.Fatal(err)
			}
			literal = append(bytes.TrimSpace(data), ';', '\n')
			files[name] = bytes.Join([][]byte{header, literal}, []byte(prefix))
		}
		if _, err := s.read(bytes.NewReader(bytes.TrimSuffix(bytes.TrimSpace(literal), []byte(";")))); err != nil {
			t.Fatal(err)
		}
	}
	if *updateAgentSchemas {
		root := filepath.Join("..", "..", "examples", "config-repo")
		for _, s := range agentSchemas {
			name := "schemas/" + s.name + ".ts"
			if err := os.WriteFile(filepath.Join(root, ModulesFolder, "agents", name), files[name], 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(root, ModulesManifest), exampleManifest(files), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

type schemaTransport func(*http.Request) (*http.Response, error)

func (f schemaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestAgentSchemaRefresh(t *testing.T) {
	t.Parallel()
	const schema = `{"type":"object","properties":{"model":{},"model_provider":{},"fresh_setting":{"type":"number"}}}`
	s := schemaCache{agentSchema: agentSchemas[1], file: filepath.Join(t.TempDir(), "schemas", "codex.json")}
	client := schemaClient()
	calls, status, body := 0, http.StatusOK, schema
	client.Transport = schemaTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != http.MethodGet || req.URL.String() != s.url || req.Body != nil || len(req.Header) != 0 {
			t.Fatalf("unexpected request %v", req)
		}
		return &http.Response{
			StatusCode: status,
			Status:     http.StatusText(status),
			Header:     http.Header{"Location": {"https://example.com/"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})
	if err := s.refresh(t.Context(), client); err != nil {
		t.Fatal(err)
	}
	s = schemaCache{agentSchema: s.agentSchema, file: s.file}
	good := s.load()
	if !bytes.Contains(good, []byte("fresh_setting")) {
		t.Fatalf("missing downloaded key in %s", good)
	}
	if err := s.refresh(t.Context(), client); err != nil || calls != 1 {
		t.Fatalf("fresh cache made %d extra requests: %v", calls-1, err)
	}
	s.modified = time.Now().Add(-25 * time.Hour)
	for _, bad := range []struct {
		status int
		body   string
	}{
		{http.StatusFound, schema},
		{http.StatusServiceUnavailable, schema},
		{http.StatusOK, schema + "; export type Injected = true"},
		{http.StatusOK, strings.Replace(schema, "model_provider", "cleanupPeriodDays", 1)},
		{http.StatusOK, schema + strings.Repeat(" ", schemaLimit)},
	} {
		status, body = bad.status, bad.body
		if err := s.refresh(t.Context(), client); err == nil {
			t.Fatal("accepted a bad response")
		}
		if got, err := os.ReadFile(s.file); err != nil || !bytes.Equal(got, good) {
			t.Fatalf("lost last working schema: %v", err)
		}
	}
	status, body = http.StatusOK, strings.Replace(schema, "fresh_setting", "newer_setting", 1)
	if err := s.refresh(t.Context(), client); err != nil {
		t.Fatal(err)
	}
	if got := s.load(); !bytes.Contains(got, []byte("newer_setting")) {
		t.Fatalf("missing new key in %s", got)
	}
}

func TestAgentSchemaSources(t *testing.T) {
	home := t.TempDir()
	cache := filepath.Join(state.Open(home).Dir(), "schemas", "claude.json")
	if err := state.WriteFile(cache, []byte(`{"type":"object","properties":{"model":{},"cleanupPeriodDays":{},"fresh_setting":{}}}`)); err != nil {
		t.Fatal(err)
	}
	t.Setenv(rigdata.Once, "1")
	for _, tc := range []struct {
		ci, mode, file string
		live           bool
	}{
		{"", "", "lib/agents/schemas/claude.ts", true},
		{"", "pinned", "lib/agents/schemas/claude.ts", false},
		{"true", "", "lib/agents/schemas/claude.ts", false},
		{"", "", "rig.ts", false},
	} {
		t.Setenv("CI", tc.ci)
		t.Setenv("AQT_RIG_AGENT_SCHEMAS", tc.mode)
		var project rigdata.Project
		agentSchemaTypes(&project, home, []string{tc.file})
		if strings.Contains(project.Text, "fresh_setting") != tc.live || (len(project.Watched) > 0) != tc.live || project.Close != nil {
			t.Errorf("unexpected mapper output for %+v: %s, watching %v", tc, project.Text, project.Watched)
		}
	}
}
