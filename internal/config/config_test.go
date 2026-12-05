package config_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

// TestMain is also the child that evaluates rig.ts, since a build starts this test binary again.
func TestMain(m *testing.M) {
	code, child := rigts.Child(os.Args[1:], os.Stdout, os.Stderr)
	if !child {
		code = m.Run()
	}
	os.Exit(code) //nolint:forbidigo // A test binary has no main to return the code to.
}

func write(t *testing.T, root, path, text string) {
	t.Helper()
	file := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// devAndLin has two modules and two profiles. dev uses both, in the order shared, linux.
var devAndLin = rigtest.Config{
	Profiles: map[string]rigtest.Profile{
		"dev": {OS: config.Linux, Use: []string{"shared", "linux"}, Vars: map[string]any{"key": "value", "number": 600000, "flag": true, "empty": nil, "ratio": 1.5}},
		"lin": {OS: config.Linux, Use: []string{"linux"}},
	},
	Default: map[config.OS]string{config.Linux: "lin"},
	Modules: []rigtest.Module{
		{Dir: "shared", Link: rigtest.Paths{{"~/.a", "a"}, {"~/.x", "x"}}, Install: []rigtest.Step{{Name: "one", Run: "true"}}, Clean: []string{"~"}},
		{Dir: "linux", Link: rigtest.Paths{{"~/.b", "files/b"}, {"~/.a", "other/a"}}, Generate: rigtest.Paths{{"~/.c", "c.template"}}, AfterLink: []rigtest.Step{{Name: "two", Run: "true", Check: "false"}}},
	},
}

func repo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	rigtest.Write(t, root, devAndLin)
	return root
}

// relock writes the lock file of devAndLin after change, as a rig.ts could give it in JavaScript
// its types refuse.
func relock(t *testing.T, root string, change func(lock map[string]any)) {
	t.Helper()
	files, _, err := rigtest.Files(devAndLin)
	if err != nil {
		t.Fatal(err)
	}
	evaluated, err := rigtest.Evaluated(devAndLin)
	if err != nil {
		t.Fatal(err)
	}
	var lock map[string]any
	if err := json.Unmarshal(evaluated, &lock); err != nil {
		t.Fatal(err)
	}
	change(lock)
	if evaluated, err = json.Marshal(lock); err != nil {
		t.Fatal(err)
	}
	data, err := config.RenderLock(files, evaluated)
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, config.LockFile, string(data))
}

func entryOf(lock map[string]any, kind, name string) map[string]any {
	return lock[kind].(map[string]any)[name].(map[string]any)
}

func withSkills(t *testing.T, root string, skills rigtest.Skills) {
	t.Helper()
	c := devAndLin
	c.Skills = &skills
	rigtest.Write(t, root, c)
}

func TestLoadMergesModulesInOrderWithPathsFromEachFolder(t *testing.T) {
	root := repo(t)
	plan, err := config.Load(root, "dev", config.Linux)
	if err != nil {
		t.Fatal(err)
	}
	wantLinks := []config.Link{{"~/.a", "linux/other/a"}, {"~/.x", "shared/x"}, {"~/.b", "linux/files/b"}}
	if !reflect.DeepEqual(plan.Links, wantLinks) {
		t.Errorf("links = %v, want %v", plan.Links, wantLinks)
	}
	wantTemplates := []config.Template{{"~/.c", filepath.Join(root, "linux", "c.template")}}
	if !reflect.DeepEqual(plan.Templates, wantTemplates) {
		t.Errorf("templates = %v, want %v", plan.Templates, wantTemplates)
	}
	wantInstall := []config.Step{{Name: "one", Run: "true", Dir: filepath.Join(root, "shared")}}
	if !reflect.DeepEqual(plan.Install, wantInstall) {
		t.Errorf("install = %v, want %v", plan.Install, wantInstall)
	}
	wantAfter := []config.Step{{Name: "two", Run: "true", Check: "false", Dir: filepath.Join(root, "linux")}}
	if !reflect.DeepEqual(plan.AfterLink, wantAfter) {
		t.Errorf("after-link = %v, want %v", plan.AfterLink, wantAfter)
	}
	if !reflect.DeepEqual(plan.Clean, []string{"~"}) {
		t.Errorf("clean = %v", plan.Clean)
	}
	wantInputs := []string{"rig.yaml", "shared/rig.ts", "linux/rig.ts", "linux/c.template"}
	if !reflect.DeepEqual(plan.Inputs, wantInputs) {
		t.Errorf("inputs = %v, want %v", plan.Inputs, wantInputs)
	}
}

