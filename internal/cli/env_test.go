package cli_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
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
	if out := f.expect(0, "--repo", f.repo, "env", "add", "NPM_TOKEN", "--public"); !strings.Contains(out, "NPM_TOKEN: already in .env.schema, so it stays as it is") {
		t.Errorf("a declared name:\n%s", out)
	}
	schema := mustRead(t, filepath.Join(f.repo, secrets.Schema))
	if !strings.Contains(schema, "# @currentEnv=$RIG_PROFILE\n") || !strings.HasSuffix(schema, "\nRIG_PROFILE=\n\n# @sensitive\nNPM_TOKEN=\n\n# @sensitive=false\nGIT_EMAIL=\n") {
		t.Errorf(".env.schema:\n%s", schema)
	}
	if exists(f.repo, secrets.Local) {
		t.Errorf("env add wrote %s", secrets.Local)
	}
}

// A name the header declares still starts the schema, and a schema that is a link is refused.
func TestEnvAddWritesANewSchemaAndRefusesALinkedOne(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.configure = serveVarlock(f, http.StatusOK, "")
	f.expect(0, "--repo", f.repo, "env", "add", "RIG_PROFILE")
	if !strings.Contains(mustRead(t, filepath.Join(f.repo, secrets.Schema)), "# @currentEnv=$RIG_PROFILE\n") {
		t.Error("env add of a name the header declares wrote no .env.schema")
	}
	outside := filepath.Join(t.TempDir(), "schema")
	f.write(filepath.Dir(outside), "schema", "A=\n")
	if err := os.Remove(filepath.Join(f.repo, secrets.Schema)); err != nil {
		t.Fatal(err)
	}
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
	f.expect(0, "--repo", f.repo, "env", "add", "TOKEN", "KEY", "KEPT", "TOKEN")
	if got := mustRead(t, filepath.Join(f.repo, secrets.Schema)); got != schema+"\n# @sensitive\nTOKEN=\n\n# @sensitive\nKEY=\n" {
		t.Errorf(".env.schema:\n%s", got)
	}
}

// Without Varlock, env add downloads the one aqt-rig pins and names its version and checksum.
func TestEnvAddDownloadsAMissingVarlock(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.configure = serveVarlock(f, http.StatusOK, "")
	skipWithInstalledVarlock(f)
	var sum string
	configure := f.configure
	f.configure = func(sys *cli.System) {
		configure(sys)
		sum = sys.Downloads[secrets.Varlock].SHA256
	}
	out := f.expect(0, "--repo", f.repo, "env", "add", "NPM_TOKEN")
	if !strings.Contains(out, "installed varlock "+secrets.Varlock.Version()+", SHA-256 "+sum+"\n") || !exists(ownVarlock(f), "") {
		t.Errorf("env add did not download Varlock:\n%s", out)
	}
}

// env add never takes a value, so an agent may run it.
func TestEnvAddRefusesAValue(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.expect(2, "--repo", f.repo, "env", "add", "NPM_TOKEN=s3cr3t")
	if exists(f.repo, secrets.Schema) || exists(f.repo, secrets.Local) || strings.Contains(f.err.String()+f.out.String(), "s3cr3t") {
		t.Errorf("env add took a value; stderr: %s", f.err.String())
	}
}
