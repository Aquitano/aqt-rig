package cli_test

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// env add declares names without a value, sensitive unless --public, in a schema it starts with
// the example's header, and leaves a name the schema already declares as it is.
func TestEnvAddDeclaresNamesWithoutAValue(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.configure = serveVarlock(f, http.StatusOK, "")
	f.expect(0, "--repo", f.repo, "env", "add", "NPM_TOKEN")
	f.expect(0, "--repo", f.repo, "env", "add", "GIT_EMAIL", "--public")
	f.expect(0, "--repo", f.repo, "env", "add", "NPM_TOKEN", "--public")
	schema := mustRead(t, filepath.Join(f.repo, secrets.Schema))
	if !strings.HasPrefix(schema, "# Every value rig.ts reads as env.NAME.") || !strings.HasSuffix(schema, "\n# ---\n\n# @sensitive\nNPM_TOKEN=\n\n# @sensitive=false\nGIT_EMAIL=\n") {
		t.Errorf(".env.schema:\n%s", schema)
	}
	if exists(f.repo, secrets.Local) {
		t.Errorf("env add wrote %s", secrets.Local)
	}
}

// A schema that is a link may point outside the repo, so env add refuses to write through it.
func TestEnvAddRefusesALinkedSchema(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.configure = serveVarlock(f, http.StatusOK, "")
	outside := filepath.Join(t.TempDir(), "schema")
	f.write(filepath.Dir(outside), "schema", "A=\n")
	if err := os.Symlink(outside, filepath.Join(f.repo, secrets.Schema)); err != nil {
		t.Skip("this system makes no file links:", err)
	}
	f.expect(1, "--repo", f.repo, "env", "add", "NPM_TOKEN")
	if mustRead(t, outside) != "A=\n" {
		t.Errorf("env add wrote through a linked .env.schema: %q", mustRead(t, outside))
	}
}

// A line inside a value that spans lines declares nothing, so its name is added.
func TestEnvAddReadsALineInsideAMultiLineValueAsPartOfIt(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.configure = serveVarlock(f, http.StatusOK, "")
	schema := "# @defaultSensitive=false\n# ---\nNOTE=\"\"\"\nTOKEN=inside\n\"\"\"\nPATH_END=\"a\\\\\"\nKEY=inside\n\"\nLIST=[\n  \"a\",\n]\nKEPT=x\n"
	f.write(f.repo, secrets.Schema, schema)
	for _, name := range []string{"TOKEN", "KEY", "KEPT", "TOKEN"} {
		f.expect(0, "--repo", f.repo, "env", "add", name)
	}
	if got := mustRead(t, filepath.Join(f.repo, secrets.Schema)); got != schema+"\n# @sensitive\nTOKEN=\n\n# @sensitive\nKEY=\n" {
		t.Errorf(".env.schema:\n%s", got)
	}
}

// In a checkout whose .gitignore does not cover .env.local, env add says so instead of
// claiming git ignores it.
func TestEnvAddSaysWhenGitDoesNotIgnoreTheLocalValues(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.configure = serveVarlock(f, http.StatusOK, "")
	if out, err := exec.Command("git", "-C", f.repo, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if out := f.expect(0, "--repo", f.repo, "env", "add", "NPM_TOKEN"); !strings.Contains(out, "which git does not ignore here yet") {
		t.Errorf("env add in a checkout that does not ignore .env.local:\n%s", out)
	}
}

// Without Varlock, env add downloads the one aqt-rig pins.
func TestEnvAddDownloadsAMissingVarlock(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.configure = serveVarlock(f, http.StatusOK, "")
	skipWithInstalledVarlock(f)
	if out := f.expect(0, "--repo", f.repo, "env", "add", "NPM_TOKEN"); !exists(ownVarlock(f), "") {
		t.Errorf("env add did not download Varlock:\n%s", out)
	}
}

// env add never takes a value, so an agent may run it.
func TestEnvAddRefusesAValue(t *testing.T) {
	t.Parallel()
	f := setup(t)
	for _, args := range [][]string{{"NPM_TOKEN=npm_example"}, {"NPM_TOKEN", "npm_example"}, {"NPM_TOKEN", "--npm_example"}, {"bad-npm_example"}} {
		f.expect(2, append([]string{"--repo", f.repo, "--json", "env", "add"}, args...)...)
		if exists(f.repo, secrets.Schema) || exists(f.repo, secrets.Local) || strings.Contains(f.err.String()+f.out.String(), "npm_example") {
			t.Errorf("env add took or printed a value: %s%s", f.err.String(), f.out.String())
		}
	}
}
