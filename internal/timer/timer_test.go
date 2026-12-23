package timer_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/status"
	"github.com/Aquitano/aqt-rig/internal/timer"
)

// scheduler stands in for systemctl, launchctl and schtasks: it records each command and
// remembers which jobs are loaded.
type scheduler struct {
	ran    []string
	loaded map[string]bool
	// refuse makes every command that loads a job fail.
	refuse bool
	// command is what systemctl show says the service runs.
	command string
}

var jobName = regexp.MustCompile(`test-rig-sync`)

// missing is the exit code each scheduler gives for a job it does not have.
var missing = map[string]int{"systemctl": 3, "launchctl": 113, "schtasks": 1}

func (s *scheduler) run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	s.ran = append(s.ran, line)
	job := jobName.FindString(line)
	switch {
	case has(args, "show"):
		return []byte(s.command), nil
	case has(args, "is-active", "print", "/Query"):
		if !s.loaded[job] {
			return nil, &command.Error{Name: name, Args: args, Code: missing[name], Err: errors.New("exit status")}
		}
	case has(args, "enable", "bootstrap", "/Create") && s.refuse:
		return nil, &command.Error{Name: name, Args: args, Code: 1, Err: errors.New("exit status 1")}
	case has(args, "enable", "bootstrap", "/Create"):
		s.loaded[job] = true
	case has(args, "disable", "bootout", "/Delete"):
		s.loaded[job] = false
	}
	return nil, nil
}

func has(args []string, words ...string) bool {
	return slices.ContainsFunc(args, func(arg string) bool { return slices.Contains(words, arg) })
}

type world struct {
	home  string
	spec  timer.Spec
	fake  *scheduler
	timer *timer.Scheduler
}

func setup(t *testing.T, system config.OS) *world {
	t.Helper()
	home := t.TempDir()
	w := &world{
		home: home,
		spec: timer.Spec{Binary: "/opt/aqt rig/aqt-rig", Home: "/home/me", Repo: "/home/me/my 100% repo", SyncEvery: 30 * time.Minute},
		fake: &scheduler{loaded: map[string]bool{}},
	}
	host := timer.Host{OS: system, Home: home, UID: 501, SystemRoot: `C:\Windows`, StateDir: filepath.Join(home, "state")}
	var err error
	if w.timer, err = timer.New("test-rig", host, w.fake.run); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *world) path(parts ...string) string {
	return filepath.Join(append([]string{w.home}, parts...)...)
}

// read returns a file's text; a UTF-16 file is decoded and its CRLF line ends become LF.
func (w *world) read(t *testing.T, parts ...string) string {
	t.Helper()
	data, err := os.ReadFile(w.path(parts...))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > 1 && data[0] == 0xff && data[1] == 0xfe {
		units := make([]uint16, 0, len(data)/2)
		for i := 2; i+1 < len(data); i += 2 {
			units = append(units, uint16(data[i])|uint16(data[i+1])<<8)
		}
		return strings.ReplaceAll(string(utf16.Decode(units)), "\r\n", "\n")
	}
	return string(data)
}

// step runs one action and checks the commands it ran and the state the scheduler reports after.
func (w *world) step(t *testing.T, what string, action func(context.Context) error, want []string, after status.TimerState) {
	t.Helper()
	w.fake.ran = nil
	if err := action(context.Background()); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	if !slices.Equal(w.fake.ran, want) {
		t.Errorf("%s ran:\n%s\nwant:\n%s", what, strings.Join(w.fake.ran, "\n"), strings.Join(want, "\n"))
	}
	if got, err := w.timer.State(context.Background(), &w.spec); got != after || err != nil {
		t.Errorf("after %s the state is %s, %v; want %s", what, got, err, after)
	}
}

func (w *world) on(ctx context.Context) error {
	return w.timer.On(ctx, w.spec)
}

func (w *world) off(ctx context.Context) error {
	_, err := w.timer.Off(ctx)
	return err
}

func gone(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there", p)
		}
	}
}

