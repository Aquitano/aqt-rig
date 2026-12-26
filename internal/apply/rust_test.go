package apply_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
)

// rustApply names the Rust program that runs each apply of these tests once more, on a copy of the
// home folder and the checkout. cargo test sets it, and a plain go test compares nothing.
var rustApply = os.Getenv("AQT_RIG_RUST_APPLY")

type rustPlan struct {
	Plan  json.RawMessage `json:"plan"`
	Files []string        `json:"files"`
}

type rustRun struct {
	Home              string            `json:"home"`
	Repo              string            `json:"repo"`
	Profile           string            `json:"profile"`
	Env               map[string]string `json:"env"`
	Terminal          bool              `json:"terminal"`
	Unattended        bool              `json:"unattended"`
	DryRun            bool              `json:"dry_run"`
	Settings          bool              `json:"settings"`
	Replace           bool              `json:"replace"`
	Overwrite         []string          `json:"overwrite"`
	Now               string            `json:"now"`
	Built             *rustPlan         `json:"built"`
	NotChosen         bool              `json:"not_chosen"`
	InterruptOnOutput bool              `json:"interrupt_on_output"`
	Cut               int               `json:"cut"`
	CutAt             string            `json:"cut_at"`
}

// line is a line of the report, and interrupted says someone interrupted the run by the time the
// next one was printed.
type line struct {
	Level       apply.Level `json:"level"`
	Label       string      `json:"label"`
	Text        string      `json:"text"`
	interrupted bool
}

type answered struct {
	question string
	answer   *string
}

// told is everything a run said.
type told struct {
	lines    []line
	answers  []answered
	onOutput bool
	// cut is the point where the run was cut off, or empty.
	cut string
	// between says the interrupt came while nothing was printed, so Rust gets it sooner than Go did.
	between bool
}

type rustReport struct {
	Result     map[string]any `json:"result"`
	Saved      bool           `json:"saved"`
	Profile    *string        `json:"profile"`
	Kept       []string       `json:"kept"`
	AppChanged []any          `json:"app_changed"`
	Items      []any          `json:"items"`
	Incomplete []apply.Gap    `json:"incomplete"`
	Stopped    *string        `json:"stopped"`
}

// recorder keeps what a run says to env, and still says it.
type recorder struct {
	told

	ctx    context.Context
	prompt interface {
		ReadLine(ctx context.Context, prompt string) (string, error)
		ReadSecret(ctx context.Context, prompt string) (string, error)
		Confirm(ctx context.Context, question string) (bool, error)
	}
	out         io.Writer
	interrupted bool
}

func (r *recorder) noteInterrupt(isPrinting bool) {
	if n := len(r.lines); n > 0 && r.ctx.Err() != nil && !r.onOutput && !r.interrupted {
		r.interrupted, r.lines[n-1].interrupted, r.between = true, true, !isPrinting
	}
}

func (r *recorder) answer(question, answer string, err error) {
	a := answered{question: question}
	if err == nil {
		a.answer = &answer
	}
	r.answers = append(r.answers, a)
}

func (r *recorder) ReadLine(ctx context.Context, prompt string) (string, error) {
	text, err := r.prompt.ReadLine(ctx, prompt)
	r.answer(prompt, text, err)
	return text, err
}

func (r *recorder) ReadSecret(ctx context.Context, prompt string) (string, error) {
	text, err := r.prompt.ReadSecret(ctx, prompt)
	r.answer(prompt, text, err)
	return text, err
}

func (r *recorder) Confirm(ctx context.Context, question string) (bool, error) {
	yes, err := r.prompt.Confirm(ctx, question)
	r.answer(question, map[bool]string{true: "y", false: "n"}[yes], err)
	return yes, err
}

func (r *recorder) Write(p []byte) (int, error) {
	before := r.ctx.Err()
	n, err := r.out.Write(p)
	r.onOutput = r.onOutput || before == nil && r.ctx.Err() != nil
	return n, err
}

// run applies like apply.Run. When cargo test asks for it, the Rust apply then does the same on what
// the home folder and the checkout held before, and both have to say and leave the same.
func (m *machine) run(ctx context.Context, env apply.Env, opts apply.Options, effects ...apply.Printer) (apply.Report, error) {
	m.t.Helper()
	built := m.built
	if rustApply != "" && built == nil {
		_, files, err := rigtest.Files(m.config)
		if err != nil {
			m.t.Fatal(err)
		}
		built = &files
	}
	return runBoth(ctx, m.t, env, opts, built, effects...)
}

