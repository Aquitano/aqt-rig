package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/status"
)

// Every command prints one JSON document with --json, and only status, validate and why print
// one that is not the envelope.
func TestEveryCommandPrintsOneDocumentWithJSON(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	for _, path := range cli.CommandPaths() {
		name := strings.Join(path, " ")
		code := f.run(append(path, "--repo", f.repo, "--json")...)
		var document any
		if err := json.Unmarshal(f.out.Bytes(), &document); err != nil || !strings.HasSuffix(f.out.String(), "}\n") && !strings.HasSuffix(f.out.String(), "]\n") {
			t.Errorf("aqt-rig %s --json printed no one document: %v\n%s", name, err, f.out.String())
			continue
		}
		if slices.Contains([]string{"status", "validate", "why"}, name) && code != 2 {
			continue
		}
		envelope, _ := document.(map[string]any)
		if envelope["schema_version"] != 1.0 || envelope["command"] != name || envelope["exit_code"] != float64(code) {
			t.Errorf("aqt-rig %s --json exited %d and printed:\n%s", name, code, f.out.String())
		}
	}
}

// timer on and timer off are two commands to the person who types them, so the envelope names both
// words.
func TestTheEnvelopeNamesTheWordAfterTimer(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	if off := document(t, f.expect(0, "--repo", f.repo, "timer", "off", "--json")); off["command"] != "timer off" {
		t.Errorf("timer off --json printed %v", off)
	}
}

// Wrong usage stops the parser before it reads a later --json, so any argument before -- that
// is --json, or --json= with a true value, asks for the envelope.
func TestWrongUsagePrintsTheEnvelopeForEverySpellingOfJSON(t *testing.T) {
	t.Parallel()
	f := setup(t)
	for _, args := range [][]string{
		{"apply", "--nope", "--json"},
		{"apply", "--nope", "--json=true"},
		{"apply", "--nope", "--json=1"},
		{"apply", "--nope", "--json=T"},
		{"apply", "--nope", "--help", "--json=1"},
		{"apply", "--home", "--json"},
	} {
		if usage := document(t, f.expect(2, args...)); usage["exit_code"] != 2.0 || usage["error"] == nil || usage["error_code"] != "usage" {
			t.Errorf("aqt-rig %s printed %v", strings.Join(args, " "), usage)
		}
	}
	for _, args := range [][]string{{"apply", "--nope", "--json=false"}, {"apply", "--nope", "--", "--json"}} {
		if out := f.expect(2, args...); out != "" {
			t.Errorf("aqt-rig %s printed:\n%s", strings.Join(args, " "), out)
		}
	}
}

// The envelope holds what was printed, whichever flag printed it.
func TestVersionAndHelpGoIntoTheEnvelope(t *testing.T) {
	t.Parallel()
	f := setup(t)
	for args, want := range map[string]string{"--version --json": "1.2.3", "apply --help --json": "--dry-run", "--version --help --json": "Usage:"} {
		result, _ := document(t, f.expect(0, strings.Fields(args)...))["result"].(map[string]any)
		if text, _ := result["text"].(string); !strings.Contains(text, want) || len(result) != 1 || f.err.Len() > 0 {
			t.Errorf("aqt-rig %s: %v\n%s", args, result, f.err.String())
		}
	}
}

// A step that starts a program which keeps its output open, as a service does, gets the files
// aqt-rig got, so apply ends with the step and does not wait for the program.
func TestAStepThatLeavesAProgramRunningDoesNotHoldApply(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the program left running holds the output file, and Windows cannot remove the test's folder then")
	}
	f := setup(t)
	f.setModule(rigtest.Module{Dir: "base", Install: []rigtest.Step{{Name: "service", Check: "false", Run: "sleep 20 &"}}})
	for _, args := range [][]string{{"apply"}, {"apply", "--json"}} {
		dir := t.TempDir()
		stdout, _ := os.Create(filepath.Join(dir, "stdout"))
		stderr, _ := os.Create(filepath.Join(dir, "stderr"))
		f.configure = func(sys *cli.System) { sys.Stdout, sys.Stderr = stdout, stderr }
		started := time.Now()
		if code := f.run(append(args, "--repo", f.repo)...); code != 0 || time.Since(started) > 10*time.Second {
			t.Errorf("aqt-rig %s: exit %d after %s", strings.Join(args, " "), code, time.Since(started).Round(time.Second))
		}
	}
}

