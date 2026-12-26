package config_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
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
	"github.com/Aquitano/aqt-rig/internal/state"
)

// TestMain is also the child that evaluates rig.ts, since a build starts this test binary again.
func TestMain(m *testing.M) {
	code, child := rigts.Child(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	if !child {
		code = rigtest.Run(m, "")
	}
	os.Exit(code) //nolint:forbidigo // A test binary has no main to return the code to.
}

// build runs the rig.ts of repo, and makes what it gives the plan this test reads.
func build(t *testing.T, repo string) {
	t.Helper()
	built, err := rigts.Runtime{Home: t.TempDir()}.Build(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.UsePlan(repo, built))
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
		"dev": {OS: config.Linux, Use: []string{"shared", "linux"}},
		"lin": {OS: config.Linux, Use: []string{"linux"}},
	},
	Default: map[config.OS]string{config.Linux: "lin"},
	Modules: []rigtest.Module{
		{Dir: "shared", Link: rigtest.Paths{{"~/.a", "a"}, {"~/.x", "x"}}, Install: []rigtest.Step{{Name: "one", Run: "true"}}, Clean: []string{"~"}},
		{
			Dir: "linux", Link: rigtest.Paths{{"~/.b", "files/b"}}, Files: []rigtest.File{{Target: "~/.c", Text: []any{"c\n"}}},
			AfterLink: []rigtest.Step{{Name: "two", Run: "true", Check: "false"}},
		},
	},
}

func repo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	rigtest.Write(t, root, devAndLin)
	return root
}

// rebuild makes the plan of devAndLin after change what this test reads, as a rig.ts could give
// it in JavaScript its types refuse.
func rebuild(t *testing.T, root string, change func(plan map[string]any)) {
	t.Helper()
	_, built, err := rigtest.Files(devAndLin)
	if err != nil {
		t.Fatal(err)
	}
	var plan map[string]any
	if err := json.Unmarshal(built.Plan, &plan); err != nil {
		t.Fatal(err)
	}
	change(plan)
	if built.Plan, err = json.Marshal(plan); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.UsePlan(root, built))
}

func profileOf(plan map[string]any, name string) map[string]any {
	return plan["profiles"].(map[string]any)[name].(map[string]any)
}

func withSkills(t *testing.T, root string, skills rigtest.Skills) {
	t.Helper()
	c := devAndLin
	c.Skills = &skills
	rigtest.Write(t, root, c)
}