// runBoth is run for a test without a machine. effects are what a test does to the disk when a line
// is printed, which happens in both runs. built is what rig.ts gives, and without it Rust runs
// rig.ts.
func runBoth(ctx context.Context, t *testing.T, env apply.Env, opts apply.Options, built *config.Built, effects ...apply.Printer) (report apply.Report, err error) {
	t.Helper()
	if rustApply == "" {
		return apply.Run(ctx, env, opts)
	}
	// A test that interrupts a run has a step that would take long. In a folder it cannot read, a dry
	// run of Rust says that apply fails, where Go says that it forgets the link there.
	locked := unlock(t, env.Home)
	lock(t, locked)
	if ctx.Done() == nil && len(locked) == 0 {
		compareVariants(t, env, built)
	}
	return compared(ctx, t, env, opts, built, effects)
}

// compareVariants compares the ways to apply that few tests use, from where each run of a test
// starts, and puts back what was there.
func compareVariants(t *testing.T, env apply.Env, built *config.Built) {
	t.Helper()
	env.Print = func(apply.Level, string, string) {}
	env.Prompter = nil
	repo := links.Canonical(env.Repo)
	for _, variant := range []struct {
		opts      apply.Options
		notChosen bool
		commit    bool
		terminal  bool
	}{
		{opts: apply.Options{DryRun: true}},
		{opts: apply.Options{DryRun: true}, notChosen: true},
		{opts: apply.Options{Unattended: true, SettingsOnly: true}, commit: true},
		{opts: apply.Options{Unattended: true, SettingsOnly: true, DryRun: true}, commit: true},
		{opts: apply.Options{Unattended: true}, commit: true},
		{terminal: true},
	} {
		start := t.TempDir()
		kept := map[string]string{env.Home: filepath.Join(start, "home"), repo: filepath.Join(start, "repo")}
		for place, copied := range kept {
			copyTree(t, place, copied)
			swap(t, place, copied)
		}
		if variant.commit {
			commitTo(t, repo)
		}
		env := env
		env.NotChosen = variant.notChosen
		if variant.terminal {
			env.Prompter = refusal{}
		}
		_, _ = compared(context.Background(), t, env, variant.opts, built, nil)
		for place, copied := range kept {
			swap(t, place, copied)
			unlock(t, copied)
		}
	}
}

// refusal is someone at a terminal who says no and gives no value.
type refusal struct{}

func (refusal) ReadLine(context.Context, string) (string, error)   { return "", io.EOF }
func (refusal) ReadSecret(context.Context, string) (string, error) { return "", io.EOF }
func (refusal) Confirm(context.Context, string) (bool, error)      { return false, nil }

// commitTo commits everything in repo, so an unattended run does not hold back.
func commitTo(t *testing.T, repo string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "--allow-empty", "-m", "all"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
}

// compared applies with Go, then with Rust on a copy of what was there, and compares both.
func compared(ctx context.Context, t *testing.T, env apply.Env, opts apply.Options, built *config.Built, effects []apply.Printer) (report apply.Report, err error) {
	t.Helper()
	dir := t.TempDir()
	twin := map[string]string{env.Home: filepath.Join(dir, "home"), links.Canonical(env.Repo): filepath.Join(dir, "repo")}
	for real, copied := range twin {
		copyTree(t, real, copied)
	}
	in := rustInput(env, opts, built)
	r := &recorder{ctx: ctx, prompt: env.Prompter, out: env.Stdout}
	if env.Prompter != nil {
		env.Prompter = r
	}
	env.Stdout = r
	say := env.Print
	env.Print = func(level apply.Level, label, text string) {
		r.noteInterrupt(false)
		say(level, label, text)
		r.lines = append(r.lines, line{Level: level, Label: label, Text: text})
		r.noteInterrupt(true)
	}
	defer func() {
		cut := recover()
		if cut != nil {
			if end, _ := cut.(error); !errors.Is(end, apply.ErrCut) {
				panic(cut)
			}
			in.CutAt = map[engine.Point]string{engine.Claimed: "LinksClaimed", engine.Written: "LinksMade", engine.Based: "Saved"}[apply.CutPoint]
		}
		r.noteInterrupt(false)
		in.InterruptOnOutput = r.onOutput
		compareRust(t, in, twin, r.told, report, err, effects)
		if cut != nil {
			panic(cut)
		}
	}()
	return apply.Run(ctx, env, opts)
}

