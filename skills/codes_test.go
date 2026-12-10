package skills_test

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
)

var update = flag.Bool("update", false, "write skills/aqt-rig/codes.md from the closed sets in the Go code")

const module = "github.com/Aquitano/aqt-rig/"

// row is what one value of a closed set means and what an agent does about it.
type row struct{ means, do string }

// The tables of codes.md list every value of a closed set the Go code declares, in the order it
// declares them, so a value added in Go fails this test until it has a row.
func TestTheCodesFileMatchesTheGoCode(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString(`<!-- Generated from the Go code by skills/codes_test.go. Edit the rows there, then run: mise exec -- go test ./skills -run TestTheCodesFileMatchesTheGoCode -update -->

# Codes and states

Every value below is stable and closed: act on it. A ` + "`message`" + `, ` + "`hint`" + ` or line ` + "`text`" + ` beside it is for people and may change between releases.

## Exit codes

| Code | Means | What you do |
|---|---|---|
`)
	for _, code := range exitCodes(t) {
		r := exitRows[code]
		fmt.Fprintf(&b, "| %d | %s | %s |\n", code, r.means, r.do)
	}

	b.WriteString("\n## `health.verdict`\n\n| Verdict | Means |\n|---|---|\n")
	for _, v := range values(t, verdictRows) {
		fmt.Fprintf(&b, "| `%s` | %s |\n", v, verdictRows[v])
	}

	b.WriteString("\n## `health.findings[].code`\n\nFindings come worst first. Start with the first one.\n\n| Code | Severity | Means | What you do |\n|---|---|---|---|\n")
	for _, c := range values(t, findingRows) {
		r := findingRows[c]
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", c, c.Severity(), r.means, r.do)
	}

	section(t, &b, "`sync.state`", "State", syncRows)
	section(t, &b, "`sync.reason.code`", "Code", reasonRows)
	section(t, &b, "`waiting.files[].why`", "Why", waitRows)
	section(t, &b, "`apply.state`", "State", applyRows)
	section(t, &b, "`files.differ[].difference`", "Difference", differenceRows)
	section(t, &b, "`skills.agents[].not_linked[].why`", "Why", notLinkedRows)
	section(t, &b, "`timer.state`", "State", timerRows)
	section(t, &b, "`upgrade.state`", "State", upgradeRows)
	section(t, &b, "`machine.aqt_rig_pin_verdict`", "Verdict", pinRows)
	section(t, &b, "`aqt-rig module outdated` state", "State", moduleRows)

	want := []byte(b.String())
	file := filepath.Join("aqt-rig", "codes.md")
	if *update {
		if err := os.WriteFile(file, want, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got, err := os.ReadFile(file); err != nil || !bytes.Equal(bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n")), want) {
		t.Errorf("skills/aqt-rig/codes.md is not what the Go code gives; run mise exec -- go test ./skills -run %s -update", t.Name())
	}
}

func section[T ~string](t *testing.T, b *strings.Builder, title, column string, rows map[T]row) {
	t.Helper()
	fmt.Fprintf(b, "\n## %s\n\n| %s | Means | What you do |\n|---|---|---|\n", title, column)
	for _, v := range values(t, rows) {
		fmt.Fprintf(b, "| `%s` | %s | %s |\n", v, rows[v].means, rows[v].do)
	}
}

// values are the string constants of type T in the order its package declares them, and fails
// unless rows has one row for each and no other.
func values[T ~string, R any](t *testing.T, rows map[T]R) []T {
	t.Helper()
	typ := reflect.TypeFor[T]()
	var declared []T
	for _, lit := range constants(t, typ.PkgPath(), func(spec *ast.ValueSpec) bool {
		ident, ok := spec.Type.(*ast.Ident)
		return ok && ident.Name == typ.Name()
	}) {
		text, err := strconv.Unquote(lit.Value)
		if lit.Kind != token.STRING || err != nil {
			t.Fatalf("a constant of %s is not a string literal", typ)
		}
		declared = append(declared, T(text))
	}
	complete(t, typ.String(), declared, rows)
	return declared
}

// exitCodes are the values of the Exit constants of internal/cli, in the order it declares them.
func exitCodes(t *testing.T) []int {
	t.Helper()
	var codes []int
	for _, lit := range constants(t, module+"internal/cli", func(spec *ast.ValueSpec) bool {
		return spec.Type == nil && strings.HasPrefix(spec.Names[0].Name, "Exit")
	}) {
		code, err := strconv.Atoi(lit.Value)
		if lit.Kind != token.INT || err != nil {
			t.Fatalf("an exit code of internal/cli is not an integer literal: %s", lit.Value)
		}
		codes = append(codes, code)
	}
	complete(t, "exit code", codes, exitRows)
	return codes
}

func complete[T comparable, R any](t *testing.T, set string, declared []T, rows map[T]R) {
	t.Helper()
	if len(declared) == 0 {
		t.Fatalf("found no %s", set)
	}
	for _, v := range declared {
		if _, ok := rows[v]; !ok {
			t.Errorf("%s %v has no row in skills/codes_test.go", set, v)
		}
	}
	for v := range rows {
		if !slices.Contains(declared, v) {
			t.Errorf("skills/codes_test.go has a row for %s %v, which the Go code does not declare", set, v)
		}
	}
}

// constants are the literal values of the constants the package at pkgPath declares that match,
// in the order of its files and declarations.
func constants(t *testing.T, pkgPath string, match func(*ast.ValueSpec) bool) []*ast.BasicLit {
	t.Helper()
	dir := filepath.Join("..", filepath.FromSlash(strings.TrimPrefix(pkgPath, module)))
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var lits []*ast.BasicLit
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, entry.Name()), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				value := spec.(*ast.ValueSpec)
				if !match(value) {
					continue
				}
				for _, v := range value.Values {
					lit, ok := v.(*ast.BasicLit)
					if !ok {
						t.Fatalf("a constant in %s is not a literal", pkgPath)
					}
					lits = append(lits, lit)
				}
			}
		}
	}
	return lits
}

