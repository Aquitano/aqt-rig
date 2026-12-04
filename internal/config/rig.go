package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

// Rig is the repo-wide rig.yaml. Every key is optional.
type Rig struct {
	// Config says where the profiles and modules come from: rig.yaml, or rig.ts by way of the
	// rig.lock.yaml it generates.
	Config  Format
	Runtime Runtime
	// Lock says where a TypeScript repo's lock file lives.
	Lock    LockMode
	Hooks   HookSettings
	Sync    SyncSettings
	Upgrade UpgradeSettings
	// SkillSource is skills.source: the folder whose folders with a SKILL.md are the shared
	// skills. It is in rig.yaml in both formats, so the types rig.ts imports can name them.
	SkillSource string

	skillSourceLine int
	prePushLine     int
	// lockLine is where a repo without config: ts sets lock, which only validate reports, so a
	// key that means nothing there never stops sync.
	lockLine int
}

// HookSettings are the git hooks aqt-rig keeps in the clone.
type HookSettings struct {
	// PrePush refuses a push whose committed lock file is stale for the TypeScript it carries.
	PrePush bool
}

// Format is the language a repo writes its profiles and modules in.
type Format string

const (
	YAML       Format = "yaml"
	TypeScript Format = "ts"
)

// Runtime is the JavaScript runtime that runs rig.ts, which aqt-rig starts through mise exec.
type Runtime struct {
	// Use is the tool and its version, as mise names them.
	Use     string        `json:"use"`
	Install InstallPolicy `json:"install"`
}

// InstallPolicy says how aqt-rig gets the runtime when it is not installed yet.
type InstallPolicy string

const (
	// InstallAuto lets mise exec install it.
	InstallAuto InstallPolicy = "auto"
	// InstallAsk asks once at a terminal, and acts as InstallNever without one.
	InstallAsk InstallPolicy = "ask"
	// InstallNever uses only a runtime that is installed.
	InstallNever InstallPolicy = "never"
)

// LockMode says whether a TypeScript repo commits its lock file or each machine builds its own.
type LockMode string

const (
	// LockCommitted commits rig.lock.yaml at the repo root, so unattended runs never build.
	LockCommitted LockMode = "committed"
	// LockLocal keeps the lock file in the gitignored .rig folder, and unattended runs build it.
	LockLocal LockMode = "local"
)

// LocalLockFile is where a repo with lock: local keeps its lock file.
const LocalLockFile = ".rig/" + LockFile

// LockPath is the slash path of the lock file every command reads, relative to the repo.
func (r Rig) LockPath() string {
	switch r.Lock {
	case LockLocal:
		return LocalLockFile
	case LockCommitted:
	}
	return LockFile
}

// DefaultRuntime is the runtime a TypeScript repo that names none uses.
const DefaultRuntime = "node@26.14.0"

type SyncSettings struct {
	Branch string
	Every  time.Duration
	// Commit lists the slash paths sync may commit by itself.
	Commit []string
	// Manifest lists skills copied from other repos, which sync never commits.
	Manifest string
	// Quiet is how long a skill must stay unchanged before sync commits it.
	Quiet time.Duration
}

type UpgradeSettings struct {
	Every    Period
	Managers []Manager
}

// Period is how long an upgrade stays current before the timer's sync runs the next one.
type Period string

const (
	Daily  Period = "daily"
	Weekly Period = "weekly"
)

func (p Period) Duration() time.Duration {
	switch p {
	case Daily:
		return 24 * time.Hour
	case Weekly:
		return 7 * 24 * time.Hour
	}
	return 0
}

// Manager is a package manager `aqt-rig upgrade` runs.
type Manager string

const (
	Mise         Manager = "mise"
	BrewFormulae Manager = "brew-formulae"
)

// DefaultRig is what a repo without rig.yaml gets.
func DefaultRig() Rig {
	return Rig{
		Config:      YAML,
		SkillSource: DefaultSkillSource,
		Runtime:     Runtime{Use: DefaultRuntime, Install: InstallAuto},
		Lock:        LockCommitted,
		Sync: SyncSettings{
			Branch:   "main",
			Every:    time.Hour,
			Commit:   []string{"common/agents/skills"},
			Manifest: "common/agents/upstream-skills.json",
			Quiet:    10 * time.Minute,
		},
		Upgrade: UpgradeSettings{Every: Weekly, Managers: []Manager{Mise, BrewFormulae}},
	}
}

const rigFile = "rig.yaml"

// rigKeys are the keys rig.yaml may hold. LoadRig leaves profiles, default and modules to
// LoadProfiles, so a broken profile stops only what needs a profile.
var rigKeys = []string{"config", "runtime", "lock", "hooks", "sync", "upgrade", "profiles", "default", "modules", "skills"}