// linkPrograms puts bash and git into folder, since the Rust apply finds them on the PATH a test
// gives it, where Go looks on the PATH of the process.
func (m *machine) linkPrograms(folder string) {
	m.t.Helper()
	if rustApply == "" {
		return
	}
	if runtime.GOOS == "windows" {
		m.t.Skip("bash finds its own files from where it is, so a link to it does not run there")
	}
	for _, program := range []string{"bash", "git"} {
		path, err := exec.LookPath(program)
		if err != nil {
			m.t.Fatal(err)
		}
		symlink(m.t, path, filepath.Join(folder, program), m.t.Fatal)
	}
}

// rustInput is what the Rust apply needs to do what apply.Run does with env and opts.
func rustInput(env apply.Env, opts apply.Options, built *config.Built) rustRun {
	in := rustRun{
		Home: env.Home, Repo: env.Repo, Profile: env.Profile, Env: map[string]string{}, Terminal: env.Prompter != nil, Unattended: opts.Unattended,
		DryRun: opts.DryRun, Settings: opts.SettingsOnly, Replace: opts.ReplaceInTheWay, Overwrite: append([]string{}, opts.Overwrite...),
		Now: env.Now().Format("2006-01-02T15:04:05.999999999Z07:00"), NotChosen: env.NotChosen,
	}
	for _, entry := range env.Environ {
		if name, value, _ := strings.Cut(entry, "="); os.Getenv(name) != value {
			in.Env[name] = value
		}
	}
	for _, name := range []string{"USER", "PATH", "PATHEXT"} {
		in.Env[name] = env.Getenv(name)
	}
	if built != nil {
		in.Built = &rustPlan{built.Plan, slices.Sorted(maps.Keys(built.Files))}
	}
	return in
}

func compareRust(t *testing.T, in rustRun, twin map[string]string, want told, report apply.Report, err error, effects []apply.Printer) {
	t.Helper()
	left := map[string]map[string]string{}
	for real, copied := range twin {
		left[real] = shot(t, real)
		swap(t, real, copied)
	}
	got, answer := runRust(t, in, want, effects)
	if want.between {
		report.Incomplete = []apply.Gap{apply.GapStopped}
		want.lines = want.lines[:1+slices.IndexFunc(want.lines, func(l line) bool { return l.interrupted })]
	}
	for real, copied := range twin {
		rust := shot(t, real)
		swap(t, real, copied)
		unlock(t, copied)
		if diff := diffMaps(left[real], rust, ""); diff != "" {
			t.Errorf("after Go and then after Rust, %s differs:\n%s\nGo said\n%s\nand Rust\n%s", real, diff, printed(want.lines), printed(got.lines))
		}
	}
	if goes, rust := printed(want.lines), printed(got.lines); goes != rust {
		t.Errorf("Go said\n%s\nand Rust\n%s", goes, rust)
	}
	if goes, rust := questions(want.answers), questions(got.answers); goes != rust {
		t.Errorf("Go asked\n%s\nand Rust\n%s", goes, rust)
	}
	if in.CutAt != "" {
		if got.cut == "" {
			t.Errorf("Go was cut off at %s and Rust was not", in.CutAt)
		}
		return
	}
	if answer == nil {
		t.Fatal("the Rust apply gave no report")
	}
	if goes, rust := goReport(t, report, err), plainReport(t, answer); !reflect.DeepEqual(goes, rust) {
		for name, value := range goes {
			if !reflect.DeepEqual(value, rust[name]) {
				a, _ := json.MarshalIndent(value, "", " ")
				b, _ := json.MarshalIndent(rust[name], "", " ")
				t.Errorf("%s is in Go\n%s\nand in Rust\n%s", name, a, b)
			}
		}
	}
}

