package config_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
)

const evaluated = `{"profiles":{"win":{"os":"windows","include":["base/rig.ts#base"],"vars":{"FLAG":"yes","N":600000}},
"lin":{"os":"linux","include":["base/rig.ts#base","base/rig.ts#extra"]}},
"default":{"windows":"win","linux":"lin"},
"modules":{"base/rig.ts#extra":{"dir":"base","afterLink":[],"link":{"~/.b":"b"}},
"base/rig.ts#base":{"link":{"~/.z":"z","~/.a":"a"},"dir":"base","install":[{"name":"one","run":"echo one\necho two"}]}}}`

const baseRig = "import { module } from \"../.rig/aqt-rig.ts\";\n\nexport const base = module(import.meta, {});\n\nexport const extra = module(import.meta, {});\n"

// tsRepo writes a TypeScript repo whose rig.lock.yaml is fresh.
func tsRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, "rig.yaml", "config: ts\n")
	write(t, root, "rig.ts", "export default rig({});\n")
	write(t, root, ".gitattributes", config.LockAttribute+"\n")
	write(t, root, "base/rig.ts", baseRig)
	write(t, root, "base/a", "")
	write(t, root, "base/z", "")
	write(t, root, "base/b", "")
	writeLock(t, root, evaluated)
	return root
}

func writeLock(t *testing.T, root, json string) {
	t.Helper()
	files := map[string][]byte{}
	for _, file := range []string{"rig.ts", "base/rig.ts"} {
		data, err := os.ReadFile(filepath.Join(root, file))
		if err != nil {
			t.Fatal(err)
		}
		files[file] = data
	}
	lock, err := config.RenderLock(config.DefaultRuntime, files, []byte(json))
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, config.LockFile, string(lock))
}

func lockState(t *testing.T, root string) config.LockStatus {
	t.Helper()
	status, err := config.CheckLock(root)
	if err != nil {
		t.Fatal(err)
	}
	return status
}

func TestTheLockFileIsTheSameBytesForTheSameInputs(t *testing.T) {
	lf := map[string][]byte{"rig.ts": []byte("a\nb\n")}
	crlf := map[string][]byte{"rig.ts": []byte("a\r\nb\r\n")}
	one, err := config.RenderLock("node@26.14.0", lf, []byte(evaluated))
	if err != nil {
		t.Fatal(err)
	}
	two, err := config.RenderLock("node@26.14.0", crlf, []byte(evaluated))
	if err != nil {
		t.Fatal(err)
	}
	if string(one) != string(two) {
		t.Errorf("CRLF in an input changed the lock file:\n%s\n%s", one, two)
	}
	if strings.Contains(string(one), "\r") {
		t.Errorf("lock file has CRLF:\n%s", one)
	}
	_, body, _ := strings.Cut(string(one), "  output: ")
	_, body, _ = strings.Cut(body, "\n")
	wantBody := `profiles:
  lin:
    os: linux
    include:
      - base/rig.ts#base
      - base/rig.ts#extra
  win:
    os: windows
    include:
      - base/rig.ts#base
    vars:
      FLAG: "yes"
      N: 600000
default:
  linux: lin
  windows: win
modules:
  base/rig.ts#base:
    dir: base
    install:
      - name: one
        run: |-
          echo one
          echo two
    link:
      ~/.z: z
      ~/.a: a
  base/rig.ts#extra:
    dir: base
    link:
      ~/.b: b
    afterLink: []
`
	if body != wantBody {
		t.Errorf("body:\n%s\nwant:\n%s", body, wantBody)
	}
}

func TestAFreshLockFileLoadsLikeRigYAML(t *testing.T) {
	root := tsRepo(t)
	if s := lockState(t, root); s.State != config.LockFresh {
		t.Fatalf("state = %s (%s)", s.State, s.Why)
	}
	plan, err := config.Load(root, "win", config.Windows)
	if err != nil {
		t.Fatal(err)
	}
	wantLinks := []config.Link{{"~/.z", "base/z"}, {"~/.a", "base/a"}}
	if !reflect.DeepEqual(plan.Links, wantLinks) {
		t.Errorf("links = %v, want %v", plan.Links, wantLinks)
	}
	if plan.Vars["FLAG"] != "yes" || plan.Vars["N"] != "600000" {
		t.Errorf("vars = %v", plan.Vars)
	}
	if !reflect.DeepEqual(plan.Install, []config.Step{{Name: "one", Run: "echo one\necho two", Dir: filepath.Join(root, "base")}}) {
		t.Errorf("install = %v", plan.Install)
	}
}