// LoadRig reads the settings in rig.yaml at the repo root, filling in the default for each
// missing key.
func LoadRig(repo string) (Rig, error) {
	var list Errors
	rig := readRig(repo, &list)
	if len(list) > 0 {
		return Rig{}, list
	}
	return rig, nil
}

func readRig(repo string, list *Errors) Rig {
	path := filepath.Join(repo, rigFile)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return DefaultRig()
	}
	top, p := readMapping(path, list, rigKeys...)
	return rigFrom(top, p)
}

// ParseRig reads the settings of a rig.yaml from its bytes, such as a commit has them, filling
// in the default for each missing key. No bytes are the defaults.
func ParseRig(data []byte) (Rig, error) {
	if data == nil {
		return DefaultRig(), nil
	}
	var list Errors
	top, p := parseMapping(rigFile, data, &list, rigKeys...)
	rig := rigFrom(top, p)
	if len(list) > 0 {
		return rig, list
	}
	return rig, nil
}

func rigFrom(top mapping, p problems) Rig {
	rig := DefaultRig()
	if format, ok := p.in("config").text(top["config"]); ok {
		rig.Config = Format(format)
		if rig.Config != YAML && rig.Config != TypeScript {
			p.in("config").add(top["config"], "%s is neither %s nor %s%s", format, YAML, TypeScript, Suggest(format, []string{string(YAML), string(TypeScript)}))
		}
	}
	readRuntime(p.in("runtime"), top["runtime"], &rig.Runtime)
	readLockMode(p.in("lock"), top["lock"], &rig)
	if rig.Config == TypeScript {
		for _, key := range []string{"profiles", "default", "modules"} {
			if top[key] != nil {
				p.in(key).add(top[key], "belongs in %s when config is ts", EntryFile)
			}
		}
		for _, e := range p.in("skills").pairs(top["skills"]) {
			if e.key != "source" {
				p.in("skills").in(e.key).add(e.keyNode, "belongs in %s when config is ts; rig.yaml holds only skills.source", EntryFile)
			}
		}
	}
	if source, ok := p.in("skills").in("source").text(lookupOrNil(top["skills"], "source")); ok {
		rig.SkillSource = strings.TrimSuffix(filepath.ToSlash(filepath.Clean(filepath.FromSlash(source))), "/")
		rig.skillSourceLine = lookup(top["skills"], "source").Line
	}
	if node := p.in("hooks").mapping(top["hooks"], "pre-push")["pre-push"]; node != nil {
		if err := node.Decode(&rig.Hooks.PrePush); err != nil {
			p.in("hooks").in("pre-push").add(node, "%s is neither true nor false", node.Value)
		}
		rig.prePushLine = node.Line
	}
	readSync(p.in("sync"), top["sync"], &rig.Sync)
	readUpgrade(p.in("upgrade"), top["upgrade"], &rig.Upgrade)
	return rig
}

// readLockMode reads lock. A repo without config: ts has no lock file, so there only its line is
// kept, for validate.
func readLockMode(p problems, node *yaml.Node, rig *Rig) {
	if node != nil && rig.Config != TypeScript {
		rig.lockLine = node.Line
		return
	}
	if mode, ok := p.text(node); ok {
		rig.Lock = LockMode(mode)
		known := []string{string(LockCommitted), string(LockLocal)}
		if !slices.Contains(known, mode) {
			p.add(node, "%s is neither %s nor %s%s", mode, LockCommitted, LockLocal, Suggest(mode, known))
		}
	}
}

func readRuntime(p problems, node *yaml.Node, runtime *Runtime) {
	m := p.mapping(node, "use", "install")
	if use, ok := p.in("use").text(m["use"]); ok {
		runtime.Use = use
	}
	if install, ok := p.in("install").text(m["install"]); ok {
		runtime.Install = InstallPolicy(install)
		known := []string{string(InstallAuto), string(InstallAsk), string(InstallNever)}
		if !slices.Contains(known, install) {
			p.in("install").add(m["install"], "%s is none of %s%s", install, strings.Join(known, ", "), Suggest(install, known))
		}
	}
}

func readSync(p problems, node *yaml.Node, sync *SyncSettings) {
	m := p.mapping(node, "branch", "every", "commit", "manifest", "quiet")
	if branch, ok := p.in("branch").text(m["branch"]); ok {
		sync.Branch = branch
	}
	if m["commit"] != nil {
		sync.Commit = p.in("commit").texts(m["commit"])
	}
	if manifest, ok := p.in("manifest").text(m["manifest"]); ok {
		sync.Manifest = manifest
	}
	readDuration(p.in("every"), m["every"], &sync.Every)
	if sync.Every < time.Minute {
		p.in("every").add(m["every"], "%s is shorter than a minute", sync.Every)
	}
	readDuration(p.in("quiet"), m["quiet"], &sync.Quiet)
}