func TestAMissingSourceStaysInsideARepoReachedThroughALink(t *testing.T) {
	root := t.TempDir()
	write(t, root, "real/rig.yaml", "")
	rigtest.Write(t, filepath.Join(root, "real"), rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}},
		Modules:  []rigtest.Module{{Dir: "base", Link: rigtest.Paths{{"~/.a", "not-yet"}}}},
	})
	if err := os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "repo")); err != nil {
		t.Fatal(err)
	}
	plan, err := config.Load(filepath.Join(root, "repo"), "lin", config.Linux)
	if err != nil {
		t.Fatal(err)
	}
	if want := []config.Link{{"~/.a", "base/not-yet"}}; !reflect.DeepEqual(plan.Links, want) {
		t.Errorf("links = %v, want %v", plan.Links, want)
	}
}

func TestASourceOutsideTheRepoIsNamedRelativeToTheRepo(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	rigtest.Write(t, root, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}},
		Modules:  []rigtest.Module{{Dir: "base", Link: rigtest.Paths{{"~/.a", "../../outside"}}}},
	})
	_, err := config.Load(root, "lin", config.Linux)
	if err == nil || !strings.HasPrefix(err.Error(), "base/rig.ts:") || !strings.HasSuffix(err.Error(), "link: ~/.a: ../outside is outside the repo") {
		t.Errorf("Load = %v", err)
	}
}

func TestASourceThatLeadsOutOfTheRepoThroughAFolderLinkIsOutside(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	rigtest.Write(t, root, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}},
		Modules:  []rigtest.Module{{Dir: "base", Link: rigtest.Paths{{"~/.a", "out/file"}}}},
	})
	outside := t.TempDir()
	write(t, outside, "file", "")
	if err := links.Make(filepath.Join(root, "base", "out"), outside); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(root, "lin", config.Linux); err == nil || !strings.HasSuffix(err.Error(), "link: ~/.a: base/out/file is outside the repo") {
		t.Errorf("Load = %v", err)
	}
}

func TestAManifestProblemNamesTheFileAsTheRepoResolvesIt(t *testing.T) {
	root := t.TempDir()
	write(t, root, "nested/manifest.json", "{")
	write(t, filepath.Dir(root), "manifest.json", "{")
	for written, want := range map[string]string{
		"./nested/manifest.json": "nested/manifest.json: ",
		"../manifest.json":       "../manifest.json: ",
	} {
		rig := config.DefaultRig()
		rig.Sync.Manifest = written
		if _, err := config.CopiedSkills(root, rig); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: %v, want it to start with %s", written, err, want)
		}
	}
}

func TestASourceWrittenWithBackslashesGetsTheSuggestion(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("a backslash separates folders only on Windows")
	}
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	write(t, root, "base/nested/ab", "")
	rigtest.Write(t, root, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"win": {OS: config.Windows, Use: []string{"base"}}},
		Modules:  []rigtest.Module{{Dir: "base", Link: rigtest.Paths{{"~/.a", `nested\xb`}}}},
	})
	_, list := config.Check(root)
	if !slices.ContainsFunc(list, func(e *config.Error) bool {
		return strings.HasSuffix(e.Error(), `link: ~/.a: nested\xb does not exist; did you mean nested/ab?`)
	}) {
		t.Errorf("problems: %v", []*config.Error(list))
	}
}

func TestVarsReadAsPythonPrintsThem(t *testing.T) {
	plan, err := config.Load(repo(t), "dev", config.Linux)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"key": "value", "number": "600000", "flag": "True", "empty": "None", "ratio": "1.5"}
	if !reflect.DeepEqual(plan.Vars, want) {
		t.Errorf("vars = %v, want %v", plan.Vars, want)
	}
}