func TestSystemdUserTimers(t *testing.T) {
	w := setup(t, config.Linux)
	query := "systemctl --user is-active --quiet test-rig-sync.timer"
	on := []string{query, "systemctl --user daemon-reload", "systemctl --user enable test-rig-sync.timer", "systemctl --user restart test-rig-sync.timer"}
	off := []string{query, "systemctl --user disable --now test-rig-sync.timer", "systemctl --user daemon-reload"}
	w.step(t, "the first on", w.on, on, status.TimerOn)

	units := []string{".config", "systemd", "user"}
	files := map[string]string{
		"test-rig-sync.service": `[Unit]
Description=aqt-rig sync

[Service]
Type=oneshot
ExecStart="/opt/aqt rig/aqt-rig" --home /home/me --repo "/home/me/my 100%% repo" sync --scheduled
`,
		"test-rig-sync.timer": `[Unit]
Description=Run aqt-rig sync

[Timer]
OnActiveSec=1min
OnUnitActiveSec=1800s

[Install]
WantedBy=timers.target
`,
	}
	for name, want := range files {
		if got := w.read(t, append(units, name)...); got != want {
			t.Errorf("%s:\n%s\nwant:\n%s", name, got, want)
		}
	}

	w.step(t, "the second on", w.on, on, status.TimerOn)
	w.step(t, "the first off", w.off, off, status.TimerOff)
	for name := range files {
		gone(t, w.path(append(units, name)...))
	}
	w.step(t, "the second off", w.off, []string{query}, status.TimerOff)

	if err := w.on(context.Background()); err != nil {
		t.Fatal(err)
	}
	clear(w.fake.loaded)
	w.step(t, "an off with the timer enabled but stopped", w.off, off, status.TimerOff)
}