func readUpgrade(p problems, node *yaml.Node, upgrade *UpgradeSettings) {
	m := p.mapping(node, "every", "managers")
	if every, ok := p.in("every").text(m["every"]); ok {
		upgrade.Every = Period(every)
		if upgrade.Every != Daily && upgrade.Every != Weekly {
			p.in("every").add(m["every"], "%s is neither %s nor %s%s", every, Daily, Weekly, Suggest(every, []string{string(Daily), string(Weekly)}))
		}
	}
	if m["managers"] == nil {
		return
	}
	known := []string{string(Mise), string(BrewFormulae)}
	upgrade.Managers = nil
	for _, item := range p.in("managers").items(m["managers"]) {
		manager := Manager(item.text)
		if manager != Mise && manager != BrewFormulae {
			p.in("managers").add(item.node, "unknown manager %s (known: %s, %s)%s", item.text, Mise, BrewFormulae, Suggest(item.text, known))
			continue
		}
		upgrade.Managers = append(upgrade.Managers, manager)
	}
}

func readDuration(p problems, node *yaml.Node, target *time.Duration) {
	text, ok := p.text(node)
	if !ok || text == "" {
		return
	}
	d, err := time.ParseDuration(text)
	if err != nil {
		p.add(node, "%s is not a duration such as 10m or 1h", text)
		return
	}
	*target = d
}

// Machine is this machine's machine.yaml: where its repo is, which profile it uses, the id that
// names it in machines.yaml and in reports, and where it reports to.
type Machine struct {
	Repo    string
	Profile string
	ID      string
	Report  *Report
}

// Report is where every sync, apply and upgrade sends this machine's status: an https URL, or an
// http URL on this machine.
type Report struct {
	URL string
}

// MachineFile is where a home folder keeps its machine.yaml.
func MachineFile(home string) string {
	return filepath.Join(home, ".config", "aqt-rig", "machine.yaml")
}

// ReportTokenFile holds the token a report sends, one line, never printed.
func ReportTokenFile(home string) string {
	return filepath.Join(home, ".config", "aqt-rig", "report.token")
}

// LoadMachine reads machine.yaml. A missing file is an empty Machine.
func LoadMachine(home string) (Machine, error) {
	path := MachineFile(home)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return Machine{}, nil
	}
	var list Errors
	m, p := readMapping(path, &list, "repo", "profile", "id", "report")
	repo, _ := p.in("repo").text(m["repo"])
	profile, _ := p.in("profile").text(m["profile"])
	machine := Machine{Profile: profile}
	if id, ok := p.in("id").text(m["id"]); ok {
		if !validID(id) {
			p.in("id").add(m["id"], "%s is not a machine id: 1 to 64 letters, digits, dots, dashes or underscores", id)
		}
		machine.ID = id
	}
	if !absent(m["report"]) {
		report := p.in("report").mapping(m["report"], "url")
		if url, ok := p.in("report").in("url").text(report["url"]); ok {
			if err := checkReportURL(url); err != nil {
				p.in("report").in("url").add(report["url"], "%v", err)
			}
			machine.Report = &Report{URL: url}
		} else {
			p.in("report").add(m["report"], "url is missing")
		}
	}
	if len(list) > 0 {
		return Machine{}, list
	}
	machine.Repo = ExpandHome(repo, home)
	return machine, nil
}

// checkReportURL allows https anywhere and http only to this machine, since the report carries a
// token and the machine's state.
func checkReportURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%s is not a URL such as https://hub.example/api/report", raw)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
			return nil
		}
		return fmt.Errorf("%s is http to another machine; use https, or http only to localhost", raw)
	}
	return fmt.Errorf("%s is neither https nor http", raw)
}

// SaveMachine writes machine.yaml and reports whether it changed. An unchanged file is not
// rewritten.
func SaveMachine(home string, machine Machine) (bool, error) {
	fields := map[string]any{"repo": machine.Repo, "profile": machine.Profile}
	if machine.ID != "" {
		fields["id"] = machine.ID
	}
	if machine.Report != nil {
		fields["report"] = map[string]string{"url": machine.Report.URL}
	}
	data, err := yaml.Marshal(fields)
	if err != nil {
		return false, err
	}
	path := MachineFile(home)
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, data, 0o600)
}

// RepoPath is where new and init <git-url> write a repo that need not exist yet: the flag, then
// the environment, then machine.yaml, then ~/.dotfiles. Every other command uses FindRepo.
func RepoPath(flag, env string, machine Machine, home string) string {
	for _, candidate := range []string{flag, env, machine.Repo} {
		if candidate != "" {
			return ExpandHome(candidate, home)
		}
	}
	return filepath.Join(home, ".dotfiles")
}

// ExpandHome turns a leading ~ into the home folder.
func ExpandHome(path, home string) string {
	if path == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(home, filepath.FromSlash(rest))
	}
	return path
}

func readIfExists(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(data), err
}