// The problems of a profile are on the line of rig.ts that names it, and those of a module on the
// line that exports it.
func TestLoadErrorsNameTheFileAndLine(t *testing.T) {
	const shared = "shared/rig.ts#shared"
	tests := []struct {
		name    string
		file    string
		change  func(lock map[string]any)
		profile string
		os      config.OS
		line    int
		message string
		more    bool
	}{
		{name: "unknown module keys", file: "shared/rig.ts", change: func(lock map[string]any) {
			entryOf(lock, "modules", shared)["links"] = map[string]any{}
			entryOf(lock, "modules", shared)["steps"] = []any{}
		}, profile: "dev", os: config.Linux, line: 3, message: "module " + shared + ": unknown key links; did you mean link?", more: true},
		{name: "unknown profile keys", file: "rig.ts", change: func(lock map[string]any) {
			entryOf(lock, "profiles", "dev")["includes"] = []any{}
		}, profile: "dev", os: config.Linux, line: 7, message: "profile dev: unknown key includes; did you mean include?"},
		{name: "unknown OS", file: "rig.ts", change: func(lock map[string]any) {
			entryOf(lock, "profiles", "dev")["os"] = "bsd"
		}, profile: "dev", os: config.Linux, line: 7, message: "profile dev: os: bsd is none of linux, mac, windows"},
		{name: "include without module", file: "rig.ts", change: func(lock map[string]any) {
			entryOf(lock, "profiles", "dev")["include"] = []any{shared, "linux/rig.ts#linx"}
		}, profile: "dev", os: config.Linux, line: 7, message: "profile dev: include: no module is called linux/rig.ts#linx"},
		{name: "default names a missing profile", file: "rig.ts", change: func(lock map[string]any) {
			lock["default"].(map[string]any)["mac"] = "work"
		}, profile: "dev", os: config.Linux, line: 10, message: "default: mac: no profile is called work"},
		{name: "default names a profile for another OS", file: "rig.ts", change: func(lock map[string]any) {
			lock["default"].(map[string]any)["windows"] = "lin"
		}, profile: "dev", os: config.Linux, line: 10, message: "default: windows: profile lin is for linux"},
		{name: "step without run", file: "shared/rig.ts", change: func(lock map[string]any) {
			entryOf(lock, "modules", shared)["install"] = []any{map[string]any{"name": "one"}}
		}, profile: "dev", os: config.Linux, line: 3, message: "module " + shared + ": install: run is missing"},
		{name: "step with an unknown key", file: "shared/rig.ts", change: func(lock map[string]any) {
			entryOf(lock, "modules", shared)["install"] = []any{map[string]any{"name": "one", "run": "x", "when": "y"}}
		}, profile: "dev", os: config.Linux, line: 3, message: "module " + shared + ": install: unknown key when"},
		{name: "profile for another OS", file: "rig.ts", profile: "dev", os: config.Mac, message: "profile dev is for linux, not mac"},
		{name: "unknown profile", file: "rig.ts", profile: "lni", os: config.Linux, message: "unknown profile lni (available: dev, lin); did you mean lin?"},
		{name: "no default for this OS", file: "rig.ts", change: func(lock map[string]any) {
			delete(lock["profiles"].(map[string]any), "lin")
			lock["profiles"].(map[string]any)["m"] = map[string]any{"os": "mac", "include": []any{shared}}
			delete(lock, "default")
		}, profile: "", os: config.Mac, message: "no profile is the default for mac; the profiles are:\n  dev  linux\n  m    mac\nrun aqt-rig init --profile <name>, or add mac: <name> under default in rig.ts"},
		{name: "no profile for this OS", file: "rig.ts", profile: "", os: config.Mac, message: "no profile is for mac; the profiles are:\n  dev  linux\n  lin  linux\nadd a profile for mac under profiles in rig.ts"},
		{name: "no profile at all", file: "rig.ts", change: func(lock map[string]any) {
			lock["profiles"] = map[string]any{}
			delete(lock, "default")
		}, profile: "", os: config.Linux, message: "declares no profile; add one under profiles in rig.ts"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := repo(t)
			if test.change != nil {
				relock(t, root, test.change)
			}
			_, err := config.Load(root, test.profile, test.os)
			var configErr *config.Error
			if !errors.As(err, &configErr) {
				t.Fatalf("error = %v, want a *config.Error", err)
			}
			want := config.Error{Path: test.file, Line: test.line, Message: test.message}
			got := *configErr
			got.Cause = nil
			if got != want {
				t.Errorf("error = %+v, want %+v", got, want)
			}
			if more := strings.Contains(err.Error(), "aqt-rig validate lists them"); more != test.more {
				t.Errorf("error = %v, more problems: %v, want %v", err, more, test.more)
			}
		})
	}
}

