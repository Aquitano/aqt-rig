package validate_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/validate"
)

func TestMain(m *testing.M) {
	os.Exit(rigtest.Run(m, "")) //nolint:forbidigo // A test binary has no main to return the code to.
}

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
	report, err := validate.Run(t.Context(), secrets.Tools{Home: t.TempDir(), Repo: "base"}, nil)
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
			{Target: "~/.gitconfig", Text: []any{"[user]\n\temail = ", rigtest.Env("GIT_EMIAL"), "\n"}},
			{Target: "~/.npmrc", Text: []any{rigtest.Env("GIT_EMAIL")}},
		}}},
	})
	report, err := validate.Run(t.Context(), secrets.Tools{Home: t.TempDir(), Repo: repo, Getenv: os.Getenv, Environ: os.Environ()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []validate.Problem{{File: "base/rig.ts", Line: 4, Message: "GIT_EMIAL is not in .env.schema, so Varlock gives it no value; profiles lin, mac read it; did you mean GIT_EMAIL? help: aqt-rig env add GIT_EMIAL"}}
	if report.Unchecked != "" {
		t.Skipf("varlock did not run: %s", report.Unchecked)
	}
	if !reflect.DeepEqual(report.Problems, want) {
		t.Errorf("problems = %+v, want %+v", report.Problems, want)
	}
}

// A sensitive value in a step's env is a problem on the line of the call, once, with the profiles
// that put it there; the same value in a file's content is none.
func TestASensitiveValueOutsideAFilesContentIsAProblemOnTheLineOfTheCall(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "rig.yaml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".env.schema"), []byte("NPM_TOKEN=x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rigtest.Write(t, repo, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}, "mac": {OS: config.Mac, Use: []string{"base"}}},
		Modules: []rigtest.Module{{
			Dir:     "base",
			Files:   []rigtest.File{{Target: "~/.npmrc", Text: []any{"token=", rigtest.Env("NPM_TOKEN"), "\n"}}},
			Install: []rigtest.Step{{Name: "login", Run: `npm login --token "$TOKEN"`, Env: map[string]any{"TOKEN": rigtest.Env("NPM_TOKEN")}}},
		}},
	})
	report, err := validate.Run(t.Context(), secrets.Tools{Home: t.TempDir(), Repo: repo, Getenv: os.Getenv, Environ: os.Environ()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Unchecked != "" {
		t.Skipf("varlock did not run: %s", report.Unchecked)
	}
	want := []validate.Problem{{File: "base/rig.ts", Line: 4, Message: "env.NPM_TOKEN is sensitive, so it may go only into a file's content; profiles lin, mac put it there"}}
	if !reflect.DeepEqual(report.Problems, want) {
		t.Errorf("problems = %+v, want %+v", report.Problems, want)
	}
}

// An undeclared value a step's env reads is offered as a public one at every use, since one
// declaration serves them all and a sensitive one would fail the step at the next validate.
func TestAnUndeclaredValueOutsideContentIsOfferedAsPublic(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	for name, text := range map[string]string{"rig.yaml": "", ".env.schema": "OTHER=x\n"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rigtest.Write(t, repo, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}},
		Modules: []rigtest.Module{{
			Dir:     "base",
			Files:   []rigtest.File{{Target: "~/.port", Text: []any{rigtest.Env("PORT")}}},
			Install: []rigtest.Step{{Name: "login", Run: `echo "$PORT"`, Env: map[string]any{"PORT": rigtest.Env("PORT")}}},
		}},
	})
	report, err := validate.Run(t.Context(), secrets.Tools{Home: t.TempDir(), Repo: repo, Getenv: os.Getenv, Environ: os.Environ()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Unchecked != "" {
		t.Skipf("varlock did not run: %s", report.Unchecked)
	}
	if len(report.Problems) != 2 {
		t.Fatalf("problems = %+v, want one per use", report.Problems)
	}
	for _, p := range report.Problems {
		if !strings.Contains(p.Message, "aqt-rig env add --public PORT") {
			t.Errorf("line %d does not offer a public declaration: %s", p.Line, p.Message)
		}
	}
}

// validate loads the values as apply would, so a value that breaks its type, a value Varlock could
// not read as its type included, is a problem on the line Varlock takes: the last that sets it in
// .env.local, else the line of .env.schema. One run of Varlock serves every profile. A function
// that fails on this machine, as exec() of a password manager does in CI, is no problem of the
// repo, nor is a value made of it, nor a function a plugin that did not load here would give. A
// call that fails everywhere is, and so is forEnv(), since aqt-rig sets no current environment.
func TestAnInvalidValueIsCheckedOnTheLineThatSetsIt(t *testing.T) {
	repo := t.TempDir()
	files := map[string]string{
		"rig.yaml":    "",
		".env.schema": "# @defaultSensitive=false\n# ---\n# @type=enum(ssh, openpgp)\nGIT_SIGNING_FORMAT=openpgp\n# @type=number\nPORT=1\n# @sensitive\nTOKEN=exec(`false`)\n# @sensitive\nBEARER=\"Bearer ${TOKEN}\"\n# @type=number\nCOST='$5'\nALIAS=fallback($TOKN, \"none\")\nLEVEL=fallback(verbose)\nVAULT=op(\"op://dev/token\")\n# @sensitive @required=forEnv(devbox)\nNOTE=exec(`false`)\n",
		".env.local":  "GIT_SIGNING_FORMAT=ssh\nGIT_SIGNING_FORMAT=x509\nPORT=bad\n",
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rigtest.Write(t, repo, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}, "mac": {OS: config.Mac, Use: []string{"base"}}},
		Modules:  []rigtest.Module{{Dir: "base", Files: []rigtest.File{{Target: "~/.editor", Text: []any{rigtest.Env("EDITOR")}}}}},
	})
	report, err := validate.Run(t.Context(), secrets.Tools{Home: t.TempDir(), Repo: repo, Getenv: os.Getenv, Environ: os.Environ()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Unchecked != "" {
		t.Skipf("varlock did not run: %s", report.Unchecked)
	}
	want := []validate.Problem{
		{File: ".env.local", Line: 2, Message: "GIT_SIGNING_FORMAT: Current value is not in list of possible values"},
		{File: ".env.local", Line: 3, Message: "PORT: Unable to coerce string to number"},
		{File: ".env.schema", Line: 12, Message: "COST: Unable to coerce string to number"},
		{File: ".env.schema", Line: 13, Message: "ALIAS: the value is invalid"},
		{File: ".env.schema", Line: 14, Message: "LEVEL: the value is invalid"},
		{File: ".env.schema", Line: 17, Message: "NOTE: the value is invalid"},
		{File: "base/rig.ts", Line: 4, Message: "EDITOR is not in .env.schema, so Varlock gives it no value; profiles lin, mac read it; help: aqt-rig env add EDITOR"},
	}
	if !reflect.DeepEqual(report.Problems, want) {
		t.Errorf("problems = %+v, want %+v", report.Problems, want)
	}
}

// A repo from before 0.8.0 kept what the machines of a profile share in .env.<profile>, which
// Varlock read through the @currentEnv=$RIG_PROFILE header, and one machine's override in
// .env.<profile>.local. aqt-rig supports neither, so each is a problem that says where its values go,
// named as the disk spells it. Profiles named local and schema have no such file, since .env.local
// and .env.schema are files of their own, and a folder is no values file.
func TestAValuesFileOfAProfileIsAProblemThatSaysWhereItsValuesGo(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".env.lin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"rig.yaml":          "",
		".env.schema":       "# @currentEnv=$RIG_PROFILE\n# ---\nRIG_PROFILE=\n",
		".env.DEVBOX":       "BASH_DEFAULT_TIMEOUT_MS=600000\n",
		".env.devbox.local": "EDITOR_COMMAND=nvim\n",
		".env.local":        "EDITOR_COMMAND=vi\n",
		".env.example":      "EDITOR_COMMAND=\n",
	} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	linux := rigtest.Profile{OS: config.Linux, Use: []string{"base"}}
	profiles := map[string]rigtest.Profile{"devbox": linux, "local": linux, "schema": linux, "lin": linux}
	rigtest.Write(t, repo, rigtest.Config{Profiles: profiles, Modules: []rigtest.Module{{Dir: "base"}}})
	want := []validate.Problem{
		{File: ".env.DEVBOX", Message: "aqt-rig no longer supports .env.<profile> files; pass each value in it as an argument to a module that profile devbox calls in rig.ts, then delete the file"},
		{File: ".env.devbox.local", Message: "aqt-rig no longer supports .env.<profile>.local files; move each value in it into .env.local, which rig.ts reads as env.NAME, or into an argument of a module that profile devbox calls in rig.ts, then delete the file"},
		{File: ".env.schema", Line: 1, Message: "aqt-rig no longer gives Varlock RIG_PROFILE or supports .env.<profile> files; move their values into module arguments in rig.ts, delete this line and the RIG_PROFILE item, and write @optional for a value that @required=forEnv() asked only of one profile"},
	}
	if got := validateWithoutVarlock(t, repo); !reflect.DeepEqual(got, want) {
		t.Errorf("problems = %+v, want %+v", got, want)
	}
}