var exitRows = map[int]row{
	cli.ExitOK:        {"Done. Also a sync that ended `offline`, and `status` whenever it can read the state.", "Nothing."},
	cli.ExitFailed:    {"A step or the command failed.", "Read the `fail` lines and `error`, fix what they name, and run the command again."},
	cli.ExitUsage:     {"Wrong usage, such as a missing flag, or a command that would ask a question without a terminal.", "Read `aqt-rig <command> --help` and pass the flags it needs."},
	cli.ExitAttention: {"Stopped safely and needs a person: `sync` on `conflict` or `blocked`; `init`, `apply` or `diff` on a checkout whose pin this release does not meet; `diff --exit-code` with differences; `module add` or `module update` with something only a person can merge.", "For sync, act on `sync.reason.code`. For a pin, follow the pinned release in `sync.md`. Otherwise read the command's lines."},
}

var verdictRows = map[status.Verdict]string{
	status.VerdictOK:        "No findings.",
	status.VerdictAttention: "The machine follows its config, but something needs a person.",
	status.VerdictFailing:   "The machine does not follow its config.",
}

var findingRows = map[status.FindingCode]row{
	status.SyncStopped:      {"`sync.state` is `conflict`, `blocked` or `error`, so this machine takes in nothing new.", "Act on `sync.reason.code` below."},
	status.RigVersionHeld:   {"This aqt-rig does not meet the release `rig:` in `rig.yaml` pins, so sync and apply hold back.", "Follow the pinned release in `sync.md`."},
	status.ApplyFailing:     {"The last apply failed or stopped. `apply.failed` lists what failed.", "Run `aqt-rig apply --dry-run`, fix what its `fail` lines name, then run `aqt-rig apply`."},
	status.RepoUnreadable:   {"`repo.error` or `waiting.error` is set: git could not read the checkout, or `rig.yaml` does not load.", "Read the error. Run `aqt-rig validate` for a `rig.yaml` problem."},
	status.SkillsUnreadable: {"`skills.error` is set.", "Read `skills.error`, and fix or report the folder it names."},
	status.FileFailing:      {"A generated file is `unreadable` or `cannot-render` in `files.differ`, so the next apply fails on it.", "Act on its `difference` below."},
	status.PushFailing:      {"Pushing own skills has failed for three sync intervals.", "Read `sync.reason.message`. A rejected credential is for the owner."},
	status.PushHeld:         {"Sync has held unpushed commits for three sync intervals, because they change files other than own skills.", "Tell the owner that those commits wait for their own `git push`."},
	status.ApplyHeld:        {"Unattended applies have held back for three sync intervals, because an input such as `rig.ts` differs from HEAD.", "Tell the owner which files `aqt-rig apply --dry-run` names. Sync applies again once each is committed or restored."},
	status.SyncOverdue:      {"No sync has succeeded for three sync intervals.", "Read `timer.state` and `sync.state`, then run `aqt-rig sync`."},
	status.PathsInTheWay:    {"A link, a generated file or a skill link is in the way, or an agent's skills folder links somewhere else.", "Leave it, and tell the owner. Only a person at a terminal replaces it (see `files.md`)."},
	status.UndoWaiting:      {"An unattended apply left the undo of a step, listed in `apply.undo_waiting`.", "Show the owner the list. `aqt-rig apply` run by hand runs the undos."},
	status.ValuesMissing:    {"A generated file waits for values.", "Follow `values.md`."},
	status.FilesUnchecked:   {"`files.error` is set: status could not compare the files with the config, such as for an unknown profile or values that do not load.", "Read `files.error`, then run `aqt-rig validate`."},
	status.TimerIsOff:       {"Nothing syncs this machine on a schedule.", "Tell the owner that `aqt-rig timer on` schedules it."},
	status.TimerIsOutdated:  {"The scheduled job differs from the one `aqt-rig timer on` would schedule now, such as after an upgrade moved the binary.", "Tell the owner that `aqt-rig timer on` schedules it again."},
	status.TimerIsUnknown:   {"The scheduler could not say whether the timer is on.", "Report `timer.error` to the owner."},
	status.LingerOff:        {"On Linux, the job runs only while the owner is logged in.", "Tell the owner that `sudo loginctl enable-linger <user>` runs it at boot. It needs root, so leave it to them."},
	status.ExtensionFailed:  {"An extension failed in its last run, as `extensions.failed` lists.", "Report its name and error to the owner."},
	status.UpgradeFailing:   {"The last upgrade failed. `upgrade.failed` names the package managers.", "Run `aqt-rig upgrade --dry-run` to see why. Run `aqt-rig upgrade` only when the owner asks."},
	status.ReportFailed:     {"The last report to the URL `machine.yaml` names did not arrive.", "Report `report.error` to the owner."},
}

