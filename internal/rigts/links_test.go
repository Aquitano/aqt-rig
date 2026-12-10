package rigts_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

func TestTheLibraryIsNeverWrittenThroughALinkInsideRigLib(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	write(t, root, "rig.yaml", "")
	if err := links.Make(filepath.Join(root, ".rig", "lib", "agents", "adapters"), outside); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	if err := rigts.WriteLib(root, "1.2.3"); err == nil {
		t.Error("WriteLib wrote through a link that leads out of .rig/lib")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("the library was written outside the repo: %v", entries)
	}

	clean := t.TempDir()
	write(t, clean, "rig.yaml", "")
	written := filepath.Join(t.TempDir(), "old.ts")
	write(t, filepath.Dir(written), "old.ts", "// Written by aqt-rig 1.0.0 from the library built into it, for an editor and tsc.\n")
	stale := filepath.Join(clean, ".rig", "lib", "agents", "old.ts")
	if err := os.MkdirAll(filepath.Dir(stale), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(written, stale); err != nil {
		t.Logf("this machine cannot make a file link, so the cleanup case is not checked: %v", err)
		return
	}
	if err := rigts.WriteLib(clean, "1.2.3"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stale); err != nil {
		t.Errorf("the cleanup removed a link aqt-rig never wrote: %v", err)
	}
}

func TestAddRefusesALinkedFolderBeforeItWritesAnything(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	write(t, root, "rig.yaml", "")
	write(t, root, "modules/agents.ts", "import { agents } from \"aqt-rig/agents\";\n")
	if err := links.Make(filepath.Join(root, "lib"), outside); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	if _, err := rigts.Add(t.Context(), root, "agents", "1.2.3"); err == nil || !strings.Contains(err.Error(), "lib is a link") {
		t.Errorf("Add = %v, want it to refuse lib", err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("add wrote outside the repo: %v", entries)
	}
	if module, _ := os.ReadFile(filepath.Join(root, "modules", "agents.ts")); !strings.Contains(string(module), `from "aqt-rig/agents"`) {
		t.Errorf("add rewrote an import before it refused:\n%s", module)
	}
}

func TestAddReadsAFileWithTopLevelAwait(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	write(t, root, "modules/agents.ts", "import { agents } from \"aqt-rig/agents\";\n")
	write(t, root, "bin/render.ts", "const data = await Promise.resolve(1);\nconsole.log(data);\n")
	if _, err := rigts.Add(t.Context(), root, "agents", "1.2.3"); err != nil {
		t.Fatalf("Add on a repo with a top-level await: %v", err)
	}
	if module, _ := os.ReadFile(filepath.Join(root, "modules", "agents.ts")); !strings.Contains(string(module), `from "../lib/agents/index.ts"`) {
		t.Errorf("modules/agents.ts:\n%s", module)
	}
}

func TestAddRewritesOnlyImportsAndNamesWhatItLeft(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	write(t, root, "modules/agents.ts", `import { agents } from "aqt-rig/agents";
export { opencode } from 'aqt-rig/agents/adapters/opencode';
const lazy = import("aqt-rig/agents/adapters/codex");
const name = "aqt-rig/agents";
const text = 'import "aqt-rig/agents"';
import"aqt-rig/agents/adapters/claude";
import { type Adapter } from "aqt-rig/agents";
const later = import(`+"`aqt-rig/agents`"+`);
import type { AgentOptions } from "aqt-rig/agents";
export type {
  Adapter as AgentAdapter,
} from 'aqt-rig/agents/adapter';
const typeText = 'import type { Adapter } from "aqt-rig/agents"';
const tpl = `+"`"+`
import type { A } from "aqt-rig/agents"
`+"`"+`;
export type N = number
// copy this: from "aqt-rig/agents"
import type from "aqt-rig/agents/adapters/codex";
import type { Url }
  from "aqt-rig/agents/adapter";
import type
from "aqt-rig/agents/adapters/opencode";
const joined = import("aqt-rig/agents" + "/adapters/codex");
`)
	done, err := rigts.Add(t.Context(), root, "agents", "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	want := `import { agents } from "../lib/agents/index.ts";
export { opencode } from '../lib/agents/adapters/opencode.ts';
const lazy = import("../lib/agents/adapters/codex.ts");
const name = "aqt-rig/agents";
const text = 'import "aqt-rig/agents"';
import"../lib/agents/adapters/claude.ts";
import { type Adapter } from "../lib/agents/index.ts";
const later = import(` + "`../lib/agents/index.ts`" + `);
import type { AgentOptions } from "../lib/agents/index.ts";
export type {
  Adapter as AgentAdapter,
} from '../lib/agents/adapter.ts';
const typeText = 'import type { Adapter } from "aqt-rig/agents"';
const tpl = ` + "`" + `
import type { A } from "aqt-rig/agents"
` + "`" + `;
export type N = number
// copy this: from "aqt-rig/agents"
import type from "../lib/agents/adapters/codex.ts";
import type { Url }
  from "../lib/agents/adapter.ts";
import type
from "../lib/agents/adapters/opencode.ts";
const joined = import("aqt-rig/agents" + "/adapters/codex");
`
	if got, _ := os.ReadFile(filepath.Join(root, "modules", "agents.ts")); string(got) != want {
		t.Errorf("modules/agents.ts:\n%s\nwant:\n%s", got, want)
	}
	if !slices.Equal(done.Untouched, []string{"modules/agents.ts:4", "modules/agents.ts:5", "modules/agents.ts:13", "modules/agents.ts:15", "modules/agents.ts:18", "modules/agents.ts:24"}) {
		t.Errorf("untouched %v, want the strings, the comment and the computed import() that only hold the name", done.Untouched)
	}
}

func TestAddCountsAllLineBreaksAndRefusesUnquotedSpecifiers(t *testing.T) {
	for _, c := range []struct {
		name, in, want string
	}{
		{
			"U+2028 right before an import at the end of a file",
			"// a\u2028b\nimport { agents } from \"aqt-rig/agents\";\n",
			"// a\u2028b\nimport { agents } from \"../lib/agents/index.ts\";\n",
		},
		{
			"U+2028 earlier in the file",
			"// a\u2028b\nimport { agents } from \"aqt-rig/agents\";\nexport const x = 1;\n",
			"// a\u2028b\nimport { agents } from \"../lib/agents/index.ts\";\nexport const x = 1;\n",
		},
		{
			"CRLF, lone CR and U+2029 line breaks",
			"// crlf\r\n// cr\r// ps\u2029import { agents } from \"aqt-rig/agents\";\r\n",
			"// crlf\r\n// cr\r// ps\u2029import { agents } from \"../lib/agents/index.ts\";\r\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, "rig.yaml", "")
			write(t, root, "modules/agents.ts", c.in)
			done, err := rigts.Add(t.Context(), root, "agents", "1.2.3")
			if err != nil {
				t.Fatalf("Add: %v", err)
			}
			if len(done.Untouched) > 0 {
				t.Errorf("untouched = %v, want none", done.Untouched)
			}
			if got, _ := os.ReadFile(filepath.Join(root, "modules", "agents.ts")); string(got) != c.want {
				t.Errorf("modules/agents.ts = %q, want %q", got, c.want)
			}
		})
	}

	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	write(t, root, "modules/agents.ts", "import { agents } from \"\\x61qt-rig/agents\";\n")
	if _, err := rigts.Add(t.Context(), root, "agents", "1.2.3"); err == nil || !strings.Contains(err.Error(), "modules/agents.ts") {
		t.Errorf("Add on escaped specifier = %v, want an error naming modules/agents.ts", err)
	}
}

func TestTheLibraryIsNeverWrittenThroughALinkWithinTheRepo(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	write(t, root, "other/claude.ts", "mine\n")
	if err := links.Make(filepath.Join(root, ".rig", "lib", "agents", "adapters"), filepath.Join(root, "other")); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	if err := rigts.WriteLib(root, "1.2.3"); err == nil || !strings.Contains(err.Error(), ".rig/lib/agents/adapters is a link") {
		t.Errorf("WriteLib = %v, want it to refuse the link", err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "other", "claude.ts")); err != nil || string(data) != "mine\n" {
		t.Errorf("a file the link leads to was overwritten or removed: %q, %v", data, err)
	}
}

func TestAWriteNeverTakesAFileBesideItsTarget(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	beside := fmt.Sprintf(".rig/lib/agents/.index.ts.%d", os.Getpid())
	write(t, root, beside, "unrelated\n")
	if err := rigts.WriteLib(root, "1.2.3"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(beside))); err != nil || string(data) != "unrelated\n" {
		t.Errorf("the write took a file beside its target: %q, %v", data, err)
	}
}

func TestAddKeepsTheModeOfAFileItRewrites(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps no executable bit")
	}
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	write(t, root, "modules/agents.ts", "import { agents } from \"aqt-rig/agents\";\n")
	module := filepath.Join(root, "modules", "agents.ts")
	if err := os.Chmod(module, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := rigts.Add(t.Context(), root, "agents", "1.2.3"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(module)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("modules/agents.ts mode %v, want 0755", info.Mode().Perm())
	}
}