// runRust runs the Rust apply, answers it as Go was answered, and interrupts it where Go was.
func runRust(t *testing.T, in rustRun, script told, effects []apply.Printer) (got told, report *rustReport) {
	t.Helper()
	cmd := exec.Command(rustApply)
	cmd.Env = append(os.Environ(), "AQT_RIG_APPLY_ONCE=1")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	say := json.NewEncoder(stdin)
	if err := say.Encode(in); err != nil {
		t.Fatal(err)
	}
	for events := bufio.NewReader(stdout); ; {
		data, err := events.ReadBytes('\n')
		if err != nil {
			break
		}
		var event struct {
			Line *line
			Ask  *string
			Cut  *string
			Done *rustReport
		}
		if err := json.Unmarshal(data, &event); err != nil {
			t.Fatalf("%v: %s", err, data)
		}
		answer := struct {
			Interrupt bool    `json:"interrupt"`
			Text      *string `json:"text"`
		}{}
		switch {
		case event.Line != nil:
			for _, effect := range effects {
				effect(event.Line.Level, event.Line.Label, event.Line.Text)
			}
			at := len(got.lines)
			got.lines = append(got.lines, *event.Line)
			answer.Interrupt = at < len(script.lines) && script.lines[at].interrupted
		case event.Ask != nil:
			if at := len(got.answers); at < len(script.answers) {
				answer.Text = script.answers[at].answer
			}
			got.answers = append(got.answers, answered{question: *event.Ask})
		case event.Cut != nil:
			got.cut = *event.Cut
			continue
		case event.Done != nil:
			report = event.Done
			continue
		}
		if err := say.Encode(answer); err != nil {
			t.Fatal(err)
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("the Rust apply: %v: %s", err, stderr.String())
	}
	return got, report
}

// worded are the texts of errors that each program words by itself, with how the comparison reads
// them.
var worded = []struct {
	from *regexp.Regexp
	to   string
}{
	{regexp.MustCompile(`^interrupted: context canceled$`), "interrupted"},
	{regexp.MustCompile(`: signal: killed$`), ": cancelled"},
	// Windows gives a program that was ended the exit status 1.
	{regexp.MustCompile(`(slow: undo failed, the next run tries again: )exit status 1$`), "${1}cancelled"},
	{regexp.MustCompile(`(cancelled, so nothing was saved: )(?:EOF|unexpected end of file)$`), "$1 EOF"},
	{regexp.MustCompile(`^(?:a JSON or TOML target holds a record of another kind|\S+ is still what an earlier profile made it, .*)$`), "of another kind"},
	{regexp.MustCompile(` on the tool path: executable file not found in (?:\$PATH|%PATH%)`), " on the tool path"},
	{regexp.MustCompile(`(?:open|read|write|lstat|look at|list|remove) (/\S+|\w:\S+): (?:[Pp]ermission denied|[Ii]s a directory|Incorrect function\.|Access is denied\.)(?: \(os error \d+\))?(?: at path "[^"]*")?`), "$1 cannot be used"},
	{regexp.MustCompile(`no longer in the profile, and what is at its path is not the link .* forgets it(; what it replaced stays at \S+: \S+ cannot be used)$`), "cannot be looked at, so nothing there changed$1"},
	{regexp.MustCompile(`(?:open \S+: n|N)o such file or directory(?: \(os error 2\))?$|(?:open \S+: )?The system cannot find the (?:file|path) specified\.(?: \(os error \d\))?$`), "missing"},
	{regexp.MustCompile(`: parse (json|toml): .*`), ": parse $1: why"},
	// The name of a record, or of the file it is written to first.
	{regexp.MustCompile(`/aqt-rig/records/\S+`), "/aqt-rig/records/one"},
}

func plainText(text string) string {
	for _, w := range worded {
		text = w.from.ReplaceAllString(text, w.to)
	}
	return text
}

func printed(lines []line) string {
	var out strings.Builder
	for _, l := range lines {
		fmt.Fprintf(&out, "  %d %s %s\n", l.Level, l.Label, plainText(l.Text))
	}
	return out.String()
}

func questions(asked []answered) string {
	var out strings.Builder
	for _, a := range asked {
		fmt.Fprintf(&out, "  %s\n", a.question)
	}
	return out.String()
}

func goReport(t *testing.T, report apply.Report, err error) map[string]any {
	t.Helper()
	changed := []any{}
	for _, c := range report.AppChanged {
		changed = append(changed, map[string]any{"target": c.Target, "key": c.Path.String(), "value": c.Value, "allowed": c.Allowed, "conflict": c.Conflict})
	}
	result := report.Saved
	if result == nil {
		result = report.Settings
	}
	whole := map[string]any{"result": result, "saved": report.Saved != nil, "kept": report.Kept, "app_changed": changed, "items": report.Items, "incomplete": report.Incomplete}
	if result == nil {
		whole["result"] = map[string]any{"failed": report.Failed, "held_back": report.HeldBack, "waiting": report.Waiting, "in_the_way": report.InTheWay}
	}
	if report.Profile != "" {
		whole["profile"] = report.Profile
	}
	if err != nil {
		whole["stopped"] = err.Error()
	}
	return plainReport(t, whole)
}

// plainReport leaves out what is empty and what differs between two equal runs.
func plainReport(t *testing.T, report any) map[string]any {
	t.Helper()
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var plain map[string]any
	if err := json.Unmarshal(data, &plain); err != nil {
		t.Fatal(err)
	}
	if result, ok := plain["result"].(map[string]any); ok && plain["saved"] == false && result["at"] == nil || plain["saved"] == false {
		// A run that saves nothing gives no more than these.
		kept := map[string]any{}
		for _, name := range []string{"failed", "held_back", "waiting", "in_the_way"} {
			if result, ok := plain["result"].(map[string]any); ok && result[name] != nil {
				kept[name] = result[name]
			}
		}
		plain["result"] = kept
	}
	cleaned, _ := plainValue(plain).(map[string]any)
	return cleaned
}

func plainValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		for name, inner := range value {
			inner = plainValue(inner)
			value[name] = inner
			if list, isList := inner.([]any); name == "duration_ms" || inner == nil || isList && len(list) == 0 {
				delete(value, name)
			}
		}
		return value
	case []any:
		for i := range value {
			value[i] = plainValue(value[i])
		}
		return value
	case string:
		return plainText(value)
	}
	return value
}

