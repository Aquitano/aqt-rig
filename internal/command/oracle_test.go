package command_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/command"
)

// TestOracleTools says where programs are found and what environment they get.
func TestOracleTools(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var question struct {
		Home     string
		Env      map[string]string
		Programs []string
		Environ  []string
		Set      map[string]string
	}
	if err := json.Unmarshal(in, &question); err != nil {
		t.Fatal(err)
	}
	getenv := func(name string) string { return question.Env[name] }
	path := command.ToolPath(question.Home, getenv)
	found := []string{}
	for _, program := range question.Programs {
		at, _ := command.Find(program, path, getenv)
		found = append(found, at)
	}
	environ := command.WithEnv(question.Environ, question.Set)
	slices.Sort(environ)
	out, err := json.Marshal(map[string]any{"path": path, "found": found, "environ": environ})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
