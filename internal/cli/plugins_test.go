package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
)

// pluginRepo is a repo whose one plugin writes ~/.note for every profile and refuses a file at
// the path refused.
func pluginRepo(t *testing.T, refused string) *fixture {
	t.Helper()
	f := setup(t)
	system, err := config.CurrentOS()
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "rig.ts", `import { plugin, profile, rig } from "aqt-rig";

const notes = plugin({
  name: "notes",
  profile(m) {
    m.text("~/.note", "from a plugin\n");
  },
  file(file, plan) {
    if (file.target === "`+refused+`") plan.problem("is not allowed");
  },
});

export default rig({ plugins: [notes], profiles: { main: profile("`+string(system)+`", () => {}) }, default: { `+string(system)+`: "main" } });
`)
	return f
}

func TestApplyMakesAPluginsCallsAndWhyNamesThePlugin(t *testing.T) {
	t.Parallel()
	f := pluginRepo(t, "~/.other")
	f.expect(0, "--repo", f.repo, "apply")
	if got := mustRead(t, filepath.Join(f.home, ".note")); got != "from a plugin\n" {
		t.Errorf("~/.note holds %q", got)
	}
	want := "file ~/.note\n  at      rig.ts:6:11\n  plugin  notes\n"
	if out := f.expect(0, "--repo", f.repo, "why", "~/.note"); !strings.Contains(out, want) {
		t.Errorf("why ~/.note:\n%s\nwant it to hold:\n%s", out, want)
	}
}

func TestAPluginsProblemStopsValidateAndApply(t *testing.T) {
	t.Parallel()
	f := pluginRepo(t, "~/.note")
	want := "rig.ts:6: profile main: plugin notes: file ~/.note: is not allowed\n"
	if code := f.run("--repo", f.repo, "validate"); code != 1 || f.out.String() != want {
		t.Errorf("validate: exit %d, printed:\n%s%s", code, f.out.String(), f.err.String())
	}
	if code := f.run("--repo", f.repo, "apply"); code == 0 || !strings.Contains(f.err.String(), "plugin notes: file ~/.note: is not allowed") {
		t.Errorf("apply: exit %d, printed:\n%s%s", code, f.out.String(), f.err.String())
	}
	if exists(f.home, ".note") {
		t.Error("apply wrote ~/.note")
	}
}