// shot is every file, link and folder under root with its mode and content, the state without the
// time each step took. It leaves out git's own files and the lock.
func shot(t *testing.T, root string) map[string]string {
	t.Helper()
	unlocked := unlock(t, root)
	defer lock(t, unlocked)
	found := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return fs.SkipDir
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." || d.Name() == "state.lock" {
			return err
		}
		mode := info.Mode()
		if was, ok := unlocked[path]; ok {
			mode = was
		}
		switch {
		case d.IsDir():
			found[rel] = mode.String()
		case links.IsLink(info):
			target, err := os.Readlink(path)
			found[rel] = "link to " + target
			return err
		default:
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			var state map[string]any
			if d.Name() == "state.json" && json.Unmarshal(data, &state) == nil {
				data, err = json.MarshalIndent(plainValue(state), "", " ")
			}
			found[rel] = mode.String() + " " + string(data)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// unlock makes everything under root readable, and returns the modes of what it changed.
func unlock(t *testing.T, root string) map[string]fs.FileMode {
	t.Helper()
	changed := map[string]fs.FileMode{}
	var visit func(path string)
	visit = func(path string) {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		needs := fs.FileMode(0o600)
		if info.IsDir() {
			needs = 0o700
		} else if !info.Mode().IsRegular() {
			return
		}
		if info.Mode().Perm()&needs != needs {
			changed[path] = info.Mode()
			if err := os.Chmod(path, info.Mode().Perm()|needs); err != nil {
				t.Fatal(err)
			}
		}
		if !info.IsDir() {
			return
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			visit(filepath.Join(path, entry.Name()))
		}
	}
	visit(root)
	return changed
}

func lock(t *testing.T, modes map[string]fs.FileMode) {
	t.Helper()
	for path, mode := range modes {
		if err := os.Chmod(path, mode.Perm()); err != nil {
			t.Fatal(err)
		}
	}
}

// swap exchanges two folders.
func swap(t *testing.T, a, b string) {
	t.Helper()
	aside := b + ".aside"
	for _, move := range [][2]string{{a, aside}, {b, a}, {aside, b}} {
		if err := os.Rename(move[0], move[1]); err != nil {
			t.Fatal(err)
		}
	}
}

// copyTree copies a folder with its links and modes.
func copyTree(t *testing.T, from, to string) {
	t.Helper()
	unlocked := unlock(t, from)
	defer lock(t, unlocked)
	copied := map[string]fs.FileMode{}
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := info.Mode()
		if was, ok := unlocked[path]; ok {
			mode = was
		}
		if links.IsLink(info) {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		if d.IsDir() {
			copied[target] = mode
			return os.MkdirAll(target, 0o700)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o600); err != nil {
			return err
		}
		return os.Chmod(target, mode.Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
	folders := slices.Sorted(func(yield func(string) bool) {
		for path := range copied {
			if !yield(path) {
				return
			}
		}
	})
	for _, path := range slices.Backward(folders) {
		if err := os.Chmod(path, copied[path].Perm()); err != nil {
			t.Fatal(err)
		}
	}
}

// A run of the Rust apply that is cut off at any point where it saved or changed something is
// finished by the next one, whichever program that is, and ends as a run that was not cut off.
func TestARustRunCutOffAnywhereIsFinishedByTheNext(t *testing.T) {
	t.Parallel()
	if rustApply == "" {
		t.Skip("cargo test runs it with the Rust apply")
	}
	m := newMachine(t)
	m.setModule(rigtest.Module{
		Dir:     "common",
		Install: []rigtest.Step{tool, {Name: "old", Check: `test -e "$HOME/old"`, Run: `touch "$HOME/old"`, Undo: `rm "$HOME/old"`}},
		Link:    rigtest.Paths{{"~/.tool.conf", "tool.conf"}, {"~/.gone.conf", "tool.conf"}, {"~/.was-link", "tool.conf"}},
		Files:   []rigtest.File{settingsOf("opus"), {Target: "~/was-file", Text: []any{"text\n"}}, {Target: "~/gone.txt", Text: []any{"text\n"}}},
	})
	m.writeHome("gone.txt", "the owner's\n")
	m.writeHome(".gone.conf", "the owner's\n")
	m.applyAtTerminal("main")
	second := rigtest.Step{Name: "new", Check: `test -e "$HOME/new"`, Run: `touch "$HOME/new"`, Undo: `rm "$HOME/new"`}
	m.write("common/agents/skills/beta/SKILL.md", "# beta\n")
	m.setModule(rigtest.Module{
		Dir:     "common",
		Install: []rigtest.Step{tool, second},
		Link:    rigtest.Paths{{"~/.tool.conf", "tool.conf"}, {"~/was-file", "tool.conf"}, {"~/.new.conf", "tool.conf"}},
		Files: []rigtest.File{
			settingsOf("sonnet"), gitconfigOf("[user]\n  name = ", rigtest.Fact("user"), "\n"),
			{Target: "~/.was-link", Text: []any{"text\n"}},
			{Target: "~/folder.txt", Text: []any{"text\n"}},
		},
	})
	for path, text := range map[string]string{
		".new.conf": "the owner's\n", ".gitconfig": "the owner's\n", "folder.txt/inside": "the owner's\n", ".claude/skills/beta/SKILL.md": "the owner's\n",
	} {
		m.writeHome(path, text)
	}
	start := t.TempDir()
	places := map[string]string{m.home: filepath.Join(start, "home"), m.repo: filepath.Join(start, "repo")}
	for place, kept := range places {
		copyTree(t, place, kept)
	}
	restore := func() {
		for place, kept := range places {
			if err := os.RemoveAll(place); err != nil {
				t.Fatal(err)
			}
			copyTree(t, kept, place)
		}
	}
	finish := func() map[string]string {
		m.applyAtTerminal("main")
		m.apply(apply.Options{})
		left := shot(t, m.home)
		for path, content := range shot(t, m.repo) {
			left["repo/"+path] = content
		}
		return left
	}
	want := finish()
	points := map[string]int{}
	for n := 1; ; n++ {
		restore()
		env := m.env("main")
		env.Prompter = &transcript{}
		in := rustInput(env, apply.Options{}, nil)
		in.Cut = n
		yes := "y"
		got, _ := runRust(t, in, told{answers: []answered{{answer: &yes}}}, nil)
		if got.cut == "" {
			break
		}
		points[got.cut]++
		if diff := diffMaps(want, finish(), ""); diff != "" {
			t.Errorf("cut off at point %d, %s, the next run ends elsewhere:\n%s\n%s", n, got.cut, diff, strings.Join(m.lines, "\n"))
		}
	}
	for _, point := range []string{"File(Claimed)", "File(Written)", "File(Based)", "LinksClaimed", "LinksMade", "StepsSaved", "SkillsSaved", "Saved"} {
		if points[point] == 0 {
			t.Errorf("no run was cut off at %s: %v", point, points)
		}
	}
}
