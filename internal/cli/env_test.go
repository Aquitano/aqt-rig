package cli_test

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/rigtest"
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
	for _, args := range [][]string{{"NPM_TOKEN"}, {"MODELS_KEY", "--from", "op://Machines/Models/key"}} {
		if out := f.expect(0, append([]string{"--repo", f.repo, "env", "add"}, args...)...); !strings.Contains(out, "which git does not ignore here yet") {
			t.Errorf("env add %v in a checkout that does not ignore .env.local:\n%s", args, out)
		}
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

const (
	onePasswordHeader = "# @plugin(@varlock/1password-plugin@2.0.7)\n# @initOp(token=$OP_TOKEN, allowAppAuth=true)\n"
	opToken           = "# A 1Password service account token. Leave it empty where the 1Password app is unlocked by a person.\n# @optional @sensitive @type=opServiceAccountToken\nOP_TOKEN=\n"
)

// The first value from 1Password sets up Varlock's plugin and says what each machine needs; the
// next one only adds its value, and a name already declared changes nothing.
func TestEnvAddFromSetsUpOnePasswordOnce(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.configure = serveVarlock(f, http.StatusOK, "")
	first := f.expect(0, "--repo", f.repo, "env", "add", "MODELS_KEY", "--from", "op://Machines/Models/key")
	second := f.expect(0, "--repo", f.repo, "env", "add", "MODELS_OTP", "--public", "--from", "op://Machines/Model Keys/login/code?attribute=otp")
	schema := filepath.Join(f.repo, secrets.Schema)
	want := mustRead(t, schema)
	if again := f.expect(0, "--repo", f.repo, "env", "add", "MODELS_KEY", "--from", "op://Machines/Other/key"); !strings.Contains(again, "MODELS_KEY: already in .env.schema, so --from changed nothing") {
		t.Errorf("env add --from of a declared name said:\n%s", again)
	}
	if !strings.HasSuffix(want, "\n"+onePasswordHeader+"# ---\n\n"+opToken+"\n# @sensitive\nMODELS_KEY=op(\"op://Machines/Models/key\")\n\n# @sensitive=false\nMODELS_OTP=op(\"op://Machines/Model Keys/login/code?attribute=otp\")\n") || mustRead(t, schema) != want {
		t.Errorf(".env.schema:\n%s", mustRead(t, schema))
	}
	needs := "Each machine needs the 1Password app"
	if !strings.Contains(first, "MODELS_KEY: declared in .env.schema, sensitive, and Varlock reads its value from 1Password") || !strings.Contains(first, needs) || strings.Contains(second, needs) || strings.Contains(first+second, "asks for a value") {
		t.Errorf("env add --from said:\n%s%s", first, second)
	}
}

// What the plugin says may name the item, so apply says how to unlock 1Password instead.
func TestApplySaysWhen1PasswordGaveNoValue(t *testing.T) {
	t.Parallel()
	f := setup(t)
	bin := t.TempDir()
	fakeVarlock(t, bin, 1, `{"config":{"NPM_AUTH_TOKEN":{"isSensitive":true},"GIT_EMAIL":{"isSensitive":false}},"errors":{"configItems":{"NPM_AUTH_TOKEN":"op(): 1Password app authorization prompt dismissed by user","GIT_EMAIL":"error resolving value: Error: 1Password CLI error - could not read secret 'op://Machines/git/email'"}}}`)
	f.env["PATH"] = bin
	f.write(f.repo, secrets.Schema, "NPM_AUTH_TOKEN=op(\"op://Machines/npm/token\")\n# @sensitive=false\nGIT_EMAIL=op(\"op://Machines/git/email\")\n")
	f.setFile(npmrcWithToken)
	f.setFile(rigtest.File{Target: "~/.gitconfig", Text: []any{"email=", rigtest.Env("GIT_EMAIL"), "\n"}})
	out := f.expect(0, "--repo", f.repo, "apply", "--dry-run")
	if !strings.Contains(out, "NPM_AUTH_TOKEN could not be read from 1Password; unlock its app") || !strings.Contains(out, "GIT_EMAIL could not be read from 1Password") || !strings.Contains(out, "see the values warning") || strings.Contains(out, "Machines/git") {
		t.Errorf("apply while 1Password is locked:\n%s", out)
	}
}

// An owner's 1Password plugin stays as it is, at any version and among other decorators.
func TestEnvAddFromKeepsTheOwnersPlugin(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.configure = serveVarlock(f, http.StatusOK, "")
	owned := "# @defaultSensitive=false @plugin(@varlock/1password-plugin@2.0.5)\n# @initOp(allowAppAuth=true)\n# ---\nA=1\n"
	f.write(f.repo, secrets.Schema, owned)
	f.expect(0, "--repo", f.repo, "env", "add", "MODELS_KEY", "--from", "op://Machines/Models/key")
	if got := mustRead(t, filepath.Join(f.repo, secrets.Schema)); got != owned+"\n# @sensitive\nMODELS_KEY=op(\"op://Machines/Models/key\")\n" {
		t.Errorf(".env.schema:\n%s", got)
	}
}

// A schema without a # --- line gets a header above the comments of its first item, in its own
// line endings, and an OP_TOKEN it declares already is not declared again. Prose that mentions the
// plugin does not load it.
func TestEnvAddFromGivesASchemaWithoutAHeaderOne(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.configure = serveVarlock(f, http.StatusOK, "")
	f.write(f.repo, secrets.Schema, "# See @plugin(@varlock/1password-plugin@2.0.7)\r\n# @sensitive=false\r\nA=1\r\nOP_TOKEN=\r\n")
	f.expect(0, "--repo", f.repo, "env", "add", "MODELS_KEY", "--from", "op://Machines/Models/key")
	want := onePasswordHeader + "# ---\n\n# See @plugin(@varlock/1password-plugin@2.0.7)\n# @sensitive=false\nA=1\nOP_TOKEN=\n\n# @sensitive\nMODELS_KEY=op(\"op://Machines/Models/key\")\n"
	if got := mustRead(t, filepath.Join(f.repo, secrets.Schema)); got != strings.ReplaceAll(want, "\n", "\r\n") {
		t.Errorf(".env.schema:\n%q", got)
	}
}

// A reference env add cannot write into a quoted Varlock string is wrong usage, and since a wrong
// one may be a pasted secret, the error never quotes it.
func TestEnvAddFromRefusesAReferenceWithoutQuotingIt(t *testing.T) {
	t.Parallel()
	f := setup(t)
	for _, ref := range []string{
		"", "s3cr3t", "https://example.test/s3cr3t/key", "op://Machines/s3cr3t", "op://Machines/s3cr3t/a/b/c", "op://Machines//s3cr3t",
		"op://Machines/s3cr3t/key?attribute=totp", "op://Machines/s3cr3t/\"key", "op://Machines/s3cr3t/k\\ey", "op://Machines/s3cr3t/$key",
		"op://Machines/s3cr3t/`key`", "op://Machines/s3cr3t/k\ney",
	} {
		f.expect(2, "--repo", f.repo, "--json", "env", "add", "MODELS_KEY", "--from", ref)
		if exists(f.repo, secrets.Schema) || strings.Contains(f.err.String()+f.out.String(), "s3cr3t") {
			t.Errorf("env add --from %q wrote a schema or printed the reference: %s%s", ref, f.err.String(), f.out.String())
		}
	}
}