func TestLoadKeepsTheCallsInTheOrderRigTSMadeThem(t *testing.T) {
	root := repo(t)
	plan, err := config.Load(root, "dev", config.Linux)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range plan.Calls {
		got = append(got, c.ID+" at "+string(c.At)+" via "+strings.Join(sites(c.Via), ","))
	}
	want := []string{
		"step:one at shared/rig.ts:4:9 via rig.ts:8:9",
		"link:~/.a at shared/rig.ts:5:9 via rig.ts:8:9",
		"link:~/.x at shared/rig.ts:6:9 via rig.ts:8:9",
		"clean:3 at shared/rig.ts:7:10 via rig.ts:8:9",
		"link:~/.b at linux/rig.ts:4:9 via rig.ts:9:9",
		"step:two at linux/rig.ts:5:9 via rig.ts:9:9",
		"file:~/.c at linux/rig.ts:6:9 via rig.ts:9:9",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if wantInputs := []string{"rig.yaml", "linux/rig.ts", "rig.ts", "shared/rig.ts"}; !reflect.DeepEqual(plan.Inputs, wantInputs) {
		t.Errorf("inputs = %v, want %v", plan.Inputs, wantInputs)
	}
}

func sites(list []config.Site) []string {
	out := make([]string, len(list))
	for i, site := range list {
		out[i] = string(site)
	}
	return out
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
	if links := plan.Of(config.LinkCall); len(links) != 1 || links[0].Source != "base/not-yet" {
		t.Errorf("links = %+v", links)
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
	if err == nil || !strings.HasPrefix(err.Error(), "base/rig.ts:") || !strings.HasSuffix(err.Error(), "link ~/.a: ../outside is outside the repo") {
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
	if _, err := config.Load(root, "lin", config.Linux); err == nil || !strings.HasSuffix(err.Error(), "link ~/.a: base/out/file is outside the repo") {
		t.Errorf("Load = %v", err)
	}
}

func TestAManifestProblemNamesTheFileByItsPathInTheRepo(t *testing.T) {
	root := t.TempDir()
	write(t, root, config.ManifestFile, "{")
	if _, err := config.CopiedSkills(root); err == nil || !strings.HasPrefix(err.Error(), config.ManifestFile+": ") {
		t.Errorf("CopiedSkills = %v, want it to start with %s", err, config.ManifestFile)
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
		return strings.HasSuffix(e.Error(), `link ~/.a: base/nested\xb does not exist; did you mean base/nested/ab?`)
	}) {
		t.Errorf("problems: %v", []*config.Error(list))
	}
}

// The problems of a profile are on the line of rig.ts that declares it, and those of default on
// the line of default.
func TestLoadErrorsNameTheFileAndLine(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		change  func(plan map[string]any)
		profile string
		os      config.OS
		line    int
		message string
	}{
		{name: "unknown OS", file: "rig.ts", change: func(plan map[string]any) {
			profileOf(plan, "dev")["os"] = "bsd"
		}, profile: "dev", os: config.Linux, line: 7, message: "profile dev: os: bsd is none of linux, mac, windows"},
		{name: "a call of no kind", file: "rig.ts", change: func(plan map[string]any) {
			profileOf(plan, "dev")["calls"] = []any{map[string]any{"id": "x", "kind": "copy"}}
		}, profile: "dev", os: config.Linux, line: 7, message: "profile dev: x: kind \"copy\" is none of link, file, step, clean"},
		{name: "default names a missing profile", file: "rig.ts", change: func(plan map[string]any) {
			plan["default"].(map[string]any)["mac"] = "work"
		}, profile: "dev", os: config.Linux, line: 5, message: "default: mac: no profile is called work"},
		{name: "default names a profile for another OS", file: "rig.ts", change: func(plan map[string]any) {
			plan["default"].(map[string]any)["windows"] = "lin"
		}, profile: "dev", os: config.Linux, line: 5, message: "default: windows: profile lin is for linux"},
		{name: "profile for another OS", file: "rig.ts", profile: "dev", os: config.Mac, message: "profile dev is for linux, not mac"},
		{name: "unknown profile", file: "rig.ts", profile: "lni", os: config.Linux, message: "unknown profile lni (available: dev, lin); did you mean lin?"},
		{name: "no default for this OS", file: "rig.ts", change: func(plan map[string]any) {
			delete(plan["profiles"].(map[string]any), "lin")
			plan["profiles"].(map[string]any)["m"] = map[string]any{"os": "mac", "at": "rig.ts:7:19", "calls": []any{}}
			plan["default"] = map[string]any{}
		}, profile: "", os: config.Mac, message: "no profile is the default for mac; the profiles are:\n  dev  linux\n  m    mac\nrun aqt-rig init --profile <name>, or add mac: <name> under default in rig.ts"},
		{name: "no profile for this OS", file: "rig.ts", profile: "", os: config.Mac, message: "no profile is for mac; the profiles are:\n  dev  linux\n  lin  linux\nadd a profile for mac under profiles in rig.ts"},
		{name: "no profile at all", file: "rig.ts", change: func(plan map[string]any) {
			plan["profiles"] = map[string]any{}
			plan["default"] = map[string]any{}
		}, profile: "", os: config.Linux, message: "declares no profile; add one under profiles in rig.ts"},
		{name: "no profile at all for a named one", file: "rig.ts", change: func(plan map[string]any) {
			plan["profiles"] = map[string]any{}
			plan["default"] = map[string]any{}
		}, profile: "dev", os: config.Linux, message: "declares no profile; add one under profiles in rig.ts"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := repo(t)
			if test.change != nil {
				rebuild(t, root, test.change)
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
		})
	}
}

func TestChooseProfile(t *testing.T) {
	root := repo(t)
	choose := func(machine config.Machine, want config.Choice) {
		t.Helper()
		if got, err := config.ChooseProfile(machine, root, config.Linux); err != nil || got.Profile != want.Profile || got.Source != want.Source {
			t.Errorf("%+v chose %+v, %v; want %+v", machine, got, err, want)
		}
	}
	choose(config.Machine{}, config.Choice{Profile: "lin", Source: config.ProfileDefault})
	choose(config.Machine{Profile: "dev"}, config.Choice{Profile: "dev", Source: config.ProfileRemembered})
	write(t, root, "machines.yaml", "m-1: dev\nm-2: lin\n")
	choose(config.Machine{Profile: "work", ID: "m-2"}, config.Choice{Profile: "lin", Source: config.ProfileAssigned})
	choose(config.Machine{Profile: "dev", ID: "m-3"}, config.Choice{Profile: "dev", Source: config.ProfileRemembered})
	choose(config.Machine{Profile: "dev"}, config.Choice{Profile: "dev", Source: config.ProfileRemembered})

	write(t, root, "machines.yaml", "m-1: dve\n")
	_, err := config.ChooseProfile(config.Machine{Profile: "dev", ID: "m-1"}, root, config.Linux)
	want := "machines.yaml:1: m-1: no profile is called dve; did you mean dev?"
	if !errors.Is(err, config.ErrUnknownProfile) || err.Error() != want {
		t.Errorf("an unknown assigned profile: %v; want %s", err, want)
	}
	_, err = config.ChooseProfile(config.Machine{Profile: "work"}, root, config.Linux)
	if !errors.Is(err, config.ErrUnknownProfile) || !strings.Contains(err.Error(), "no profile is called work, the profile machine.yaml remembers") {
		t.Errorf("a remembered profile the repo does not declare: %v", err)
	}
	rebuild(t, root, func(plan map[string]any) { plan["profiles"], plan["default"] = map[string]any{}, map[string]any{} })
	if _, err := config.ChooseProfile(config.Machine{Profile: "dev"}, root, config.Linux); err == nil || err.Error() != "rig.ts: declares no profile; add one under profiles in rig.ts" {
		t.Errorf("a remembered profile in a repo that declares none: %v", err)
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
	write(t, home, ".config/aqt-rig/machine.yaml", "self_upgrade: on\n")
	if machine, err := config.LoadMachine(home); err != nil || machine != (config.Machine{SelfUpgrade: true}) {
		t.Errorf("self_upgrade: on: %+v, %v", machine, err)
	}
	write(t, home, ".config/aqt-rig/machine.yaml", "signers: ~/.ssh/allowed_signers\n")
	if machine, err := config.LoadMachine(home); err != nil || machine != (config.Machine{Signers: filepath.Join(home, ".ssh", "allowed_signers")}) {
		t.Errorf("signers: %+v, %v", machine, err)
	}
	// Any problem leaves the whole machine unread, so a good id beside a bad URL is no id either,
	// and nothing a reader could miss turns extensions back on.
	for text, problem := range map[string]string{
		"":                "is empty",
		"\n":              "is empty",
		"repository: x\n": "unknown key repository",
		"id: m 1\n":       "id: m 1 is not a machine id",
		"id:\n":           "id: has no value",
		"id: m-7f3a\nreport: {url: 'http://hub.example/report'}\n": "is http to another machine",
		"report: {url: 'ftp://hub.example/report'}\n":              "is neither https nor http",
		"report: {}\n":                           "report: url is missing",
		"signers: allowed_signers\n":             `signers: "allowed_signers" is not an absolute path`,
		"signers:\n":                             `signers: "" is not an absolute path`,
		"extensions: of\n":                       `extensions: "of" is neither on nor off`,
		"extensions:\n":                          `extensions: "" is neither on nor off`,
		"self_upgrade: yes\n":                    `self_upgrade: "yes" is neither on nor off`,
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

// A second read could find other text, so an empty file would pass for one without signers. A pipe
// gives its text once, and whoever opens it again waits.
func TestLoadMachineReadsTheFileOnce(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no mkfifo")
	}
	home := t.TempDir()
	file := config.MachineFile(home)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("mkfifo", file).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	loaded := make(chan error, 1)
	go func() {
		machine, err := config.LoadMachine(home)
		if err == nil && machine.Signers != "/allowed" {
			err = fmt.Errorf("signers are %q", machine.Signers)
		}
		loaded <- err
	}()
	if err := os.WriteFile(file, []byte("signers: /allowed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-loaded:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the file was opened again")
	}
}

func TestLoadRig(t *testing.T) {
	root := t.TempDir()
	rig, err := config.LoadRig(root)
	if err != nil || !reflect.DeepEqual(rig, config.DefaultRig()) {
		t.Fatalf("missing file: %+v, %v", rig, err)
	}
	write(t, root, "rig.yaml", "sync:\n  every: 5m\nupgrade:\n  every: daily\n  managers: [mise]\n")
	rig, err = config.LoadRig(root)
	if err != nil {
		t.Fatal(err)
	}
	want := config.DefaultRig()
	want.Sync.Every = 5 * time.Minute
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
	machine := config.Machine{Repo: filepath.Join(home, "my repo"), Profile: "work", ID: "m-7f3a", ReportURL: "https://hub.example/api/report", ExtensionsOff: true, SelfUpgrade: true}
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
// defaults. The shared module reads each operating system's timeout from TOML.
func TestTheExampleConfigRepoLoads(t *testing.T) {
	repo := t.TempDir()
	if err := os.CopyFS(repo, os.DirFS(filepath.Join("..", "..", "examples", "config-repo"))); err != nil {
		t.Fatal(err)
	}
	build(t, repo)
	timeouts := map[string]string{"lin": `"120000"`, "mac": `"120000"`, "win": `"600000"`}
	for _, system := range []config.OS{config.Linux, config.Mac, config.Windows} {
		choice, err := config.ChooseProfile(config.Machine{}, repo, system)
		if err != nil {
			t.Fatal(err)
		}
		profile := choice.Profile
		plan, err := config.Load(repo, profile, system)
		if err != nil || len(plan.Of(config.LinkCall)) == 0 || len(plan.Of(config.FileCall)) == 0 || len(plan.Of(config.StepCall)) == 0 {
			t.Errorf("%s: %+v, %v", profile, plan, err)
		}
		timeout := `"BASH_DEFAULT_TIMEOUT_MS": ` + timeouts[profile]
		if !slices.ContainsFunc(plan.Of(config.FileCall), func(c config.Call) bool { return strings.Contains(c.Doc.String(), timeout) }) {
			t.Errorf("%s: no file sets %s", profile, timeout)
		}
	}
	rig, err := config.LoadRig(repo)
	defaults := config.DefaultRig()
	if err != nil || !reflect.DeepEqual(rig.Sync, defaults.Sync) || !reflect.DeepEqual(rig.Upgrade, defaults.Upgrade) {
		t.Errorf("rig.yaml: %+v, %v", rig, err)
	}
	copied, err := config.CopiedSkills(repo)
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
			Dir:   "base",
			Link:  rigtest.Paths{{"~", "a"}, {"~/a/../..", "a"}, {"/", "a"}, {"~/../other/x", "a"}, {"/home/me/nvim/../x", "a"}},
			Files: []rigtest.File{{Target: "~/..", Text: []any{"t"}}, {Target: "~/b/../t", Text: []any{"t"}}, {Target: `~/c\d`, Text: []any{"t"}}},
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
	for _, target := range []string{"link ~:", "link ~/a/../..:", "link /:", "file ~/..:"} {
		if strings.Count(text, target+" is the home folder or a folder above it") != 1 {
			t.Errorf("want one problem for %s, got:\n%s", target, text)
		}
	}
	if strings.Contains(text, "~/../other/x") {
		t.Errorf("a target beside the home folder is the owner's choice, got:\n%s", text)
	}
	for _, target := range []string{"link /home/me/nvim/../x:", "file ~/b/../t:"} {
		if strings.Count(text, target+" names .. after a name") != 1 {
			t.Errorf("want one problem for %s, got:\n%s", target, text)
		}
	}
	if strings.Count(text, `file ~/c\d: holds a backslash`) != 1 {
		t.Errorf("want one problem for a backslash, got:\n%s", text)
	}
}

func TestATargetAmongAqtRigsOwnFilesIsAProblem(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	machine, token := filepath.ToSlash(config.MachineFile("~")), filepath.ToSlash(config.ReportTokenFile("~"))
	stateDir := filepath.ToSlash(state.Open("~").Dir())
	rigtest.Write(t, root, rigtest.Config{
		Profiles: map[string]rigtest.Profile{
			"lin":  {OS: config.Linux, Use: []string{"own", "exact"}},
			"lin2": {OS: config.Linux, Use: []string{"above"}},
			"mac":  {OS: config.Mac, Use: []string{"folded"}},
		},
		Modules: []rigtest.Module{
			{Dir: "own", Link: rigtest.Paths{{token, "a"}, {stateDir, "a"}, {"~/.config/aqt-rig-notes", "a"}}, Files: []rigtest.File{{Target: machine, Text: []any{"t"}}}},
			{Dir: "above", Link: rigtest.Paths{{"~/.local", "a"}}},
			{Dir: "exact", Link: rigtest.Paths{{"~/.Config/aqt-rig/x", "a"}}},
			{Dir: "folded", Link: rigtest.Paths{{"~/.Config/aqt-rig/x", "a"}}},
		},
	})
	for _, dir := range []string{"own", "above", "exact", "folded"} {
		write(t, root, dir+"/a", "a\n")
	}
	_, problems := config.Check(root)
	var lines []string
	for _, problem := range problems {
		lines = append(lines, problem.Error())
	}
	want := []string{
		"above/rig.ts:4: link ~/.local: holds ~/.local/state/aqt-rig, where aqt-rig keeps its own files",
		"folded/rig.ts:4: link ~/.Config/aqt-rig/x: lies in ~/.config/aqt-rig, where aqt-rig keeps its own files",
		"own/rig.ts:4: link " + token + ": lies in ~/.config/aqt-rig, where aqt-rig keeps its own files",
		"own/rig.ts:5: link " + stateDir + ": is ~/.local/state/aqt-rig, where aqt-rig keeps its own files",
		"own/rig.ts:7: file " + machine + ": lies in ~/.config/aqt-rig, where aqt-rig keeps its own files",
	}
	slices.Sort(lines)
	if !slices.Equal(lines, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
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
				Dir:   "pc",
				Link:  rigtest.Paths{{"~/.config/nvim/local.lua", "local.lua"}, {"~/.config/nvim/Init.lua", "../base/nvim/Init.lua"}, {"~/\u212a/init.lua", "../base/k/init.lua"}},
				Files: []rigtest.File{{Target: "~/.config/NVIM/gen.lua", Text: []any{"-- gen\n"}}},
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
		"pc/rig.ts:4: link ~/.config/nvim/local.lua: is inside ~/.config/nvim, which base/rig.ts:4 links into the repo, so this link would be made in the repo; link the folder or the files in it, not both",
		"pc/rig.ts:7: file ~/.config/NVIM/gen.lua: is inside ~/.config/nvim, which base/rig.ts:4 links into the repo, so this file would be written into the repo",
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

// macOS and Windows read two spellings that differ only in case as one file.
func TestTargetsThatDifferOnlyInCaseAreOneTargetOnMacAndWindows(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	calls := []rigtest.Module{{
		Dir: "base", Link: rigtest.Paths{{"~/.Zshrc", "zshrc"}, {"~/.zshrc", "zshrc"}},
		Files: []rigtest.File{{Target: "~/.Claude/settings.json", JSON: map[string]any{"a": 1}}, {Target: "~/.claude/settings.json", JSON: map[string]any{"a": 2}}},
	}}
	write(t, root, "base/zshrc", "")
	for _, os := range []config.OS{config.Mac, config.Windows, config.Linux} {
		rigtest.Write(t, root, rigtest.Config{Profiles: map[string]rigtest.Profile{"p": {OS: os, Use: []string{"base"}}}, Modules: calls})
		want := []string{
			"base/rig.ts:5: link ~/.zshrc: is also linked at base/rig.ts:4; link a target once",
			"base/rig.ts:7: file ~/.claude/settings.json: is ~/.Claude/settings.json at base/rig.ts:6, which " + string(os) + " reads as the same file; write it one way",
			"base/rig.ts:7: file ~/.claude/settings.json: sets a to 2, which base/rig.ts:6 sets to 1; set it once, or inside m.when",
		}
		if os == config.Linux {
			want = nil
		}
		if got := problemsOf(root); !slices.Equal(got, want) {
			t.Errorf("%s: problems:\n%s\nwant:\n%s", os, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}

// Two parts that set one leaf to one value with two modes, the mode of a part's wrapper included,
// disagree; a part under m.when may set its own.
func TestTwoPartsSetALeafWithOneMode(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	files := []rigtest.File{
		{Target: "~/.app.json", JSON: map[string]any{"a": 1, "b": 1, "c": rigtest.Local(1)}},
		{Target: "~/.app.json", JSON: map[string]any{"a": rigtest.Local(1), "b": 1}},
		{Target: "~/.app.json", JSON: map[string]any{"c": 1}, When: &rigtest.Cond{Env: "MODE", Is: "x"}},
	}
	rigtest.Write(t, root, rigtest.Config{Profiles: map[string]rigtest.Profile{"p": {OS: config.Linux, Use: []string{"base"}}}, Modules: []rigtest.Module{{Dir: "base", Files: files}}})
	want := []string{"base/rig.ts:5: file ~/.app.json: sets a to local(1), which base/rig.ts:4 sets to enforce(1); set it once, or inside m.when"}
	if got := problemsOf(root); !slices.Equal(got, want) {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Git compares section and variable names without case, so Core.AutoCRLF and core.autocrlf are
// one leaf that two parts set to two values, while a variable and a subsection of one name are
// two leaves.
func TestThePartsOfAGitConfigFileNameLeavesAsGitDoes(t *testing.T) {
	load := func(parts ...map[string]any) error {
		root := t.TempDir()
		write(t, root, "rig.yaml", "")
		module := rigtest.Module{Dir: "git"}
		for _, part := range parts {
			module.Files = append(module.Files, rigtest.File{Target: "~/.gitconfig.local", Format: "gitconfig", JSON: part})
		}
		rigtest.Write(t, root, rigtest.Config{
			Profiles: map[string]rigtest.Profile{"dev": {OS: config.Linux, Use: []string{"git"}}},
			Default:  map[config.OS]string{config.Linux: "dev"},
			Modules:  []rigtest.Module{module},
		})
		_, err := config.Load(root, "dev", config.Linux)
		return err
	}
	err := load(map[string]any{"Core": map[string]any{"AutoCRLF": "true"}}, map[string]any{"core": map[string]any{"autocrlf": "false"}})
	if err == nil || !strings.Contains(err.Error(), `sets core.autocrlf to "false", which`) {
		t.Errorf("two spellings of one variable set to two values: %v", err)
	}
	if err := load(map[string]any{"color": map[string]any{"diff": "auto"}}, map[string]any{"color": map[string]any{"diff": map[string]any{"old": "red"}}}); err != nil {
		t.Errorf("a variable and a subsection of one name: %v", err)
	}
	if err := load(map[string]any{"Core": map[string]any{"AutoCRLF": false}}, map[string]any{"core": map[string]any{"autocrlf": "false"}}); err != nil {
		t.Errorf("false and \"false\" are one value in a gitconfig: %v", err)
	}
	twice := map[string]any{"core": map[string]any{"autocrlf": "input", "AutoCRLF": "false"}}
	err = load(twice)
	if err == nil || !strings.Contains(err.Error(), "set it once") {
		t.Errorf("two spellings of one variable in one part: %v", err)
	}
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	rigtest.Write(t, root, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"dev": {OS: config.Linux, Use: []string{"git"}}},
		Default:  map[config.OS]string{config.Linux: "dev"},
		Modules: []rigtest.Module{{Dir: "git", Files: []rigtest.File{
			{Target: "~/.gitconfig.local", Format: "gitconfig", JSON: twice, When: &rigtest.Cond{Env: "MODE", Is: "x"}},
		}}},
	})
	if _, err := config.Load(root, "dev", config.Linux); err == nil || !strings.Contains(err.Error(), "set it once in this call") {
		t.Errorf("two spellings of one variable in one part under m.when: %v", err)
	}
}