// document is the JSON document out, failing the test when it is none.
func document(t *testing.T, out string) map[string]any {
	t.Helper()
	var document map[string]any
	if err := json.Unmarshal([]byte(out), &document); err != nil {
		t.Fatalf("no JSON document: %v\n%s", err, out)
	}
	return document
}

// What sync and apply print as their result is what status --json says of them right after.
func TestSyncAndApplyResultsAreWhatStatusSays(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.writeBase(`m.json("~/prefs.json", { flag: true });`)
	f.withRemote()
	repo := []string{"--repo", f.repo, "--json"}
	preview, _ := document(t, f.expect(0, append(repo, "sync", "--dry-run")...))["result"].(map[string]any)
	if preview["dry_run"] != true || preview["apply"] != nil {
		t.Errorf("sync --dry-run --json: %v", preview)
	}
	synced, _ := document(t, f.expect(0, append(repo, "sync")...))["result"].(map[string]any)
	status := document(t, f.expect(0, append(repo, "status")...))
	if sync, _ := synced["sync"].(map[string]any); sync["state"] != "ok" || !reflect.DeepEqual(sync, status["sync"]) {
		t.Errorf("sync --json says\n%v\nstatus --json says\n%v", synced["sync"], status["sync"])
	}
	apply, _ := synced["apply"].(map[string]any)
	if changes, _ := apply["changes"].(map[string]any); len(changes) == 0 {
		t.Errorf("sync --json's apply changed nothing: %v", apply)
	}
	if items, _ := apply["items"].([]any); len(items) == 0 || apply["dry_run"] != false {
		t.Errorf("sync --json omitted its apply decisions: %v", synced)
	}
	for _, decided := range []string{"waiting", "dry_run", "profile", "complete", "incomplete", "items"} {
		delete(apply, decided)
	}
	if !reflect.DeepEqual(apply, status["apply"]) {
		t.Errorf("sync --json's apply says\n%v\nstatus --json says\n%v", synced["apply"], status["apply"])
	}
	f.write(f.home, "prefs.json", `{"flag": false}`)
	checked, _ := document(t, f.expect(0, append(repo, "sync")...))["result"].(map[string]any)
	settings, _ := checked["settings"].(map[string]any)
	items, _ := settings["items"].([]any)
	if checked["apply"] != nil || settings["dry_run"] != false || settings["state"] != "ok" || len(items) != 1 {
		t.Fatalf("a sync with nothing new to apply reports its settings check under settings, not apply: %v", checked)
	}
	key := map[string]any{"path": "flag", "segments": []any{"flag"}, "outcome": "wrote", "reason": "reset"}
	if item, _ := items[0].(map[string]any); item["action"] != "update" || !reflect.DeepEqual(item["keys"], []any{key}) {
		t.Errorf("sync --json's settings name the key it put back: %v", items)
	}
	f.write(f.home, "prefs.json", `{"flag": false}`)
	applied, _ := document(t, f.expect(0, append(repo, "apply")...))["result"].(map[string]any)
	for _, decided := range []string{"waiting", "dry_run", "profile", "complete", "incomplete", "items"} {
		delete(applied, decided)
	}
	if status := document(t, f.expect(0, append(repo, "status")...)); applied["state"] != "ok" || !reflect.DeepEqual(applied, status["apply"]) {
		t.Errorf("apply --json says\n%v\nstatus --json says\n%v", applied, status["apply"])
	}
}