func TestChooseProfile(t *testing.T) {
	root := repo(t)
	choose := func(machine config.Machine, want config.Choice) {
		t.Helper()
		if got, err := config.ChooseProfile(machine, root, config.Linux); err != nil || got != want {
			t.Errorf("%+v chose %+v, %v; want %+v", machine, got, err, want)
		}
	}
	choose(config.Machine{}, config.Choice{Profile: "lin", Source: config.ProfileDefault})
	write(t, root, "profile.local", "dev\n")
	choose(config.Machine{}, config.Choice{Profile: "dev", Source: config.ProfileLegacy})
	choose(config.Machine{Profile: "work"}, config.Choice{Profile: "work", Source: config.ProfileRemembered})
	write(t, root, "machines.yaml", "m-1: dev\nm-2: lin\n")
	choose(config.Machine{Profile: "work", ID: "m-2"}, config.Choice{Profile: "lin", Source: config.ProfileAssigned})
	choose(config.Machine{Profile: "work", ID: "m-3"}, config.Choice{Profile: "work", Source: config.ProfileRemembered})
	choose(config.Machine{Profile: "work"}, config.Choice{Profile: "work", Source: config.ProfileRemembered})

	write(t, root, "machines.yaml", "m-1: dve\n")
	_, err := config.ChooseProfile(config.Machine{Profile: "dev", ID: "m-1"}, root, config.Linux)
	want := "machines.yaml:1: m-1: no profile is called dve; did you mean dev?"
	if !errors.Is(err, config.ErrUnknownProfile) || err.Error() != want {
		t.Errorf("an unknown assigned profile: %v; want %s", err, want)
	}
}

func TestLoadMachine(t *testing.T) {
	home := t.TempDir()
	machine, err := config.LoadMachine(home)
	if err != nil || machine != (config.Machine{}) {
		t.Fatalf("missing file: %v, %v", machine, err)
	}
	write(t, home, ".config/aqt-rig/machine.yaml", "repo: ~/conf\nprofile: dev\n")
	machine, err = config.LoadMachine(home)
	want := config.Machine{Repo: filepath.Join(home, "conf"), Profile: "dev"}
	if err != nil || machine != want {
		t.Errorf("machine = %v, %v, want %v", machine, err, want)
	}
	write(t, home, ".config/aqt-rig/machine.yaml", "id: m-7f3a\nreport: {url: 'http://127.0.0.1:8080/api/report'}\n")
	want = config.Machine{ID: "m-7f3a", ReportURL: "http://127.0.0.1:8080/api/report"}
	if machine, err := config.LoadMachine(home); err != nil || machine != want {
		t.Errorf("machine = %+v, %v; want %+v", machine, err, want)
	}
	write(t, home, ".config/aqt-rig/machine.yaml", "extensions: off\n")
	if machine, err := config.LoadMachine(home); err != nil || machine != (config.Machine{ExtensionsOff: true}) {
		t.Errorf("extensions: off: %+v, %v", machine, err)
	}
	// Any problem leaves the whole machine unread, so a good id beside a bad URL is no id either,
	// and nothing a reader could miss turns extensions back on.
	for text, problem := range map[string]string{
		"repository: x\n": "unknown key repository",
		"id: m 1\n":       "id: m 1 is not a machine id",
		"id:\n":           "id: has no value",
		"id: m-7f3a\nreport: {url: 'http://hub.example/report'}\n": "is http to another machine",
		"report: {url: 'ftp://hub.example/report'}\n":              "is neither https nor http",
		"report: {}\n":                           "report: url is missing",
		"extensions: of\n":                       `extensions: "of" is neither on nor off`,
		"extensions:\n":                          `extensions: "" is neither on nor off`,
		"extensions: off\nextensions: on\n":      "extensions is written twice",
		"x-a: &a {extensions: on}\n<<: *a\n":     "an anchor or alias",
		"id: &extensions m-1\n*extensions: on\n": "an anchor or alias",
		"id: m-1\n---\nextensions: off\n":        "a second YAML document",
		"x-a: {<<: {extensions: on}}\n":          "a merge key",
		"report: {url: 'https://a.example/r', url: 'https://b.example/r'}\n": "url is written twice",
	} {
		write(t, home, ".config/aqt-rig/machine.yaml", text)
		if machine, err := config.LoadMachine(home); err == nil || !strings.Contains(err.Error(), problem) || machine != (config.Machine{}) {
			t.Errorf("%q: %+v, %v; want no machine and %s", text, machine, err, problem)
		}
	}
}