// The port of a real config hit both: a .env.schema that a .env.* rule ignores, and a build
// output that a folder's own .gitignore ignores inside an unchanged() folder. Each holds every
// unattended run back while it is there, and no commit takes it to another machine.
func TestAnInputThatGitIgnoresIsAProblemThatNamesTheRule(t *testing.T) {
	repo := t.TempDir()
	write := func(file, text string) {
		t.Helper()
		path := filepath.Join(repo, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("rig.yaml", "")
	write(".gitignore", ".rig/\n.env.*\n")
	write("common/imgup/.gitignore", "/imgup\n")
	write("common/imgup/main.go", "package main\n")
	rigtest.Write(t, repo, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}},
		Modules:  []rigtest.Module{{Dir: "base", Install: []rigtest.Step{{Name: "imgup", Run: "true", Unchanged: "common/imgup"}}}},
	})
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "-m", "config"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	write(".env.schema", "EDITOR=vi\n")
	write("common/imgup/imgup", "built\n")
	report, err := validate.Run(t.Context(), secrets.Tools{Home: t.TempDir(), Repo: repo, Getenv: func(string) string { return "" }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	const then = " and not in HEAD, so no other machine gets it, and an unattended run here holds back until it is committed or removed"
	want := []validate.Problem{
		{File: ".env.schema", Message: "ignored by .gitignore:2 (.env.*)" + then},
		{File: "common/imgup/imgup", Message: "ignored by common/imgup/.gitignore:1 (/imgup)" + then},
	}
	if !reflect.DeepEqual(report.Problems, want) {
		t.Errorf("problems = %+v, want %+v", report.Problems, want)
	}
}

// tsc finds "aqt-rig" through the paths of tsconfig.json, but Node, which runs an extension, does
// not, so an extension that imports or re-exports it fails on every run. Node erases an import of
// types alone before it resolves anything, and never loads a declaration file.
func TestAnExtensionThatImportsTheBareHelperNameIsAProblem(t *testing.T) {
	repo := t.TempDir()
	for name, text := range map[string]string{
		"rig.yaml":                          "",
		"extensions/changelog/index.ts":     "import type { Status } from \"aqt-rig\";\nimport { readEvent } from \"aqt-rig\";\n",
		"extensions/changelog/lib/fmt.ts":   "export * from \"aqt-rig\";\n",
		"extensions/changelog/augment.d.ts": "import \"aqt-rig\";\n",
		"extensions/notify/index.ts":        "import { readEvent } from \"../../.rig/aqt-rig.ts\";\n",
		"extensions/notify/README.md":       "import { readEvent } from \"aqt-rig\";\n",
		"modules/aqt-rig-is-fine-here.ts":   "import { env } from \"aqt-rig\";\n",
	} {
		path := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rigtest.Write(t, repo, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}},
		Modules:  []rigtest.Module{{Dir: "base"}},
	})
	const fails = `imports "aqt-rig", which tsc finds through the paths of tsconfig.json and Node does not, so the extension fails on every run; import `
	want := []validate.Problem{
		{File: "extensions/changelog/index.ts", Line: 2, Message: fails + `"../../.rig/aqt-rig.ts" instead`},
		{File: "extensions/changelog/lib/fmt.ts", Line: 1, Message: fails + `"../../../.rig/aqt-rig.ts" instead`},
	}
	if got := validateWithoutVarlock(t, repo); !reflect.DeepEqual(got, want) {
		t.Errorf("problems = %+v, want %+v", got, want)
	}
}