func TestATypeScriptRepoWithoutAProfileForThisOSNamesRigTS(t *testing.T) {
	root := tsRepo(t)
	_, err := config.Load(root, "", config.Mac)
	want := filepath.Join(root, "rig.ts") + ": no profile is for mac; the profiles are:\n  lin  linux\n  win  windows\nadd a profile for mac under profiles in rig.ts"
	if err == nil || err.Error() != want {
		t.Errorf("error = %v\nwant %s", err, want)
	}
}

func TestAStaleLockFileNamesTheChangedFileAndStopsLoad(t *testing.T) {
	root := tsRepo(t)
	write(t, root, "base/rig.ts", baseRig+"// changed\n")
	s := lockState(t, root)
	if s.State != config.LockStale || s.Why != "base/rig.ts changed since it was generated" {
		t.Fatalf("state = %s (%s)", s.State, s.Why)
	}
	_, err := config.Load(root, "win", config.Windows)
	if err == nil || !strings.Contains(err.Error(), "rig.lock.yaml: is stale: base/rig.ts changed") {
		t.Errorf("Load = %v", err)
	}
}

func TestAnInputCheckedOutWithCRLFKeepsTheLockFileFresh(t *testing.T) {
	root := tsRepo(t)
	write(t, root, "base/rig.ts", strings.ReplaceAll(baseRig, "\n", "\r\n"))
	if s := lockState(t, root); s.State != config.LockFresh {
		t.Errorf("state = %s (%s)", s.State, s.Why)
	}
}

func TestAHandEditedLockFileIsEdited(t *testing.T) {
	root := tsRepo(t)
	path := filepath.Join(root, config.LockFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, config.LockFile, strings.Replace(string(data), "~/.b: b", "~/.b: c", 1))
	if s := lockState(t, root); s.State != config.LockEdited {
		t.Errorf("state = %s (%s)", s.State, s.Why)
	}
	if _, err := config.Load(root, "win", config.Windows); err == nil || !strings.Contains(err.Error(), "changed by hand") {
		t.Errorf("Load = %v", err)
	}
}

func TestAKeyAboveTheGeneratedBlockMakesTheLockFileEdited(t *testing.T) {
	root := tsRepo(t)
	data, err := os.ReadFile(filepath.Join(root, config.LockFile))
	if err != nil {
		t.Fatal(err)
	}
	at := strings.Index(string(data), "generated:")
	write(t, root, config.LockFile, string(data[:at])+"modules: {added: {link: {~/.bashrc: b}}}\n"+string(data[at:]))
	if s := lockState(t, root); s.State != config.LockEdited {
		t.Errorf("state = %s (%s); the output hash does not cover a key above the block, so it may not be read", s.State, s.Why)
	}
}

func TestAMissingLockFileIsMissing(t *testing.T) {
	root := tsRepo(t)
	if err := os.Remove(filepath.Join(root, config.LockFile)); err != nil {
		t.Fatal(err)
	}
	if s := lockState(t, root); s.State != config.LockMissing {
		t.Errorf("state = %s", s.State)
	}
}

