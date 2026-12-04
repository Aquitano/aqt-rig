package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/config"
)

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

const rigProfiles = `profiles:
  dev: {os: linux, include: [shared, linux], vars: {key: value, number: 600000, flag: true, word: yes, empty: null, ratio: 1.0}}
  lin: {os: linux, include: [linux]}
default:
  linux: lin
`

func repo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, "shared/config.yaml", "link: {~/.a: a, ~/.x: x}\ninstall: [{name: one, run: 'true'}]\nclean: ['~']\n")
	write(t, root, "linux/config.yaml",
		"link: {~/.b: files/b, ~/.a: other/a}\ngenerate: {~/.c: c.template}\nafter-link: [{name: two, run: 'true', check: 'false'}]\n")
	write(t, root, "rig.yaml", rigProfiles)
	return root
}

func TestLoadMergesIncludesInOrderWithPathsFromEachFolder(t *testing.T) {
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
	wantInputs := []string{"rig.yaml", "shared/config.yaml", "linux/config.yaml", "linux/c.template"}
	if !reflect.DeepEqual(plan.Inputs, wantInputs) {
		t.Errorf("inputs = %v, want %v", plan.Inputs, wantInputs)
	}
}

func TestAMissingSourceStaysInsideARepoReachedThroughALink(t *testing.T) {
	root := t.TempDir()
	write(t, root, "real/base/config.yaml", "link: {~/.a: not-yet}\n")
	write(t, root, "real/rig.yaml", "profiles: {lin: {os: linux, include: [base]}}\n")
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

func TestVarsReadAsPythonPrintsThem(t *testing.T) {
	plan, err := config.Load(repo(t), "dev", config.Linux)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"key": "value", "number": "600000", "flag": "True", "word": "True", "empty": "None", "ratio": "1.0"}
	if !reflect.DeepEqual(plan.Vars, want) {
		t.Errorf("vars = %v, want %v", plan.Vars, want)
	}
}

