package validate_test

import (
	"os"
	"path/filepath"
	"reflect"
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

// A value rig.ts reads that .env.schema does not declare is a problem on the line of the call,
// once, with the profiles that read it.
func TestAnUndeclaredValueIsAProblemOnTheLineOfTheCall(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "rig.yaml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".env.schema"), []byte("# @defaultSensitive=false\n# ---\nGIT_EMAIL=me@example.test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rigtest.Write(t, repo, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}, "mac": {OS: config.Mac, Use: []string{"base"}}},
		Modules: []rigtest.Module{{Dir: "base", Files: []rigtest.File{
			{Target: "~/.gitconfig", Text: []any{"[user]\n\temail = ", rigtest.Var("GIT_EMIAL"), "\n"}},
			{Target: "~/.npmrc", Text: []any{rigtest.Secret("GIT_EMAIL")}},
		}}},
	})
	report, err := validate.Run(t.Context(), secrets.Tools{Home: t.TempDir(), Repo: repo, Getenv: os.Getenv, Environ: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	want := []validate.Problem{{File: "base/rig.ts", Line: 4, Message: "GIT_EMIAL is not in .env.schema; profiles lin, mac read it; did you mean GIT_EMAIL?"}}
	if report.Unchecked != "" {
		t.Skipf("varlock did not run: %s", report.Unchecked)
	}
	if !reflect.DeepEqual(report.Problems, want) {
		t.Errorf("problems = %+v, want %+v", report.Problems, want)
	}
}