func TestAProblemInAModuleIsOnTheLineThatExportsIt(t *testing.T) {
	root := tsRepo(t)
	if err := os.Remove(filepath.Join(root, "base", "b")); err != nil {
		t.Fatal(err)
	}
	_, list := config.Check(root)
	var got []string
	for _, e := range list {
		got = append(got, e.Error())
	}
	want := []string{
		filepath.Join(root, "base", "rig.ts") + ":5: module base/rig.ts#extra: unknown key afterLink; did you mean after-link?",
		filepath.Join(root, "base", "rig.ts") + ":5: module base/rig.ts#extra: link: ~/.b: b does not exist; did you mean a?",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestOnlyConfigTSInRigYAMLMakesARepoTypeScript(t *testing.T) {
	root := repo(t)
	write(t, root, "rig.ts", "an unrelated file\n")
	if _, err := config.Load(root, "dev", config.Linux); err != nil {
		t.Errorf("a YAML repo with an unrelated rig.ts: %v", err)
	}
	write(t, root, "rig.yaml", "config: ts\n"+rigProfiles)
	if _, err := config.LoadRig(root); err == nil || !strings.Contains(err.Error(), "profiles: belongs in rig.ts when config is ts") {
		t.Errorf("LoadRig = %v", err)
	}
}

func TestRigYAMLMayDeclareModulesInline(t *testing.T) {
	root := t.TempDir()
	write(t, root, "files/a", "")
	write(t, root, "rig.yaml", "modules:\n  shell: {dir: files, link: {~/.a: a}}\nprofiles:\n  lin: {os: linux, include: [shell]}\n")
	plan, err := config.Load(root, "lin", config.Linux)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan.Links, []config.Link{{"~/.a", "files/a"}}) {
		t.Errorf("links = %v", plan.Links)
	}
}

func TestALockFileOfAnotherFormat(t *testing.T) {
	for _, c := range []struct {
		format string
		want   config.LockState
	}{
		{"0", config.LockFresh},
		{"2", config.LockNewer},
	} {
		root := tsRepo(t)
		path := filepath.Join(root, config.LockFile)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		write(t, root, config.LockFile, strings.Replace(string(data), "  format: 1\n", "  format: "+c.format+"\n", 1))
		if s := lockState(t, root); s.State != c.want {
			t.Errorf("format %s: state = %s (%s), want %s", c.format, s.State, s.Why, c.want)
		}
	}
	_, err := config.Load(func() string {
		root := tsRepo(t)
		data, _ := os.ReadFile(filepath.Join(root, config.LockFile))
		write(t, root, config.LockFile, strings.Replace(string(data), "  format: 1\n", "  format: 2\n", 1))
		return root
	}(), "win", config.Windows)
	if err == nil || !strings.Contains(err.Error(), "written by a newer aqt-rig (format 2, this one reads up to 1); upgrade aqt-rig") {
		t.Errorf("Load = %v", err)
	}
}

func TestALockFileThatCannotBeReadIsReportedOnItsPath(t *testing.T) {
	root := tsRepo(t)
	path := filepath.Join(root, config.LockFile)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := config.Load(root, "win", config.Windows)
	if err == nil || !strings.Contains(err.Error(), path+": cannot be read") {
		t.Errorf("Load = %v", err)
	}
}

func TestAFileNameThatYAMLWouldMisreadKeepsTheLockFileReadable(t *testing.T) {
	root := tsRepo(t)
	write(t, root, "base/part #old.ts", "export {};\n")
	files := map[string][]byte{"rig.ts": []byte("export default rig({});\n"), "base/rig.ts": []byte(baseRig), "base/part #old.ts": []byte("export {};\n")}
	lock, err := config.RenderLock(config.DefaultRuntime, files, []byte(evaluated))
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, config.LockFile, string(lock))
	if s := lockState(t, root); s.State != config.LockFresh || !slices.Contains(s.Files, "base/part #old.ts") {
		t.Errorf("state = %s (%s), files %q\n%s", s.State, s.Why, s.Files, lock)
	}
}

func TestTheSkillsBlockAndItsDefaults(t *testing.T) {
	root := repo(t)
	write(t, root, "common/agents/skills/review/SKILL.md", "# review\n")
	settings, err := config.LoadSkills(root)
	if err != nil || len(settings.Agents) != 0 || settings.Source != config.DefaultSkillSource {
		t.Errorf("without a skills block: %+v %v", settings, err)
	}
	write(t, root, "rig.yaml", rigProfiles+"skills:\n  agents:\n    opencode: {dir: ~/.config/opencode/skills}\n    claude: {exclude: [pdf-*]}\n  requires: {review: gh}\n")
	settings, err = config.LoadSkills(root)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range settings.Agents {
		got = append(got, a.Name+" "+a.Dir+" "+strings.Join(a.Exclude, ","))
	}
	want := []string{"claude ~/.claude/skills pdf-*", "opencode ~/.config/opencode/skills "}
	if !reflect.DeepEqual(got, want) || settings.Requires["review"] != "gh" {
		t.Errorf("agents %q, requires %v", got, settings.Requires)
	}
}

func TestAnAgentFolderThatClimbsOutOfHomeIsAProblem(t *testing.T) {
	root := repo(t)
	write(t, root, "rig.yaml", rigProfiles+"skills:\n  agents:\n    shared: {dir: ~/../shared}\n")
	if _, err := config.LoadSkills(root); err == nil || !strings.Contains(err.Error(), "~/../shared is not in the home folder") {
		t.Errorf("LoadSkills = %v", err)
	}
}