func TestUpgradeResultIsWhatStatusSays(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	tools := func(version string) string {
		return `{"go": [{"version": "` + version + `", "installed": true, "active": true}]}`
	}
	f.machine.tools = []string{tools("1.27.1"), tools("1.27.2")}
	upgraded, _ := document(t, f.expect(0, "--repo", f.repo, "upgrade", "--json"))["result"].(map[string]any)
	status := document(t, f.expect(0, "--repo", f.repo, "status", "--json"))
	if managers, _ := upgraded["managers"].([]any); len(managers) == 0 || !reflect.DeepEqual(upgraded, status["upgrade"]) {
		t.Errorf("upgrade --json says\n%v\nstatus --json says\n%v", upgraded, status["upgrade"])
	}
}

// diff --json leaves out every value the text leaves out: a sensitive leaf, and the diff of a
// file written whole that holds a sensitive value.
func TestDiffJSONHidesWhatTheTextHides(t *testing.T) {
	t.Parallel()
	f := setup(t)
	needVarlock(t)
	f.write(f.repo, ".env.schema", "NPM_AUTH_TOKEN=\n")
	f.write(f.repo, ".env.local", "NPM_AUTH_TOKEN=s3cr3t-value\n")
	f.setFile(npmrcWithToken)
	f.setFile(rigtest.File{Target: "~/.app.json", JSON: map[string]any{"color": "always", "token": rigtest.Env("NPM_AUTH_TOKEN")}})
	f.write(f.home, ".npmrc", "token=an-old-value\n")
	f.write(f.home, ".app.json", `{"color": "never", "token": "an-old-value"}`+"\n")
	f.write(f.home, ".gitconfig", "[http]\n  extraHeader = local-only\n")
	out := f.expect(3, "--repo", f.repo, "diff", "--exit-code", "--json")
	if strings.Contains(out, "s3cr3t-value") || strings.Contains(out, "an-old-value") || strings.Contains(out, "local-only") {
		t.Errorf("diff --json showed a sensitive value:\n%s", out)
	}
	var diff struct {
		Result struct {
			Files []struct {
				Target, Difference, Diff string
				Hidden                   bool
				Leaves                   []struct {
					Path        string
					Want, Holds any
					Hidden      bool
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &diff); err != nil {
		t.Fatal(err)
	}
	for _, file := range diff.Result.Files {
		switch file.Target {
		case "~/.npmrc", "~/.gitconfig":
			if file.Difference != "differs" || !file.Hidden || file.Diff != "" {
				t.Errorf("%s: %+v", file.Target, file)
			}
		case "~/.app.json":
			want := []any{"color", "always", "never", false, "token", nil, nil, true}
			var got []any
			for _, leaf := range file.Leaves {
				got = append(got, leaf.Path, leaf.Want, leaf.Holds, leaf.Hidden)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("~/.app.json's leaves: %v, want %v", got, want)
			}
		}
	}
	if len(diff.Result.Files) != 3 {
		t.Errorf("diff --json: %+v", diff.Result.Files)
	}
}

func TestNewInitAndTimerSayTheirResult(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	result := func(args ...string) map[string]any {
		t.Helper()
		result, _ := document(t, f.expect(0, append(args, "--json")...))["result"].(map[string]any)
		return result
	}
	dir := filepath.Join(f.home, "config")
	if made := result("new", dir); made["repo"] != dir || made["branch"] == "" {
		t.Errorf("new --json: %v", made)
	}
	set := result("--repo", f.repo, "init", "--profile", "main", "--id", "pc-1")
	applied, _ := set["apply"].(map[string]any)
	if items, _ := applied["items"].([]any); len(items) == 0 || applied["profile"] != "main" || set["repo"] != f.repo || set["profile"] != "main" || set["id"] != "pc-1" {
		t.Errorf("init --json: %v", set)
	}
	if timer := result("--repo", f.repo, "timer", "off"); timer["state"] != "off" {
		t.Errorf("timer off --json: %v", timer)
	}
}

func TestProfilesListsTheProfilesAndTheDefaults(t *testing.T) {
	t.Parallel()
	f := setup(t)
	system := string(f.config.Profiles["main"].OS)
	if out := f.expect(0, "--repo", f.repo, "profiles"); out != "profile  main, for "+system+"\nprofile  work, for "+system+"\ndefault  main for "+system+"\n" {
		t.Errorf("profiles printed:\n%s", out)
	}
	listed := document(t, f.expect(0, "--repo", f.repo, "profiles", "--json"))["result"]
	want := map[string]any{
		"profiles": []any{map[string]any{"name": "main", "os": system}, map[string]any{"name": "work", "os": system}},
		"default":  map[string]any{system: "main"},
	}
	if !reflect.DeepEqual(listed, want) {
		t.Errorf("profiles --json: %v, want %v", listed, want)
	}
	f.write(f.repo, "rig.ts", "export default {\n")
	problems, _ := document(t, f.expect(1, "--repo", f.repo, "profiles", "--json"))["result"].(map[string]any)
	if list, _ := problems["problems"].([]any); len(list) == 0 {
		t.Errorf("profiles --json of a rig.ts that does not build: %v", problems)
	}
}

func TestPlanDistinguishesALinkSourceFromItsSyncOption(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "rig.ts", `import { profile, rig } from "aqt-rig";
export default rig({ profiles: {
  plain: profile("linux", (m) => m.link("~/.rules", "rules, sync: true")),
  synced: profile("linux", (m) => m.link("~/.rules", "rules", { sync: true })),
} });
`)
	var out struct{ Result config.PlanComparison }
	if err := json.Unmarshal([]byte(f.expect(3, "--repo", f.repo, "plan", "synced", "--from", "plain", "--exit-code", "--json")), &out); err != nil {
		t.Fatal(err)
	}
	changes := out.Result.Changes
	want := config.CallChange{Change: config.CallChanged, Was: `link ~/.rules to "rules, sync: true"`, Call: "link ~/.rules to rules, sync: true"}
	if len(changes) != 1 || changes[0] != want {
		t.Errorf("plan --from changes: %+v", changes)
	}
}

func TestPlanComparesTheTextAndReferencesOfATemplate(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "rig.ts", "import { fmt, profile, rig } from 'aqt-rig';\n"+
		"export default rig({ profiles: {\n"+
		"  normal: profile('linux', (m) => m.text('~/.greeting', `hi ${m.user}`)),\n"+
		"  formatted: profile('linux', (m) => m.text('~/.greeting', fmt`hi ${m.user}`)),\n"+
		"  literal: profile('linux', (m) => m.text('~/.greeting', fmt`hi \\${m.user}`)),\n"+
		"} });\n")
	f.expect(0, "--repo", f.repo, "plan", "formatted", "--from", "normal", "--exit-code")
	out := f.expect(3, "--repo", f.repo, "plan", "literal", "--from", "formatted", "--exit-code")
	if !strings.Contains(out, "fmt`hi \\${m.user}`") || !strings.Contains(out, "fmt`hi ${m.user}`") {
		t.Errorf("plan did not distinguish a literal from a reference:\n%s", out)
	}
}

func TestPlanShowsAndComparesProfilesWithoutApplyingEither(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "rig.ts", `import { env, profile, rig, shell, type Module } from "aqt-rig";
const base: Module = (m) => {
  m.text("~/.token", env.TOKEN);
  m.link("~/.editorconfig", "editorconfig", { sync: true });
  m.skills("~/.agents/skills", "common/agents/skills");
  m.clean("~/.config", "~/bin");
};
export default rig({ profiles: {
  lin: profile("linux", base),
  win: profile("windows", base, (m) => {
    m.when(m.user.is("dev"), () => m.text("~/.editor", "vim"));
    m.step("extra", { check: shell`+"`false`"+`, run: shell`+"`exit 1`"+` });
  }),
} });
`)
	f.write(f.repo, ".env.local", "TOKEN=private-value\n")
	f.write(f.repo, "editorconfig", "root = true\n")
	out := f.expect(0, "--repo", f.repo, "plan", "win")
	for _, want := range []string{"win, for windows", "rig.ts:3:", "env.TOKEN", "when ", "step extra", "skills ~/.agents/skills from common/agents/skills"} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "private-value") {
		t.Errorf("plan printed a value of the machine:\n%s", out)
	}
	var plan struct{ Result config.ProfilePlan }
	if err := json.Unmarshal([]byte(f.expect(0, "--repo", f.repo, "plan", "win", "--json")), &plan); err != nil {
		t.Fatal(err)
	}
	calls := plan.Result.Calls
	if len(calls) != 6 || calls[0].Kind != "file" || !slices.Equal(calls[0].Env, []string{"TOKEN"}) ||
		calls[1].Kind != "link" || calls[1].Source != "editorconfig" || !calls[1].Sync ||
		calls[2].Kind != "clean" || !slices.Equal(calls[2].Folders, []string{"~/.config", "~/bin"}) ||
		len(calls[3].When) != 1 || calls[4].Kind != "step" || calls[4].Name != "extra" ||
		calls[5].Kind != "skills" || calls[5].Target != "~/.agents/skills" {
		t.Errorf("plan --json calls = %+v", calls)
	}
	result, _ := document(t, f.expect(3, "--repo", f.repo, "plan", "win", "--from", "lin", "--exit-code", "--json"))["result"].(map[string]any)
	changes, _ := result["changes"].([]any)
	if len(changes) != 2 || result["from_os"] != "linux" || result["os"] != "windows" {
		t.Errorf("plan --from printed %v", result)
	}
	f.expect(0, "--repo", f.repo, "plan", "lin", "--from", "lin", "--exit-code")
	for _, path := range []string{filepath.Join(f.repo, ".rig"), filepath.Join(f.home, ".token")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("plan wrote %s: %v", path, err)
		}
	}
}