func TestLoadRig(t *testing.T) {
	root := t.TempDir()
	rig, err := config.LoadRig(root)
	if err != nil || !reflect.DeepEqual(rig, config.DefaultRig()) {
		t.Fatalf("missing file: %+v, %v", rig, err)
	}
	write(t, root, "rig.yaml", "sync:\n  quiet: 5m\n  commit: [skills]\nupgrade:\n  every: daily\n  managers: [mise]\n")
	rig, err = config.LoadRig(root)
	if err != nil {
		t.Fatal(err)
	}
	want := config.DefaultRig()
	want.Sync.Quiet = 5 * time.Minute
	want.Sync.Commit = []string{"skills"}
	want.Upgrade.Managers = []config.Manager{config.Mise}
	want.Upgrade.Every = config.Daily
	if !reflect.DeepEqual(rig, want) {
		t.Errorf("rig = %+v, want %+v", rig, want)
	}
	for _, text := range []string{"sync: {every: soon}\n", "upgrade: {managers: [apt]}\n", "sync: {brnach: main}\n", "timers: {}\n"} {
		write(t, root, "rig.yaml", text)
		if _, err := config.LoadRig(root); err == nil {
			t.Errorf("%q was accepted", text)
		}
	}
	folder := t.TempDir()
	if err := os.Mkdir(filepath.Join(folder, "rig.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	if rig, err := config.LoadRig(folder); err == nil {
		t.Errorf("a folder called rig.yaml read as %+v", rig)
	}
}

func TestSaveMachineWritesWhatLoadMachineReads(t *testing.T) {
	home := t.TempDir()
	machine := config.Machine{Repo: filepath.Join(home, "my repo"), Profile: "work", ID: "m-7f3a", ReportURL: "https://hub.example/api/report", ExtensionsOff: true}
	for i, want := range []bool{true, false} {
		changed, err := config.SaveMachine(home, machine)
		if err != nil || changed != want {
			t.Fatalf("save %d: changed %v, %v; want changed %v", i+1, changed, err, want)
		}
	}
	got, err := config.LoadMachine(home)
	if err != nil || got != machine {
		t.Errorf("loaded %+v, %v; want %+v", got, err, machine)
	}
}

// The example in the README must build and load on every OS, and its rig.yaml must spell out the
// defaults.
func TestTheExampleConfigRepoLoads(t *testing.T) {
	repo := t.TempDir()
	if err := os.CopyFS(repo, os.DirFS(filepath.Join("..", "..", "examples", "config-repo"))); err != nil {
		t.Fatal(err)
	}
	if _, err := (rigts.Runtime{Home: t.TempDir()}).Build(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	for _, system := range []config.OS{config.Linux, config.Mac, config.Windows} {
		choice, err := config.ChooseProfile(config.Machine{}, repo, system)
		if err != nil {
			t.Fatal(err)
		}
		profile := choice.Profile
		plan, err := config.Load(repo, profile, system)
		if err != nil || len(plan.Links) != 1 || len(plan.Templates) != 1 || len(plan.Install) != 1 {
			t.Errorf("%s: %+v, %v", profile, plan, err)
		}
	}
	rig, err := config.LoadRig(repo)
	defaults := config.DefaultRig()
	if err != nil || !rig.Hooks.PrePush || !reflect.DeepEqual(rig.Sync, defaults.Sync) || !reflect.DeepEqual(rig.Upgrade, defaults.Upgrade) {
		t.Errorf("rig.yaml: %+v, %v", rig, err)
	}
	copied, err := config.CopiedSkills(repo, rig)
	if err != nil || !copied["pdf-tools"] || len(copied) != 1 {
		t.Errorf("manifest: %v, %v", copied, err)
	}
}

func TestATargetThatHoldsTheHomeFolderIsAProblem(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	rigtest.Write(t, root, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}, "lin2": {OS: config.Linux, Use: []string{"base"}}},
		Modules: []rigtest.Module{{
			Dir:      "base",
			Link:     rigtest.Paths{{"~", "a"}, {"~/a/../..", "a"}, {"/", "a"}, {"~/../other/x", "a"}, {"/home/me/nvim/../x", "a"}},
			Generate: rigtest.Paths{{"~/..", "t"}, {"~/b/../t", "t"}},
		}},
	})
	write(t, root, "base/a", "a\n")
	write(t, root, "base/t", "t\n")
	_, problems := config.Check(root)
	var lines []string
	for _, problem := range problems {
		lines = append(lines, problem.Error())
	}
	text := strings.Join(lines, "\n")
	for _, target := range []string{"link: ~:", "link: ~/a/../..:", "link: /:", "generate: ~/..:"} {
		if strings.Count(text, target+" is the home folder or a folder above it") != 1 {
			t.Errorf("want one problem for %s, got:\n%s", target, text)
		}
	}
	if strings.Contains(text, "~/../other/x") {
		t.Errorf("a target beside the home folder is the owner's choice, got:\n%s", text)
	}
	for _, target := range []string{"link: /home/me/nvim/../x:", "generate: ~/b/../t:"} {
		if strings.Count(text, target+" names .. after a name") != 1 {
			t.Errorf("want one problem for %s, got:\n%s", target, text)
		}
	}
}

