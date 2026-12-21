package rigts

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Aquitano/aqt-rig/internal/rigdata"
	"github.com/Aquitano/aqt-rig/internal/state"
)

type agentSchema struct {
	name, url, key string
}

var agentSchemas = []agentSchema{
	{"claude", "https://www.schemastore.org/claude-code-settings.json", "cleanupPeriodDays"},
	{"codex", "https://learn.chatgpt.com/docs/config-schema.json", "model_provider"},
}

const (
	schemaLimit    = 1 << 20
	schemaInterval = 24 * time.Hour
	// tsc --watch misses a watched file that changes during its first compile.
	schemaDelay = 10 * time.Second
)

// The TypeScript module already holds both schemas. Only extend it with checked
// JSON data. A response, a reference or a config file must never pick a URL.
func (s agentSchema) read(r io.Reader) (jsontext.Value, error) {
	data, err := io.ReadAll(io.LimitReader(r, schemaLimit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s settings schema: %w", s.name, err)
	}
	if len(data) > schemaLimit {
		return nil, fmt.Errorf("%s settings schema exceeds %d bytes", s.name, schemaLimit)
	}
	var doc struct {
		Type       string                    `json:"type"`
		Properties map[string]jsontext.Value `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse %s settings schema: %w", s.name, err)
	}
	if doc.Type != "object" || doc.Properties[s.key].Kind() != '{' || doc.Properties["model"].Kind() != '{' {
		return nil, fmt.Errorf("unexpected %s settings schema", s.name)
	}
	return data, nil
}

func (s agentSchema) fetch(ctx context.Context, client *http.Client) (jsontext.Value, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return nil, fmt.Errorf("request %s settings schema: %w", s.name, err)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch %s settings schema: %w", s.name, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch %s settings schema: %s", s.name, res.Status)
	}
	return s.read(res.Body)
}

type schemaCache struct {
	agentSchema
	file     string
	modified time.Time
}

func (s *schemaCache) load() []byte {
	info, err := os.Lstat(s.file)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(s.file)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	data, err := s.read(f)
	if err != nil {
		return nil
	}
	s.modified = info.ModTime()
	return data
}

func agentSchemaTypes(project *rigdata.Project, home string, files []string) {
	if os.Getenv("AQT_RIG_AGENT_SCHEMAS") == "pinned" || os.Getenv("CI") != "" || !filepath.IsAbs(home) {
		return
	}
	dir := filepath.Join(state.Open(home).Dir(), "schemas")
	var installed []*schemaCache
	for _, s := range agentSchemas {
		if !slices.Contains(files, "lib/agents/schemas/"+s.name+".ts") {
			continue
		}
		cache := &schemaCache{agentSchema: s, file: filepath.Join(dir, s.name+".json")}
		installed = append(installed, cache)
		project.Watched = append(project.Watched, filepath.ToSlash(cache.file))
		if data := cache.load(); data != nil {
			project.Text += fmt.Sprintf("declare module \"aqt-rig\" { interface AgentSchemas { %s: %s } }\n", s.name, data)
		}
	}
	if len(installed) == 0 || os.Getenv(rigdata.Once) == "1" {
		return
	}
	// TypeScript never sees a watched file whose folder is made later.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		client := schemaClient()
		for wait := schemaDelay; ; wait = time.Hour {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			for _, cache := range installed {
				_ = cache.refresh(ctx, client)
			}
		}
	}()
	stop := project.Close
	project.Close = func() {
		cancel()
		<-done
		if stop != nil {
			stop()
		}
	}
}

func schemaClient() *http.Client {
	return &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (s *schemaCache) refresh(ctx context.Context, client *http.Client) error {
	if age := time.Since(s.modified); age >= 0 && age < schemaInterval {
		return nil
	}
	data, err := s.fetch(ctx, client)
	if err != nil {
		return err
	}
	if err := data.Canonicalize(); err != nil {
		return fmt.Errorf("encode %s settings schema: %w", s.name, err)
	}
	if err := state.WriteFile(s.file, data); err != nil {
		return fmt.Errorf("save %s settings schema: %w", s.name, err)
	}
	s.modified = time.Now()
	return nil
}