func TestAMalformedExcludePatternIsAProblem(t *testing.T) {
	root := repo(t)
	write(t, root, "rig.yaml", rigProfiles+"skills:\n  agents:\n    claude: {exclude: ['review[']}\n")
	if _, err := config.LoadSkills(root); err == nil || !strings.Contains(err.Error(), "review[ is not a glob pattern") {
		t.Errorf("LoadSkills = %v", err)
	}
}

func TestTheLockFileKeepsASkillsBlockTheLoaderMustReject(t *testing.T) {
	json := `{"profiles": {}, "skills": {"agents": ["claude"], "requires": "pdf"}}`
	lock, err := config.RenderLock(config.DefaultRuntime, map[string][]byte{}, []byte(json))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lock), "agents:\n    - claude") || !strings.Contains(string(lock), "requires: pdf") {
		t.Errorf("lock file:\n%s", lock)
	}
}

func TestAgentsWithTheSameOrNestedFoldersAreAProblem(t *testing.T) {
	root := repo(t)
	write(t, root, "rig.yaml", rigProfiles+"skills:\n  agents:\n    a: {dir: ~/skills}\n    b: {dir: ~/skills/inner}\n    c: {dir: ~/skills/}\n")
	_, err := config.LoadSkills(root)
	if err == nil || !strings.Contains(err.Error(), "b: ~/skills/inner overlaps ~/skills of agent a") {
		t.Errorf("LoadSkills = %v", err)
	}
}

func TestALeftoverSkillProfilesFileFailsOnlyTheSkills(t *testing.T) {
	root := repo(t)
	write(t, root, "common/agents/skill-profiles.json", `{"claude": {"exclude": []}}`)
	if _, err := config.Load(root, "dev", config.Linux); err != nil {
		t.Errorf("Load = %v", err)
	}
	if _, err := config.LoadSkills(root); err == nil || !strings.Contains(err.Error(), "skill-profiles.json: is not read any more") {
		t.Errorf("LoadSkills = %v", err)
	}
}

func TestTheSkillSourceMustBeASyncCommitFolder(t *testing.T) {
	root := repo(t)
	write(t, root, "shared/skills/review/SKILL.md", "# review\n")
	write(t, root, "rig.yaml", rigProfiles+"sync: {commit: [shared]}\nskills:\n  source: shared/skills\n  agents: {claude: {}}\n")
	_, list := config.Check(root)
	if !slices.ContainsFunc(list, func(e *config.Error) bool {
		return strings.HasSuffix(e.Error(), "skills: source: shared/skills is not one of the sync.commit folders (shared), where sync looks for skills")
	}) {
		t.Errorf("problems: %v", []*config.Error(list))
	}
}

func TestATypeScriptRepoKeepsOnlyTheSkillSourceInRigYAML(t *testing.T) {
	root := tsRepo(t)
	write(t, root, "rig.yaml", "config: ts\nskills:\n  source: common/agents/skills\n  agents: {claude: {}}\n")
	if _, err := config.LoadRig(root); err == nil || !strings.Contains(err.Error(), "skills: agents: belongs in rig.ts when config is ts; rig.yaml holds only skills.source") {
		t.Errorf("LoadRig = %v", err)
	}
}

func TestAgentFoldersThatDifferOnlyInCaseOverlapWhereCaseIsIgnored(t *testing.T) {
	root := repo(t)
	write(t, root, "rig.yaml", rigProfiles+"skills:\n  agents:\n    a: {dir: ~/Skills}\n    b: {dir: ~/skills/inner}\n")
	_, err := config.LoadSkills(root)
	ignoresCase := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	if overlaps := err != nil && strings.Contains(err.Error(), "overlaps"); overlaps != ignoresCase {
		t.Errorf("LoadSkills = %v", err)
	}
	// The two small sigmas and the capital one are one letter to such a file system.
	write(t, root, "rig.yaml", rigProfiles+"skills:\n  agents:\n    a: {dir: ~/Σ}\n    b: {dir: ~/ς/inner}\n")
	_, err = config.LoadSkills(root)
	if overlaps := err != nil && strings.Contains(err.Error(), "overlaps"); overlaps != ignoresCase {
		t.Errorf("LoadSkills with sigmas = %v", err)
	}
}