func TestATargetInsideALinkedFolderIsAProblem(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	rigtest.Write(t, root, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base", "pc"}}, "mac": {OS: config.Mac, Use: []string{"base", "pc"}}},
		Modules: []rigtest.Module{
			{Dir: "base", Link: rigtest.Paths{{"~/.config/nvim", "nvim"}, {"~/\u212a", "k"}}},
			{
				Dir:      "pc",
				Link:     rigtest.Paths{{"~/.config/nvim/local.lua", "local.lua"}, {"~/.config/nvim/Init.lua", "../base/nvim/Init.lua"}, {"~/\u212a/init.lua", "../base/k/init.lua"}},
				Generate: rigtest.Paths{{"~/.config/NVIM/gen.lua", "gen.lua"}},
			},
		},
	})
	write(t, root, "base/k/init.lua", "-- k\n")
	write(t, root, "base/nvim/Init.lua", "-- init\n")
	write(t, root, "pc/local.lua", "-- local\n")
	write(t, root, "pc/gen.lua", "-- gen\n")
	_, problems := config.Check(root)
	var lines []string
	for _, problem := range problems {
		lines = append(lines, problem.Error())
	}
	text := strings.Join(lines, "\n")
	for _, want := range []string{
		"rig.ts:3: module pc/rig.ts#pc: link: ~/.config/nvim/local.lua: is inside ~/.config/nvim, which links into the repo",
		"rig.ts:3: module pc/rig.ts#pc: generate: ~/.config/NVIM/gen.lua: is inside ~/.config/nvim, which links into the repo",
	} {
		if strings.Count(text, want) != 1 {
			t.Errorf("want one %q, got:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Init.lua") || strings.Contains(text, "\u212a") {
		t.Errorf("a link to the file the folder link already reaches changes nothing, got:\n%s", text)
	}
	if _, err := config.Load(root, "lin", config.Linux); err == nil || !strings.Contains(err.Error(), "is inside ~/.config/nvim") {
		t.Errorf("Load = %v; apply refuses the plan too", err)
	}
}