func TestLaunchdAgents(t *testing.T) {
	w := setup(t, config.Mac)
	query := "launchctl print gui/501/test-rig-sync"
	plist := w.path("Library", "LaunchAgents", "test-rig-sync.plist")
	w.step(t, "the first on", w.on, []string{query, "launchctl bootstrap gui/501 " + plist}, status.TimerOn)

	header := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`
	want := header + "\t<key>Label</key>\n\t<string>test-rig-sync</string>\n" +
		"\t<key>ProgramArguments</key>\n\t<array>\n\t\t<string>/opt/aqt rig/aqt-rig</string>\n\t\t<string>--home</string>\n\t\t<string>/home/me</string>\n" +
		"\t\t<string>--repo</string>\n\t\t<string>/home/me/my 100% repo</string>\n\t\t<string>sync</string>\n\t\t<string>--scheduled</string>\n\t</array>\n" +
		"\t<key>ProcessType</key>\n\t<string>Background</string>\n" +
		"\t<key>StartInterval</key>\n\t<integer>1800</integer>\n\t<key>RunAtLoad</key>\n\t<true/>\n</dict>\n</plist>\n"
	if got := w.read(t, "Library", "LaunchAgents", "test-rig-sync.plist"); got != want {
		t.Errorf("sync plist:\n%s\nwant:\n%s", got, want)
	}

	w.step(t, "the second on", w.on, []string{query, "launchctl bootout gui/501/test-rig-sync", "launchctl bootstrap gui/501 " + plist}, status.TimerOn)
	w.step(t, "the first off", w.off, []string{query, "launchctl bootout gui/501/test-rig-sync"}, status.TimerOff)
	gone(t, plist)
	w.step(t, "the second off", w.off, []string{query}, status.TimerOff)
}

func TestTaskSchedulerTasks(t *testing.T) {
	w := setup(t, config.Windows)
	w.spec = timer.Spec{Binary: `C:\Program Files\aqt-rig\aqt-rig.exe`, Home: `C:\Users\me`, Repo: `C:\Users\me\dot "files"\`, SyncEvery: time.Hour}
	query := "schtasks /Query /TN test-rig-sync"
	task := w.path("state", "timer", "test-rig-sync.xml")
	on := []string{query, "schtasks /Create /TN test-rig-sync /XML " + task + " /F"}
	w.step(t, "the first on", w.on, on, status.TimerOn)

	want := `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.4" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>aqt-rig sync</Description>
  </RegistrationInfo>
  <Triggers>
    <TimeTrigger>
      <StartBoundary>2026-01-01T00:00:00</StartBoundary>
      <Repetition>
        <Interval>PT60M</Interval>
      </Repetition>
    </TimeTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable>
    <ExecutionTimeLimit>PT2H</ExecutionTimeLimit>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>C:\Windows\System32\conhost.exe</Command>
      <Arguments>--headless &#34;C:\Program Files\aqt-rig\aqt-rig.exe&#34; --home C:\Users\me --repo &#34;C:\Users\me\dot \&#34;files\&#34;\\&#34; sync --scheduled</Arguments>
    </Exec>
  </Actions>
</Task>
`
	if got := w.read(t, "state", "timer", "test-rig-sync.xml"); got != want {
		t.Errorf("sync task:\n%s\nwant:\n%s", got, want)
	}

	w.step(t, "the second on", w.on, on, status.TimerOn)
	w.step(t, "the first off", w.off, []string{query, "schtasks /Delete /TN test-rig-sync /F"}, status.TimerOff)
	gone(t, task)
	w.step(t, "the second off", w.off, []string{query}, status.TimerOff)
}

func TestAnOnAfterAFailedOneLoadsTheDefinitionOnDisk(t *testing.T) {
	w := setup(t, config.Linux)
	service := w.path(".config", "systemd", "user", "test-rig-sync.service")
	var loaded string
	scheduler, err := timer.New("test-rig", timer.Host{OS: config.Linux, Home: w.home}, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if has(args, "daemon-reload") {
			data, err := os.ReadFile(service)
			if err != nil {
				return nil, err
			}
			loaded = string(data)
		}
		return w.fake.run(ctx, name, args...)
	})
	if err != nil {
		t.Fatal(err)
	}
	w.timer = scheduler
	if err := w.on(context.Background()); err != nil {
		t.Fatal(err)
	}
	first := w.spec
	w.spec.Binary = "/opt/new/aqt-rig"
	w.fake.refuse = true
	if err := w.on(context.Background()); err == nil {
		t.Fatal("a refused registration succeeded")
	}
	w.spec, w.fake.refuse = first, false
	if err := w.on(context.Background()); err != nil {
		t.Fatal(err)
	}
	if onDisk := w.read(t, ".config", "systemd", "user", "test-rig-sync.service"); loaded != onDisk || !strings.Contains(loaded, first.Binary) {
		t.Errorf("systemd runs\n%s\nwhile the file says\n%s", loaded, onDisk)
	}
}

func TestAJobThatCouldNotBeReplacedIsNotCalledTheNewOne(t *testing.T) {
	w := setup(t, config.Windows)
	if err := w.on(context.Background()); err != nil {
		t.Fatal(err)
	}
	w.spec.Binary, w.fake.refuse = "/opt/new/aqt-rig", true
	if err := w.on(context.Background()); err == nil {
		t.Fatal("a refused registration succeeded")
	}
	if got, err := w.timer.State(context.Background(), &w.spec); got != status.TimerOutdated || err != nil {
		t.Errorf("the state is %s, %v", got, err)
	}
}

// OtherBinary reads back the binary each scheduler's job runs, quoted as it writes it, and names it
// only while that binary is all that differs from the job On would write now.
func TestOtherBinaryNamesTheBinaryOfAJobThatDiffersInNothingElse(t *testing.T) {
	for _, system := range []config.OS{config.Linux, config.Mac, config.Windows} {
		w := setup(t, system)
		ctx := context.Background()
		want := w.spec
		other := func() string {
			found, err := w.timer.OtherBinary(ctx, want)
			if err != nil {
				t.Fatalf("%s: %v", system, err)
			}
			return found
		}
		if found := other(); found != "" {
			t.Errorf("%s: a job that is off runs %q", system, found)
		}
		for _, old := range []string{`/opt/aqt rig/0.8.0/a"q%t$-rig`, `C:\Users\Me Too\mise\0.8.0\aqt-rig.exe`, `C:\odd "dir\\`} {
			w.spec.Binary = old
			if err := w.on(ctx); err != nil {
				t.Fatal(err)
			}
			if found := other(); found != old {
				t.Errorf("%s: the job runs %q, read back as %q", system, old, found)
			}
		}
		want.Binary = w.spec.Binary
		if found := other(); found != "" {
			t.Errorf("%s: a job that runs this binary differs in %q", system, found)
		}
		want.Binary, want.SyncEvery = "/opt/new/aqt-rig", time.Hour
		if found := other(); found != "" {
			t.Errorf("%s: a job with another interval differs only in %q", system, found)
		}
	}
}

// A drop-in that replaces ExecStart leaves the unit file as On wrote it, so only the command systemd
// loaded shows it.
func TestADropInThatReplacesTheCommandOverridesTheJob(t *testing.T) {
	w := setup(t, config.Linux)
	w.spec.Binary = "/opt/0.8.0/a$b/aqt-rig"
	if err := w.on(context.Background()); err != nil {
		t.Fatal(err)
	}
	args := "/opt/0.8.0/a$$b/aqt-rig --home " + w.spec.Home + " --repo " + w.spec.Repo + " sync --scheduled"
	for more, want := range map[string]bool{"": false, "--no-push": true} {
		w.fake.command = "ExecStart={ path=/opt/0.8.0/a$b/aqt-rig ; argv[]=" + strings.TrimSpace(args+" "+more) + " ; ignore_errors=no ; start_time=[n/a] }\n"
		next := w.spec
		next.Binary = "/opt/0.9.0/aqt-rig"
		if got, err := w.timer.Overridden(context.Background(), next); err != nil || got != want {
			t.Errorf("sync --scheduled %s: overridden %t, %v; want %t", more, got, err, want)
		}
	}
}

func TestASchedulerThatCannotBeAskedIsUnknown(t *testing.T) {
	noBus := func(_ context.Context, name string, args ...string) ([]byte, error) {
		return nil, &command.Error{Name: name, Args: args, Code: 1, Stderr: "Failed to connect to bus: No medium found", Err: errors.New("exit status 1")}
	}
	s, err := timer.New("test-rig", timer.Host{OS: config.Linux, Home: t.TempDir()}, noBus)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.State(context.Background(), nil); got != status.TimerUnknown || err == nil || !strings.Contains(err.Error(), "Failed to connect to bus") {
		t.Errorf("state %s, %v", got, err)
	}
}

func TestAJobNameMustBeSafeForEveryScheduler(t *testing.T) {
	for _, name := range []string{"", "aqt rig", "../x", `a\b`} {
		if _, err := timer.New(name, timer.Host{OS: config.Linux, Home: t.TempDir()}, nil); err == nil {
			t.Errorf("%q was accepted", name)
		}
	}
}

// otherHome is the scheduler of a home that is not the user's own, as path spells it, with the
// state folder aqt-rig keeps inside it.
func otherHome(t *testing.T, path string, fake *scheduler) *timer.Scheduler {
	t.Helper()
	host := timer.Host{OS: config.Windows, Home: path, SystemRoot: `C:/Windows`, StateDir: filepath.Join(path, ".local", "state", "aqt-rig"), OtherHome: true}
	s, err := timer.New("test-rig", host, fake.run)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTheFirstOnNamesTheJobOfAnotherHomeAndEverySpellingOfItFindsTheJob(t *testing.T) {
	fake := &scheduler{loaded: map[string]bool{}}
	home := filepath.Join(t.TempDir(), "not", "there")
	first := otherHome(t, home, fake)
	if got, err := first.State(context.Background(), nil); first.Job() != "" || got != status.TimerOff || err != nil || len(fake.ran) > 0 {
		t.Fatalf("before the first on: job %q, state %s, %v, ran %v", first.Job(), got, err, fake.ran)
	}
	spec := timer.Spec{Binary: "/opt/aqt-rig", Home: home, Repo: "/repo", SyncEvery: time.Hour}
	if err := first.On(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	job := first.Job()
	if !regexp.MustCompile(`^test-rig-sync-[0-9a-f]{16}$`).MatchString(job) {
		t.Fatalf("job %q", job)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	for _, spelling := range []string{home + string(filepath.Separator) + ".", alias} {
		if got := otherHome(t, spelling, fake).Job(); got != job {
			t.Errorf("%s names the job %q, not %q", spelling, got, job)
		}
	}
	fake.ran = nil
	if changed, err := otherHome(t, alias, fake).Off(context.Background()); !changed || err != nil || !slices.Contains(fake.ran, "schtasks /Delete /TN "+job+" /F") {
		t.Errorf("off through the alias: %v, %v, ran %v", changed, err, fake.ran)
	}
}

func TestTwoOtherHomesGetTwoJobsAndNeitherIsTheUsersOwn(t *testing.T) {
	fake := &scheduler{loaded: map[string]bool{}}
	var jobs []string
	for range 2 {
		home := t.TempDir()
		s := otherHome(t, home, fake)
		if err := s.On(context.Background(), timer.Spec{Binary: "/opt/aqt-rig", Home: home, Repo: "/repo", SyncEvery: time.Hour}); err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, s.Job())
	}
	if jobs[0] == jobs[1] || slices.Contains(jobs, "test-rig-sync") {
		t.Errorf("jobs %v", jobs)
	}
}

func TestAHomeMadeAgainWhereAnotherWasGetsAJobOfItsOwn(t *testing.T) {
	fake := &scheduler{loaded: map[string]bool{}}
	home := filepath.Join(t.TempDir(), "scratch")
	spec := timer.Spec{Binary: "/opt/aqt-rig", Home: home, Repo: "/repo", SyncEvery: time.Hour}
	first := otherHome(t, home, fake)
	if err := first.On(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(home, home+"-old"); err != nil {
		t.Fatal(err)
	}
	second := otherHome(t, home, fake)
	if err := second.On(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if first.Job() == second.Job() {
		t.Errorf("the new home took the old one's job %s", first.Job())
	}
}

func TestTwoFirstOnsForOneHomeAgreeOnTheJob(t *testing.T) {
	fake := &scheduler{loaded: map[string]bool{}}
	home := t.TempDir()
	spec := timer.Spec{Binary: "/opt/aqt-rig", Home: home, Repo: "/repo", SyncEvery: time.Hour}
	a, b := otherHome(t, home, fake), otherHome(t, home, fake)
	for _, s := range []*timer.Scheduler{a, b} {
		if err := s.On(context.Background(), spec); err != nil {
			t.Fatal(err)
		}
	}
	if a.Job() == "" || a.Job() != b.Job() || otherHome(t, home, fake).Job() != a.Job() {
		t.Errorf("jobs %q and %q", a.Job(), b.Job())
	}
}

// A home copied from another OS may carry a job id; systemd still has no job for it.
func TestOnLinuxAnotherHomeHasNoJobWhateverItsStateSays(t *testing.T) {
	fake := &scheduler{loaded: map[string]bool{}}
	home := t.TempDir()
	state := filepath.Join(home, ".local", "state", "aqt-rig")
	if err := os.MkdirAll(filepath.Join(state, "timer"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "timer", "job-id"), []byte("0123456789abcdef\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := timer.New("test-rig", timer.Host{OS: config.Linux, Home: home, StateDir: state, OtherHome: true}, fake.run)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.State(context.Background(), nil)
	changed, offErr := s.Off(context.Background())
	if got != status.TimerOff || err != nil || changed || offErr != nil || len(fake.ran) > 0 {
		t.Errorf("state %s, %v; off %v, %v; ran %v", got, err, changed, offErr, fake.ran)
	}
	if err := s.On(context.Background(), timer.Spec{Binary: "/opt/aqt-rig", Home: home, Repo: "/repo", SyncEvery: time.Hour}); err == nil || len(fake.ran) > 0 {
		t.Errorf("on: %v, ran %v", err, fake.ran)
	}
}