func TestASourceOutsideTheSyncCommitFoldersStopsTheSkills(t *testing.T) {
	root := repo(t)
	write(t, root, "shared/skills/review/SKILL.md", "# review\n")
	write(t, root, "rig.yaml", rigProfiles+"skills:\n  source: shared/skills\n")
	if _, err := config.LoadSkills(root); err == nil || !strings.Contains(err.Error(), "source: shared/skills is not one of the sync.commit folders") {
		t.Errorf("LoadSkills without agents = %v", err)
	}
	write(t, root, "rig.yaml", rigProfiles+"skills:\n  source: shared/skills\n  agents: {claude: {}}\n")
	if _, err := config.LoadSkills(root); err == nil || !strings.Contains(err.Error(), "is not one of the sync.commit folders") {
		t.Errorf("LoadSkills with an agent = %v", err)
	}
}

func TestALockFileThatRepeatsAKeyIsEdited(t *testing.T) {
	root := tsRepo(t)
	data, err := os.ReadFile(filepath.Join(root, config.LockFile))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(data), "      ~/.b: b\n", "      ~/.b: b\n      ~/.b: c\n", 1)
	head, body, _ := strings.Cut(text, "profiles:")
	body = "profiles:" + body
	sum := sha256.Sum256([]byte(body))
	head = regexp.MustCompile(`output: [0-9a-f]+`).ReplaceAllString(head, "output: "+hex.EncodeToString(sum[:])[:16])
	write(t, root, config.LockFile, head+body)
	if s := lockState(t, root); s.State != config.LockEdited || s.Why != "it repeats the key ~/.b" {
		t.Errorf("state = %s (%s)", s.State, s.Why)
	}
}

func TestATypeScriptRepoWithoutTheMergeAttributeIsAProblem(t *testing.T) {
	root := tsRepo(t)
	if err := os.Remove(filepath.Join(root, ".gitattributes")); err != nil {
		t.Fatal(err)
	}
	_, list := config.Check(root)
	if !slices.ContainsFunc(list, func(e *config.Error) bool {
		return strings.HasSuffix(e.Error(), ".gitattributes: has no line rig.lock.yaml merge=aqt-rig-lock, so two machines that build conflict in rig.lock.yaml")
	}) {
		t.Errorf("problems: %v", []*config.Error(list))
	}
}

func TestATSConfigWithoutTheTypesRootDirIsAProblem(t *testing.T) {
	root := tsRepo(t)
	write(t, root, "tsconfig.json", "{\n  // for tsc\n  \"compilerOptions\": { \"strict\": true, },\n}\n")
	about := func(e *config.Error) bool { return strings.Contains(e.Error(), "tsconfig.json") }
	if _, list := config.Check(root); slices.ContainsFunc(list, about) {
		t.Errorf("a repo that imports no ./$rig.ts has problems: %v", []*config.Error(list))
	}
	write(t, root, "tools/rig.ts", "import { module } from './$rig.ts';\n")
	want := `tsconfig.json: compilerOptions has no "rootDirs": [".", ".rig/types"], so tsc cannot find ./$rig.ts and checks no link or generate source; add that line to compilerOptions`
	if _, list := config.Check(root); !slices.ContainsFunc(list, func(e *config.Error) bool { return strings.HasSuffix(e.Error(), want) }) {
		t.Errorf("problems: %v", []*config.Error(list))
	}
	write(t, root, "tsconfig.json", "{\n  // for tsc\n  \"compilerOptions\": { \"rootDirs\": [\"./\", \"./.rig/types/\"], },\n}\n")
	if _, list := config.Check(root); slices.ContainsFunc(list, about) {
		t.Errorf("problems: %v", []*config.Error(list))
	}
}

func TestALockFileBuiltWithOlderHelpersIsStale(t *testing.T) {
	root := tsRepo(t)
	data, err := os.ReadFile(filepath.Join(root, config.LockFile))
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, config.LockFile, strings.Replace(string(data), "  helpers: 1\n", "  helpers: 0\n", 1))
	if s := lockState(t, root); s.State != config.LockStale || !strings.Contains(s.Why, "helpers version 0") {
		t.Errorf("state = %s (%s)", s.State, s.Why)
	}
}

func TestAnInputThatIsNowALinkMakesTheLockFileStale(t *testing.T) {
	root := tsRepo(t)
	moved := filepath.Join(t.TempDir(), "rig.ts")
	if err := os.Rename(filepath.Join(root, "base", "rig.ts"), moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, filepath.Join(root, "base", "rig.ts")); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	if s := lockState(t, root); s.State != config.LockStale {
		t.Errorf("state = %s (%s)", s.State, s.Why)
	}
}

