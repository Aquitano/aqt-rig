package validate_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/validate"
)

func TestARelativeRepoNamesEachFileOnce(t *testing.T) {
	parent := t.TempDir()
	repo := filepath.Join(parent, "base")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "rig.yaml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	rigtest.Write(t, repo, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}},
		Modules:  []rigtest.Module{{Dir: "base", Link: rigtest.Paths{{"~/.a", "a"}}}},
	})
	t.Chdir(parent)
	report, err := validate.Run(t.Context(), secrets.Tools{Home: t.TempDir(), Repo: "base"})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Problems) != 1 || report.Problems[0].File != "base/rig.ts" {
		t.Errorf("problems = %+v, want one on base/rig.ts", report.Problems)
	}
}

func TestATemplateOutsideTheCheckoutIsNamedRelativeToIt(t *testing.T) {
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "rig.yaml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "outside.template"), []byte("{{ NOT_DECLARED }}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rigtest.Write(t, repo, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}},
		Modules:  []rigtest.Module{{Dir: "base", Generate: rigtest.Paths{{"~/.out", "../../outside.template"}}}},
	})
	report, err := validate.Run(t.Context(), secrets.Tools{Home: t.TempDir(), Repo: repo})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Problems) != 1 || report.Problems[0].File != "../outside.template" || report.Problems[0].Line != 1 {
		t.Errorf("problems = %+v, want one on ../outside.template:1", report.Problems)
	}
}