// committedRepo writes files and a rig.ts with profiles into a new git repo, commits them all and
// then writes after, which stay untracked.
func committedRepo(t *testing.T, files map[string]string, profiles map[string]rigtest.Profile, after ...string) string {
	t.Helper()
	repo := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range files {
		write(name, text)
	}
	rigtest.Write(t, repo, rigtest.Config{Profiles: profiles, Modules: []rigtest.Module{{Dir: "base"}}})
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A", "-f"}, {"-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "-m", "config"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	for _, name := range after {
		write(name, "EDITOR=nano\n")
	}
	return repo
}

func validateWithoutVarlock(t *testing.T, repo string) []validate.Problem {
	t.Helper()
	report, err := validate.Run(t.Context(), secrets.Tools{Home: t.TempDir(), Repo: repo, Getenv: func(string) string { return "" }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return report.Problems
}

// A repo from an older example may track .env.local, so the last commit already took this
// machine's values to the remote.
func TestATrackedLocalValuesFileIsAProblem(t *testing.T) {
	repo := committedRepo(t,
		map[string]string{"rig.yaml": "", ".gitignore": ".rig/\n", ".env.schema": "EDITOR=vi\n", ".env.local": "EDITOR=vi\n"},
		map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}})
	want := []validate.Problem{
		{File: ".env.local", Message: ".env.local holds this machine's values and git tracks it, so the next commit takes them to the remote; run git rm --cached .env.local, which keeps the file here, and add .env.local to .gitignore"},
	}
	if got := validateWithoutVarlock(t, repo); !reflect.DeepEqual(got, want) {
		t.Errorf("problems = %+v, want %+v", got, want)
	}
}