// A value JSON cannot hold, such as a TOML inf, is null in diff --json: the command still prints
// its document and keeps its exit code.
func TestDiffJSONGivesNullForAValueJSONCannotHold(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.setFile(rigtest.File{Target: "~/.app.toml", Format: "toml", JSON: map[string]any{"limit": 1}})
	f.write(f.home, ".app.toml", "limit = inf\n")
	var diff struct {
		Result struct {
			Files []struct {
				Target string
				Leaves []struct {
					Path        string
					Want, Holds any
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(f.expect(0, "--repo", f.repo, "diff", "--json")), &diff); err != nil {
		t.Fatal(err)
	}
	for _, file := range diff.Result.Files {
		if file.Target == "~/.app.toml" && len(file.Leaves) == 1 && file.Leaves[0].Want == float64(1) && file.Leaves[0].Holds == nil {
			return
		}
	}
	t.Errorf("diff --json: %+v", diff.Result.Files)
}

// An apply that stops because rig.ts does not build saved a result, and --json gives it.
func TestApplyJSONGivesTheResultOfARunThatCouldNotBuild(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "rig.ts", "throw new Error(\"broken\");\n")
	result, _ := document(t, f.expect(1, "--repo", f.repo, "apply", "--json"))["result"].(map[string]any)
	if result["state"] != "error" {
		t.Errorf("apply --json's result: %v", result)
	}
}

// status --json gives aqt-rig's own verdict, worst first, so a hub need not derive it.
func TestStatusJSONSaysAFailedApplyIsFailing(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: work\n")
	f.expect(1, "--repo", f.repo, "apply")
	if h := f.status("--repo", f.repo).Health; h.Verdict != status.VerdictFailing || len(h.Findings) == 0 || h.Findings[0].Code != status.ApplyFailing {
		t.Errorf("status --json after a failed apply: %+v", h)
	}
}

// applyDecisions is apply --json's document as a script reads it, by codes and never by text.
type applyDecisions struct {
	ErrorCode string `json:"error_code"`
	Result    struct {
		DryRun     bool `json:"dry_run"`
		Profile    string
		Complete   bool
		Incomplete []string
		Items      []decidedItem
	}
}

type decidedItem struct {
	Kind, Target, Path, Action, Reason string
	Missing                            []string
	Keys                               []struct{ Path, Outcome, Reason string }
}

func (f *fixture) decisions(code int, args ...string) (applyDecisions, string) {
	f.t.Helper()
	out := f.expect(code, append(args, "--json")...)
	var decided applyDecisions
	if err := json.Unmarshal([]byte(out), &decided); err != nil {
		f.t.Fatalf("no JSON document: %v\n%s", err, out)
	}
	return decided, out
}

func (d applyDecisions) file(t *testing.T, target string) decidedItem {
	t.Helper()
	at := slices.IndexFunc(d.Result.Items, func(item decidedItem) bool { return item.Kind == "file" && item.Target == target })
	if at < 0 {
		t.Fatalf("no item for the file %s in %+v", target, d.Result.Items)
	}
	return d.Result.Items[at]
}

// A dry run says what it would write, and on a machine that matches, that it would change nothing.
func TestApplyDryRunJSONTellsAPlannedWriteFromACleanRun(t *testing.T) {
	t.Parallel()
	f := setup(t)
	planned, _ := f.decisions(0, "--repo", f.repo, "apply", "--dry-run")
	npmrc := planned.file(t, "~/.npmrc")
	if !planned.Result.DryRun || planned.Result.Profile != "main" || !planned.Result.Complete || len(planned.Result.Incomplete) != 0 ||
		npmrc.Action != "create" || npmrc.Path != filepath.Join(f.home, ".npmrc") || planned.file(t, "~/.gitconfig").Action != "create" {
		t.Errorf("apply --dry-run --json on a new machine: %+v", planned.Result)
	}
	if _, err := os.Stat(filepath.Join(f.home, ".npmrc")); !os.IsNotExist(err) {
		t.Errorf("the dry run wrote ~/.npmrc: %v", err)
	}
	f.expect(0, "--repo", f.repo, "apply")
	clean, _ := f.decisions(0, "--repo", f.repo, "apply", "--dry-run")
	if !clean.Result.Complete || len(clean.Result.Items) == 0 || slices.ContainsFunc(clean.Result.Items, func(item decidedItem) bool { return item.Action != "none" }) {
		t.Errorf("apply --dry-run --json on a machine that matches: %+v", clean.Result)
	}
	f.write(f.home, ".npmrc", "edited-by-hand\n")
	edited, out := f.decisions(0, "--repo", f.repo, "apply", "--dry-run")
	if npmrc := edited.file(t, "~/.npmrc"); npmrc.Action != "keep" || npmrc.Reason != "changed-outside" || strings.Contains(out, "edited-by-hand") {
		t.Errorf("apply --dry-run --json after an edit by hand: %+v\n%s", npmrc, out)
	}
}

// A key the file already held with another value is kept, by its path and never its value, and
// diff --json names the same outcome.
func TestApplyDryRunJSONNamesAKeptLocalKey(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.setFile(rigtest.File{Target: "~/.app.json", JSON: map[string]any{"color": "always", "size": 2}})
	f.write(f.home, ".app.json", `{"color": "local-only-value"}`+"\n")
	decided, out := f.decisions(0, "--repo", f.repo, "apply", "--dry-run")
	app := decided.file(t, "~/.app.json")
	keys := map[string]string{}
	for _, key := range app.Keys {
		keys[key.Path] = key.Outcome
	}
	if app.Action != "update" || app.Reason != "own-value" || keys["color"] != "own-value" || keys["size"] != "wrote" {
		t.Errorf("the item of ~/.app.json: %+v", app)
	}
	if strings.Contains(out, "local-only-value") {
		t.Errorf("apply --dry-run --json showed the file's own value:\n%s", out)
	}
	local, _ := f.decisions(0, "--repo", f.repo, "apply")
	if actual := local.file(t, "~/.app.json"); actual.Action != app.Action || actual.Reason != app.Reason {
		t.Errorf("apply disagrees with its preview: %+v and %+v", actual, app)
	}
	kept, _ := f.decisions(0, "--repo", f.repo, "apply", "--dry-run")
	if next := kept.file(t, "~/.app.json"); next.Action != "keep" || next.Reason != "own-value" {
		t.Errorf("expected only the local key on the next run: %+v", next)
	}
	type leaf struct {
		Path     string
		ThenCode string `json:"then_code"`
	}
	var diff struct {
		Result struct{ Files []struct{ Leaves []leaf } }
	}
	if err := json.Unmarshal([]byte(f.expect(0, "--repo", f.repo, "diff", "~/.app.json", "--json")), &diff); err != nil {
		t.Fatal(err)
	}
	if files := diff.Result.Files; len(files) != 1 || !slices.ContainsFunc(files[0].Leaves, func(l leaf) bool { return l.Path == "color" && l.ThenCode == "own-value" }) {
		t.Errorf("diff --json: %+v", diff.Result.Files)
	}
}

// An enforced key an app changed is a write with the reason reset, in apply and in diff alike.
func TestApplyAndDiffJSONNameAReset(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.setFile(rigtest.File{Target: "~/.app.json", JSON: map[string]any{"color": "always", "size": 2}})
	f.expect(0, "--repo", f.repo, "apply")
	f.write(f.home, ".app.json", `{"color": "never", "size": 2}`+"\n")
	decided, out := f.decisions(0, "--repo", f.repo, "apply", "--dry-run")
	app := decided.file(t, "~/.app.json")
	if app.Action != "update" || len(app.Keys) != 1 || app.Keys[0].Path != "color" || app.Keys[0].Outcome != "wrote" || app.Keys[0].Reason != "reset" {
		t.Errorf("the item of ~/.app.json: %+v", app)
	}
	if !strings.Contains(out, "~/.app.json: would put back color, which changed outside aqt-rig") {
		t.Errorf("the line does not name the key:\n%s", out)
	}
	var diff struct {
		Result struct {
			Files []struct {
				Leaves []struct {
					Path     string
					ThenCode string `json:"then_code"`
					Reason   string
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(f.expect(0, "--repo", f.repo, "diff", "~/.app.json", "--json")), &diff); err != nil {
		t.Fatal(err)
	}
	if files := diff.Result.Files; len(files) != 1 || len(files[0].Leaves) != 1 || files[0].Leaves[0].ThenCode != "wrote" || files[0].Leaves[0].Reason != "reset" {
		t.Errorf("diff --json: %+v", diff.Result.Files)
	}
	if text := f.expect(0, "--repo", f.repo, "diff", "~/.app.json"); !strings.Contains(text, "color: the profile wants \"always\", the file holds \"never\"; apply puts back the declared value") {
		t.Errorf("diff:\n%s", text)
	}
}

// A file that waits for a value names the value. When Varlock ran, the dry run is complete, and no
// value it read is in the document.
func TestApplyDryRunJSONNamesWhatAFileWaitsFor(t *testing.T) {
	t.Parallel()
	f := setup(t)
	needVarlock(t)
	f.write(f.repo, ".env.schema", "NPM_AUTH_TOKEN=\nAPP_TOKEN=\n")
	f.write(f.repo, ".env.local", "APP_TOKEN=s3cr3t-value\n")
	f.setFile(npmrcWithToken)
	f.setFile(rigtest.File{Target: "~/.app.json", JSON: map[string]any{"token": rigtest.Env("APP_TOKEN")}})
	decided, out := f.decisions(0, "--repo", f.repo, "apply", "--dry-run")
	npmrc := decided.file(t, "~/.npmrc")
	if npmrc.Action != "wait" || npmrc.Reason != "waits-for-values" || !slices.Equal(npmrc.Missing, []string{"NPM_AUTH_TOKEN"}) ||
		decided.file(t, "~/.app.json").Action != "create" || !decided.Result.Complete {
		t.Errorf("apply --dry-run --json: %+v", decided.Result)
	}
	if strings.Contains(out, "s3cr3t-value") {
		t.Errorf("apply --dry-run --json showed a value:\n%s", out)
	}
}

// In a repo the user did not choose, Varlock does not run, so a file that reads a value waits and
// the dry run says it is not complete.
func TestApplyDryRunJSONIsIncompleteWithoutVarlock(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, ".env.schema", "NPM_AUTH_TOKEN=\n")
	f.setFile(npmrcWithToken)
	f.dir = f.repo
	decided, _ := f.decisions(0, "apply", "--dry-run")
	if npmrc := decided.file(t, "~/.npmrc"); npmrc.Action != "wait" || decided.Result.Complete || !slices.Contains(decided.Result.Incomplete, "values-unread") {
		t.Errorf("apply --dry-run --json in a repo that was not chosen: %+v", decided.Result)
	}
	if refused, _ := f.decisions(3, "apply"); refused.ErrorCode != "repo-not-chosen" || refused.Result.DryRun || !slices.Equal(refused.Result.Incomplete, []string{"stopped"}) {
		t.Errorf("apply --json in a repo that was not chosen: %+v", refused)
	}
}

// A dry run that stops still gives its result, marked as not complete, and the envelope names the
// error by its code.
func TestApplyDryRunJSONThatStopsSaysWhy(t *testing.T) {
	t.Parallel()
	f := setup(t)
	if stopped, _ := f.decisions(2, "--repo", f.repo, "apply", "--overwrite", "~/.nope"); stopped.ErrorCode != "unknown-file" || stopped.Result.DryRun || !slices.Equal(stopped.Result.Incomplete, []string{"stopped"}) {
		t.Errorf("apply --overwrite of no file: %+v", stopped)
	}
	if missing, _ := f.decisions(1, "--repo", f.home, "apply", "--dry-run"); missing.ErrorCode != "no-repo" || missing.Result.Complete {
		t.Errorf("apply --dry-run outside a checkout: %+v", missing)
	}
	decided, _ := f.decisions(2, "--repo", f.repo, "apply", "--dry-run", "--overwrite", "~/.nope")
	if decided.ErrorCode != "unknown-file" || decided.Result.Complete || !slices.Equal(decided.Result.Incomplete, []string{"stopped"}) {
		t.Errorf("apply --dry-run --overwrite of no file: %+v", decided)
	}
	f.write(f.repo, "rig.yaml", "rig: \"0.7.0\"\n")
	if pinned, _ := f.decisions(3, "--repo", f.repo, "apply", "--dry-run"); pinned.ErrorCode != "rig-version" || pinned.Result.Complete {
		t.Errorf("apply --dry-run on a pinned checkout: %+v", pinned)
	}
	f.write(f.repo, "rig.yaml", "")
	f.write(f.repo, "rig.ts", "throw new Error(\"broken\");\n")
	if broken, _ := f.decisions(1, "--repo", f.repo, "apply", "--dry-run"); broken.ErrorCode != "config-invalid" || !broken.Result.DryRun || broken.Result.Complete || !slices.Equal(broken.Result.Incomplete, []string{"stopped"}) {
		t.Errorf("apply --dry-run of a rig.ts that does not build: %+v", broken)
	}
}