func problemsOf(root string) []string {
	_, list := config.Check(root)
	var problems []string
	for _, e := range list {
		problems = append(problems, e.Error())
	}
	return problems
}

func TestALocalLockFileLivesInTheRigFolderAndNeedsNoMergeAttribute(t *testing.T) {
	root := tsRepo(t)
	write(t, root, "rig.yaml", "config: ts\nlock: local\n")
	if err := os.Remove(filepath.Join(root, ".gitattributes")); err != nil {
		t.Fatal(err)
	}
	if s := lockState(t, root); s.State != config.LockMissing {
		t.Errorf("with only a lock file at the root: %s (%s)", s.State, s.Why)
	}
	want := filepath.Join(root, config.LockFile) + ": is not read while rig.yaml says lock: local; remove it with git rm rig.lock.yaml, then commit"
	if problems := problemsOf(root); !slices.Contains(problems, want) {
		t.Errorf("problems: %q", problems)
	}
	write(t, root, config.LocalLockFile, mustReadFile(t, filepath.Join(root, config.LockFile)))
	if err := os.Remove(filepath.Join(root, config.LockFile)); err != nil {
		t.Fatal(err)
	}
	if s := lockState(t, root); s.State != config.LockFresh {
		t.Errorf("the local lock file: %s (%s)", s.State, s.Why)
	}
	if problems := problemsOf(root); slices.ContainsFunc(problems, func(p string) bool {
		return strings.Contains(p, "lock") || strings.Contains(p, ".gitattributes")
	}) {
		t.Errorf("problems: %q", problems)
	}
	write(t, root, "base/rig.ts", baseRig+"// edited\n")
	if _, err := config.Load(root, "lin", config.Linux); err == nil || !strings.HasSuffix(err.Error(), "is stale: base/rig.ts changed since it was generated; run aqt-rig build or aqt-rig apply") {
		t.Errorf("a stale local lock file: %v", err)
	}
}

func TestALeftoverLocalLockFileIsAProblemWhenTheLockIsCommitted(t *testing.T) {
	root := tsRepo(t)
	write(t, root, config.LocalLockFile, mustReadFile(t, filepath.Join(root, config.LockFile)))
	want := filepath.Join(root, filepath.FromSlash(config.LocalLockFile)) + ": is not read while rig.yaml says lock: committed; delete it"
	if problems := problemsOf(root); !slices.Contains(problems, want) {
		t.Errorf("problems: %q", problems)
	}
}

func TestTheLockSettingIsCommittedOrLocalAndNeedsTypeScript(t *testing.T) {
	root := t.TempDir()
	for text, want := range map[string]string{
		"config: ts\nlock: locall\n":    "lock: locall is neither committed nor local; did you mean local?",
		"config: ts\nlock: committed\n": "",
	} {
		write(t, root, "rig.yaml", text)
		_, err := config.LoadRig(root)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: %v", text, err)
		}
	}
}

// A YAML repo has no lock file, so lock there is a problem validate reports, and one that never
// stops what reads rig.yaml, such as sync.
func TestLockInAYAMLRepoIsAProblemOnlyValidateReports(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "lock: local\n"+rigProfiles)
	if _, err := config.LoadRig(root); err != nil {
		t.Errorf("LoadRig = %v", err)
	}
	want := filepath.Join(root, "rig.yaml") + ":1: lock: says where rig.lock.yaml lives, and a repo without config: ts has none; remove it"
	if problems := problemsOf(root); !slices.Contains(problems, want) {
		t.Errorf("problems: %q", problems)
	}
}

func TestThePrePushHookNeedsACommittedLockFile(t *testing.T) {
	root := tsRepo(t)
	want := filepath.Join(root, "rig.yaml") + ":2: hooks: pre-push: checks a committed rig.lock.yaml, so it needs config: ts and lock: committed"
	for text, problem := range map[string]bool{
		"config: ts\nhooks: {pre-push: true}\n":                 false,
		"config: ts\nhooks: {pre-push: true}\nlock: local\n":    true,
		"config: yaml\nhooks: {pre-push: true}\n" + rigProfiles: true,
	} {
		write(t, root, "rig.yaml", text)
		if got := slices.Contains(problemsOf(root), want); got != problem {
			t.Errorf("%q: problem %v, want %v: %q", text, got, problem, problemsOf(root))
		}
	}
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