// On a filesystem that ignores case, Varlock reads .env.local through the file git tracks as
// .ENV.local, which an ignore rule for the lower-case name does not untrack.
func TestAValuesFileIsJudgedAsTheDiskSpellsIt(t *testing.T) {
	probe := filepath.Join(t.TempDir(), "Case")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(probe), "case")); err != nil {
		t.Skip("this filesystem tells case apart")
	}
	repo := committedRepo(t,
		map[string]string{"rig.yaml": "", ".gitignore": ".env.local\n.rig/\n", ".ENV.local": "EDITOR=vi\n"},
		map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}})
	got := validateWithoutVarlock(t, repo)
	if len(got) != 1 || got[0].File != ".ENV.local" || !strings.Contains(got[0].Message, "git rm --cached .ENV.local") {
		t.Errorf("problems = %+v, want .ENV.local as tracked", got)
	}
}

// .env.local needs no profile, so it is checked even when rig.ts builds none.
func TestAValuesFileGitDoesNotIgnoreIsAProblemWhenNoProfileBuilds(t *testing.T) {
	repo := committedRepo(t, map[string]string{"rig.yaml": "", ".gitignore": ".rig/\n"}, nil, ".env.local")
	if err := os.WriteFile(filepath.Join(repo, "rig.ts"), []byte("throw new Error(\"broken\");\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := validate.Problem{File: ".env.local", Message: ".env.local holds this machine's values and git does not ignore it, so a commit could take them to the remote; add .env.local to .gitignore"}
	if got := validateWithoutVarlock(t, repo); !slices.Contains(got, want) {
		t.Errorf("problems = %+v, want %+v among them", got, want)
	}
}

// An unattended run holds back only on a file on disk that HEAD does not hold, so neither a
// committed schema that is no longer in the index nor an empty ignored folder is a problem.
func TestAnIgnoredInputThatHEADHoldsOrThatIsAnEmptyFolderIsNoProblem(t *testing.T) {
	repo := t.TempDir()
	write := func(file, text string) {
		t.Helper()
		path := filepath.Join(repo, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("rig.yaml", "")
	write(".env.schema", "EDITOR=vi\n")
	write("common/imgup/main.go", "package main\n")
	rigtest.Write(t, repo, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}},
		Modules:  []rigtest.Module{{Dir: "base", Install: []rigtest.Step{{Name: "imgup", Run: "true", Unchanged: "common/imgup"}}}},
	})
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "-m", "config"}, {"rm", "-q", "--cached", ".env.schema"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	write(".gitignore", ".rig/\n.env.*\n/common/imgup/build/\n")
	if err := os.MkdirAll(filepath.Join(repo, "common", "imgup", "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	report, err := validate.Run(t.Context(), secrets.Tools{Home: t.TempDir(), Repo: repo, Getenv: func(string) string { return "" }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Problems) != 0 {
		t.Errorf("problems = %+v, want none", report.Problems)
	}
}