var syncRows = map[state.SyncState]row{
	state.SyncOK:         {"The last run finished.", "Nothing."},
	state.SyncOffline:    {"The remote could not be reached.", "Nothing. The next run tries again."},
	state.SyncConflict:   {"This machine and the remote changed the same files, which `sync.reason.files` lists.", "Resolve the conflict as `sync.md` says."},
	state.SyncBlocked:    {"Sync stopped before it took anything in. Commits it already made of own skills or marked files stay local and unpushed.", "Act on `sync.reason.code` below."},
	state.SyncPushFailed: {"The commits stay local.", "Nothing, unless `sync.reason.message` names a rejected credential. Then tell the owner."},
	state.SyncError:      {"Sync stopped on something it did not expect, or did not finish.", "Act on `sync.reason.code` below."},
	state.SyncNever:      {"Sync has not run on this machine.", "Run `aqt-rig sync`. When `timer.state` is `off`, tell the owner that `aqt-rig timer on` schedules it."},
}

var reasonRows = map[state.ReasonCode]row{
	state.ReasonNotOnBranch:    {"The checkout is not on `sync.branch`.", "Switch back with `git switch <branch>`, then run `aqt-rig sync`. Ask the owner before you discard any of their work."},
	state.ReasonDetached:       {"HEAD is detached.", "Switch to `sync.branch` with `git switch <branch>`, then run `aqt-rig sync`."},
	state.ReasonNoUpstream:     {"A remote exists, but the branch does not track it.", "Ask the owner before you run `git push -u origin <branch>`."},
	state.ReasonInProgress:     {"A merge, rebase, cherry-pick or revert is open in the checkout.", "Finish it, or ask the owner before you abort it. Then run `aqt-rig sync`."},
	state.ReasonFetchFailed:    {"The fetch failed, so the state is `offline`.", "Nothing. The next run tries again."},
	state.ReasonConflict:       {"The tested merge conflicts on `sync.reason.files`.", "Resolve the conflict as `sync.md` says."},
	state.ReasonRefused:        {"Git refused to update the checkout, such as for a local file in the way of an incoming one. `sync.reason.message` holds git's text.", "Fix what git names. Ask the owner before you move or delete their file."},
	state.ReasonRigVersion:     {"The incoming `rig.yaml` pins a release this aqt-rig does not meet.", "Follow the pinned release in `sync.md`."},
	state.ReasonPushFailed:     {"The push failed.", "Nothing, unless `sync.reason.message` names a rejected credential. Then tell the owner."},
	state.ReasonUnfinished:     {"The run was interrupted or cut off.", "Run `aqt-rig sync` once more. If it stops the same way, report `reason.message` to the owner."},
	state.ReasonConfigInvalid:  {"The config, `machines.yaml` included, does not load, so apply could not run.", "Run `aqt-rig validate` and fix each problem it lists."},
	state.ReasonProfileUnknown: {"The profile this machine should use is not declared in `rig.ts`.", "Run `aqt-rig profiles` and tell the owner which profile is missing."},
	state.ReasonUnexpected:     {"A failure nobody planned for, such as git being busy.", "Run `aqt-rig sync` once more. If it fails the same way, report `sync.reason.message` to the owner."},
}

