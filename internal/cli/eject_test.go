package cli_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestEjectCopiesTheModuleAndPointsTheImportsAtIt(t *testing.T) {
	f := exampleRepo(t)
	f.version = "1.2.3 (commit 0123abc, built 2026-12-01T10:00:00Z)"
	out := f.expect(0, "--repo", f.repo, "eject", "agents")
	for _, file := range []string{"modules/agents.ts", "lib/agents/index.ts", "lib/agents/adapter.ts", "lib/agents/adapters/opencode.ts"} {
		if !strings.Contains(out, file) {
			t.Errorf("eject did not name %s:\n%s", file, out)
		}
	}
	if module := mustRead(t, filepath.Join(f.repo, "modules", "agents.ts")); !strings.Contains(module, `from "../lib/agents/index.ts"`) {
		t.Errorf("modules/agents.ts still imports the built-in module:\n%s", module)
	}
	index := filepath.Join(f.repo, "lib", "agents", "index.ts")
	if copied := mustRead(t, index); !strings.HasPrefix(copied, "// Copied from aqt-rig 1.2.3, module agents ") || !strings.Contains(copied, "export function agents(") {
		t.Errorf("lib/agents/index.ts:\n%s", copied)
	}
	f.expect(0, "--repo", f.repo, "validate")
	if strings.Contains(f.err.String(), "eject") {
		t.Errorf("validate says the module differs right after eject:\n%s", f.err.String())
	}

	if code := f.run("--repo", f.repo, "eject", "agents"); code != 1 || !strings.Contains(f.err.String(), "lib/agents is there already") {
		t.Errorf("a second eject: exit %d, stderr:\n%s", code, f.err.String())
	}

	older := regexp.MustCompile(`module agents [0-9a-f]+\.`).ReplaceAllString(mustRead(t, index), "module agents 000000000000.")
	if err := os.WriteFile(index, []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	f.expect(0, "--repo", f.repo, "validate")
	if !strings.Contains(f.err.String(), "lib/agents came from aqt-rig 1.2.3, ") || !strings.Contains(f.err.String(), "the agents module built into this aqt-rig differs from it") {
		t.Errorf("validate does not say the module differs:\n%s", f.err.String())
	}
}