func TestLoadErrorsNameTheFileAndLine(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		text    string
		profile string
		os      config.OS
		line    int
		message string
		more    bool
	}{
		{name: "unknown folder keys", file: "shared/config.yaml", text: "links: {}\nsteps: []\n", profile: "dev", os: config.Linux, line: 1, message: "unknown key links; did you mean link?", more: true},
		{name: "unknown profile keys", file: "rig.yaml", text: "profiles: {dev: {os: linux, includes: [shared]}}\n", profile: "dev", os: config.Linux, line: 1, message: "profile dev: unknown key includes; did you mean include?"},
		{name: "unknown OS", file: "rig.yaml", text: "profiles:\n  dev: {os: bsd, include: [shared]}\n", profile: "dev", os: config.Linux, line: 2, message: "profile dev: os: bsd is none of linux, mac, windows"},
		{name: "include without folder", file: "rig.yaml", text: "profiles: {dev: {os: linux, include: [shared, linx]}}\n", profile: "dev", os: config.Linux, line: 1, message: "profile dev: include: linx does not exist; did you mean linux?"},
		{name: "default names a missing profile", file: "rig.yaml", text: rigProfiles + "  mac: work\n", profile: "dev", os: config.Linux, line: 6, message: "default: mac: no profile is called work"},
		{name: "default names a profile for another OS", file: "rig.yaml", text: rigProfiles + "  windows: lin\n", profile: "dev", os: config.Linux, line: 6, message: "default: windows: profile lin is for linux"},
		{name: "step without run", file: "shared/config.yaml", text: "install:\n  - {name: one}\n", profile: "dev", os: config.Linux, line: 2, message: "install: run is missing"},
		{name: "step with an unknown key", file: "shared/config.yaml", text: "install: [{name: one, run: x, when: y}]\n", profile: "dev", os: config.Linux, line: 1, message: "install: unknown key when"},
		{name: "not YAML", file: "shared/config.yaml", text: "link: {a: b\n", profile: "dev", os: config.Linux, line: 2, message: "did not find expected ',' or '}'"},
		{name: "merge of a single value", file: "rig.yaml", text: "x-a: &a 1\nprofiles:\n  dev: {os: linux, include: [shared], vars: {<<: *a}}\n", profile: "dev", os: config.Linux, line: 3, message: "<< takes a mapping or a list of mappings"},
		{name: "a key that overrides a merged one", file: "shared/config.yaml", text: "x-step: &step {name: one, run: x, when: y}\ninstall:\n  - <<: *step\n    when: z\n", profile: "dev", os: config.Linux, line: 4, message: "install: unknown key when"},
		{name: "profile for another OS", file: "rig.yaml", profile: "dev", os: config.Mac, message: "profile dev is for linux, not mac"},
		{name: "unknown profile", file: "rig.yaml", profile: "lni", os: config.Linux, message: "unknown profile lni (available: dev, lin); did you mean lin?"},
		{name: "no default for this OS", file: "rig.yaml", text: "profiles:\n  dev: {os: linux, include: [shared]}\n  m: {os: mac, include: [shared]}\n", profile: "", os: config.Mac, message: "no profile is the default for mac; the profiles are:\n  dev  linux\n  m    mac\nrun aqt-rig init --profile <name>, or add mac: <name> under default in rig.yaml"},
		{name: "no profile for this OS", file: "rig.yaml", profile: "", os: config.Mac, message: "no profile is for mac; the profiles are:\n  dev  linux\n  lin  linux\nadd a profile for mac under profiles in rig.yaml"},
		{name: "no profile at all", file: "rig.yaml", text: "sync: {branch: main}\n", profile: "", os: config.Linux, message: "declares no profile; add one under profiles in rig.yaml"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := repo(t)
			if test.text != "" {
				write(t, root, test.file, test.text)
			}
			_, err := config.Load(root, test.profile, test.os)
			var configErr *config.Error
			if !errors.As(err, &configErr) {
				t.Fatalf("error = %v, want a *config.Error", err)
			}
			want := config.Error{Path: filepath.Join(root, filepath.FromSlash(test.file)), Line: test.line, Message: test.message}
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

// Two profiles share their signing vars through an anchor that an x- key holds, one of them
// through a merge key whose own vars win.
func TestAnchorsAndMergeKeys(t *testing.T) {
	root := repo(t)
	write(t, root, "rig.yaml", `x-ssh: &ssh
  GIT_SIGNING_FORMAT: ssh
  GIT_SIGNING_KEY: ~/.ssh/signing.pub
x-folders: &folders [shared, linux]
profiles:
  lin: {os: linux, include: *folders, vars: *ssh}
  devbox:
    os: linux
    include: *folders
    vars:
      <<: *ssh
      GIT_SIGNING_KEY: ~/.ssh/devbox.pub
      TIMEOUT: 600000
`)
	want := map[string]map[string]string{
		"lin":    {"GIT_SIGNING_FORMAT": "ssh", "GIT_SIGNING_KEY": "~/.ssh/signing.pub"},
		"devbox": {"GIT_SIGNING_FORMAT": "ssh", "GIT_SIGNING_KEY": "~/.ssh/devbox.pub", "TIMEOUT": "600000"},
	}
	for profile, vars := range want {
		plan, err := config.Load(root, profile, config.Linux)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(plan.Vars, vars) || len(plan.Links) != 3 {
			t.Errorf("%s: vars %v, links %v; want vars %v", profile, plan.Vars, plan.Links, vars)
		}
	}
	write(t, root, "rig.yaml", "profiles:\n  lin: &lin {os: linux, include: [linux], vars: {<<: *lin}}\n")
	if _, err := config.Load(root, "lin", config.Linux); err == nil {
		t.Error("an anchor that holds an alias to itself was accepted")
	}
}

func TestChooseProfile(t *testing.T) {
	root := repo(t)
	choose := func(machine config.Machine, id string, want config.Choice) {
		t.Helper()
		if got, err := config.ChooseProfile(machine, id, root, config.Linux); err != nil || got != want {
			t.Errorf("%+v %q chose %+v, %v; want %+v", machine, id, got, err, want)
		}
	}
	choose(config.Machine{}, "", config.Choice{Profile: "lin", Source: config.ProfileDefault})
	write(t, root, "profile.local", "dev\n")
	choose(config.Machine{}, "", config.Choice{Profile: "dev", Source: config.ProfileLegacy})
	choose(config.Machine{Profile: "work"}, "", config.Choice{Profile: "work", Source: config.ProfileRemembered})
	write(t, root, "machines.yaml", "m-1: dev\nm-2: lin\n")
	choose(config.Machine{Profile: "work"}, "m-2", config.Choice{Profile: "lin", Source: config.ProfileAssigned})
	choose(config.Machine{Profile: "work"}, "m-3", config.Choice{Profile: "work", Source: config.ProfileRemembered})
	choose(config.Machine{Profile: "work"}, "", config.Choice{Profile: "work", Source: config.ProfileRemembered})

	write(t, root, "machines.yaml", "m-1: dve\n")
	_, err := config.ChooseProfile(config.Machine{Profile: "dev"}, "m-1", root, config.Linux)
	want := filepath.Join(root, "machines.yaml") + ":1: m-1: no profile is called dve; did you mean dev?"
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
	// An older aqt-rig refuses a key it does not know in machine.yaml, so the id and the report
	// live in fleet.yaml, and machine.yaml stays as every version reads it.
	for text, problem := range map[string]string{
		"repository: x\n": "unknown key repository",
		"id: m-7f3a\n":    "unknown key id",
		"report: {url: 'https://hub.example/report'}\n": "unknown key report",
	} {
		write(t, home, ".config/aqt-rig/machine.yaml", text)
		if _, err := config.LoadMachine(home); err == nil || !strings.Contains(err.Error(), problem) {
			t.Errorf("%q: %v; want %s", text, err, problem)
		}
	}
}

func TestLoadFleet(t *testing.T) {
	home := t.TempDir()
	if fleet, err := config.LoadFleet(home); err != nil || !reflect.DeepEqual(fleet, config.Fleet{}) {
		t.Fatalf("missing file: %+v, %v", fleet, err)
	}
	write(t, home, ".config/aqt-rig/fleet.yaml", "id: m-7f3a\nreport: {url: 'http://127.0.0.1:8080/api/report'}\n")
	want := config.Fleet{ID: "m-7f3a", Report: &config.Report{URL: "http://127.0.0.1:8080/api/report"}}
	if fleet, err := config.LoadFleet(home); err != nil || !reflect.DeepEqual(fleet, want) {
		t.Errorf("fleet = %+v, %v; want %+v", fleet, err, want)
	}
	for text, problem := range map[string]string{
		"repo: x\n": "unknown key repo",
		"id: m 1\n": "id: m 1 is not a machine id",
		"report: {url: 'http://hub.example/report'}\n": "is http to another machine",
		"report: {url: 'ftp://hub.example/report'}\n":  "is neither https nor http",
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
		write(t, home, ".config/aqt-rig/fleet.yaml", text)
		if _, err := config.LoadFleet(home); err == nil || !strings.Contains(err.Error(), problem) {
			t.Errorf("%q: %v; want %s", text, err, problem)
		}
	}
	write(t, home, ".config/aqt-rig/fleet.yaml", "id: m-7f3a\nreport: {url: 'http://hub.example/report'}\n")
	if fleet, err := config.LoadFleet(home); err == nil || !reflect.DeepEqual(fleet, config.Fleet{ID: "m-7f3a", ExtensionsOff: true}) {
		t.Errorf("a bad URL beside a good id: %+v, %v; want the id alone, extensions off and the problem", fleet, err)
	}
	write(t, home, ".config/aqt-rig/fleet.yaml", "extensions: off\n")
	if fleet, err := config.LoadFleet(home); err != nil || !reflect.DeepEqual(fleet, config.Fleet{ExtensionsOff: true}) {
		t.Errorf("extensions: off: %+v, %v", fleet, err)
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
	machine := config.Machine{Repo: filepath.Join(home, "my repo"), Profile: "work"}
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

// The example in the README must load on every OS, and its rig.yaml must spell out the defaults.
func TestTheExampleConfigRepoLoads(t *testing.T) {
	repo := filepath.Join("..", "..", "examples", "config-repo")
	for _, system := range []config.OS{config.Linux, config.Mac, config.Windows} {
		choice, err := config.ChooseProfile(config.Machine{}, "", repo, system)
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
	if err != nil || !reflect.DeepEqual(rig, config.DefaultRig()) {
		t.Errorf("rig.yaml: %+v, %v", rig, err)
	}
	copied, err := config.CopiedSkills(repo, rig)
	if err != nil || !copied["pdf-tools"] || len(copied) != 1 {
		t.Errorf("manifest: %v, %v", copied, err)
	}
}

func TestATargetThatHoldsTheHomeFolderIsAProblem(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "profiles: {lin: {os: linux, include: [base]}, lin2: {os: linux, include: [base]}}\n")
	write(t, root, "base/config.yaml", "link:\n  '~': a\n  ~/a/../..: a\n  /: a\n  ~/../other/x: a\n  /home/me/nvim/../x: a\ngenerate:\n  ~/..: t\n  ~/b/../t: t\n")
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
	write(t, root, "rig.yaml", "profiles: {lin: {os: linux, include: [base, pc]}, mac: {os: mac, include: [base, pc]}}\n")
	write(t, root, "base/config.yaml", "link: {~/.config/nvim: nvim, ~/\u212a: k}\n")
	write(t, root, "base/k/init.lua", "-- k\n")
	write(t, root, "base/nvim/Init.lua", "-- init\n")
	write(t, root, "pc/config.yaml", "link:\n  ~/.config/nvim/local.lua: local.lua\n  ~/.config/nvim/Init.lua: ../base/nvim/Init.lua\n  ~/\u212a/init.lua: ../base/k/init.lua\ngenerate:\n  ~/.config/NVIM/gen.lua: gen.lua\n")
	write(t, root, "pc/local.lua", "-- local\n")
	write(t, root, "pc/gen.lua", "-- gen\n")
	_, problems := config.Check(root)
	var lines []string
	for _, problem := range problems {
		lines = append(lines, problem.Error())
	}
	text := strings.Join(lines, "\n")
	for _, want := range []string{
		"config.yaml:2: link: ~/.config/nvim/local.lua: is inside ~/.config/nvim, which links into the repo",
		"config.yaml:6: generate: ~/.config/NVIM/gen.lua: is inside ~/.config/nvim, which links into the repo",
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