var waitRows = map[state.WaitReason]row{
	state.WaitCopied:     {"A file of a skill the manifest lists as copied from another repository.", "Leave it for the owner. Change the skill in its source repository (see `sync.md`)."},
	state.WaitQuiet:      {"A file that changed within the quiet period.", "Nothing. Sync commits it once the quiet period has passed."},
	state.WaitStaged:     {"Something of the skill or file is staged.", "Leave it for the owner to commit."},
	state.WaitOutside:    {"A file outside the folders sync commits, or in a folder without `SKILL.md`.", "Leave it for the owner to commit."},
	state.WaitNestedRepo: {"The folder holds a git repository of its own, which sync never commits.", "Tell the owner. It waits until the inner `.git` is removed."},
}

var applyRows = map[status.ApplyState]row{
	status.ApplyOK:       {"The last apply finished.", "Nothing."},
	status.ApplyFailed:   {"The last apply ran, and what `apply.failed` lists failed.", "Run `aqt-rig apply --dry-run`, fix what its `fail` lines name, then run `aqt-rig apply`."},
	status.ApplyHeldBack: {"An unattended apply linked skills only, because an input such as `rig.ts` differs from HEAD.", "Nothing while the owner edits. Sync applies again once each input matches HEAD."},
	status.ApplyError:    {"The last apply stopped before it finished, such as on a config that does not load.", "Run `aqt-rig validate`, then `aqt-rig apply --dry-run`."},
	status.ApplyNever:    {"No apply ran on this machine.", "Run `aqt-rig apply --dry-run`. `aqt-rig init` sets the machine up."},
}

var differenceRows = map[status.Difference]row{
	status.Differs:        {"The file holds something other than what the profile wants.", "Run `aqt-rig diff <file>`. When apply keeps a key or file someone changed, show the owner and leave it."},
	status.NotGenerated:   {"aqt-rig has not written the file yet.", "Run `aqt-rig apply --dry-run`, then `aqt-rig apply`."},
	status.WaitsForValues: {"A value the file needs is missing or invalid.", "Follow `values.md`."},
	status.CannotRender:   {"What the profile wants for the file cannot be written.", "Run `aqt-rig apply --dry-run` for the reason, and fix the call in the TypeScript."},
	status.Unreadable:     {"The file on disk cannot be read, or does not parse.", "Report the file to the owner, or fix its syntax when they ask."},
	status.Obstructed:     {"A link to somewhere else, or a folder, is at the file's path.", "Leave it, and tell the owner (see `files.md`)."},
}

var notLinkedRows = map[status.NotLinkedReason]row{
	status.CommandMissing: {"The skill needs a command, named in `command`, that is not on the tool path.", "Tell the owner which command is missing."},
	status.InTheWay:       {"Something else is at the link's path.", "Leave it, and tell the owner."},
	status.NotYet:         {"The next apply links it.", "Nothing, or run `aqt-rig apply`."},
}

var timerRows = map[status.TimerState]row{
	status.TimerOn:       {"The scheduler runs sync every `sync.every`.", "Nothing."},
	status.TimerOutdated: {"The scheduled job differs from the one `aqt-rig timer on` would schedule now.", "Tell the owner that `aqt-rig timer on` schedules it again."},
	status.TimerOff:      {"Nothing syncs this machine on a schedule.", "Tell the owner that `aqt-rig timer on` schedules it."},
	status.TimerUnknown:  {"The scheduler could not be asked, or this machine has none.", "Report `timer.error`, when it is set, to the owner."},
}

var upgradeRows = map[status.UpgradeState]row{
	status.UpgradeOK:     {"The last upgrade finished.", "Nothing."},
	status.UpgradeFailed: {"A package manager failed in the last upgrade. `upgrade.failed` names it.", "Run `aqt-rig upgrade --dry-run` to see why."},
	status.UpgradeNever:  {"No upgrade ran on this machine.", "Nothing. The timer's sync runs one when it is due."},
}

var pinRows = map[config.PinVerdict]row{
	config.Unpinned:     {"`rig.yaml` pins no release.", "Nothing."},
	config.PinMatches:   {"This aqt-rig is the release `rig.yaml` pins.", "Nothing."},
	config.PinMismatch:  {"This aqt-rig is another release than the one `rig.yaml` pins, so sync and apply hold back.", "Follow the pinned release in `sync.md`."},
	config.PinSatisfied: {"This aqt-rig is at or above the minimum `rig.yaml` pins.", "Nothing."},
	config.PinTooOld:    {"This aqt-rig is below the minimum `rig.yaml` pins, so sync and apply hold back.", "Follow the pinned release in `sync.md`."},
	config.PinDev:       {"This aqt-rig is a build that is no release. It applies with a warning.", "Nothing."},
}

var moduleRows = map[rigts.ModuleState]row{
	rigts.ModuleCurrent:      {"The copy is as it was copied, and this aqt-rig ships the same module.", "Nothing."},
	rigts.ModuleBehind:       {"The copy is as it was copied, and this aqt-rig ships another version of the module.", "With the owner's agreement, run `aqt-rig module update <module>` and show them the plan it prints (see `agents.md`)."},
	rigts.ModuleEdited:       {"The repo changed the copy, and this aqt-rig ships the module it was copied from.", "Nothing. The copy is the repo's own."},
	rigts.ModuleEditedBehind: {"The repo changed the copy, and this aqt-rig ships another version of the module.", "Tell the owner. `aqt-rig module update <module>` prints the diff and exits 3, since only a person can merge the two."},
	rigts.ModuleUnknown:      {"This aqt-rig ships no module of that name.", "Nothing. The copy stays as it is."},
}
