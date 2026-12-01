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
}

var jobName = regexp.MustCompile(`test-rig-(sync|upgrade)`)

// missing is the exit code each scheduler gives for a job it does not have.
var missing = map[string]int{"systemctl": 3, "launchctl": 113, "schtasks": 1}

func (s *scheduler) run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	s.ran = append(s.ran, line)
	job := jobName.FindString(line)
	switch {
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
		spec: timer.Spec{Binary: "/opt/aqt rig/aqt-rig", Home: "/home/me", Repo: "/home/me/my 100% repo", SyncEvery: 30 * time.Minute, UpgradeEvery: config.Weekly},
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
	if got, err := w.timer.State(context.Background()); got != after || err != nil {
		t.Errorf("after %s the state is %s, %v; want %s", what, got, err, after)
	}
}

func (w *world) on(ctx context.Context) error {
	_, err := w.timer.On(ctx, w.spec)
	return err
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
	query := []string{"systemctl --user is-active --quiet test-rig-sync.timer", "systemctl --user is-active --quiet test-rig-upgrade.timer"}
	on := []string{
		query[0], "systemctl --user daemon-reload", "systemctl --user enable test-rig-sync.timer", "systemctl --user restart test-rig-sync.timer",
		query[1], "systemctl --user daemon-reload", "systemctl --user enable test-rig-upgrade.timer", "systemctl --user restart test-rig-upgrade.timer",
	}
	w.step(t, "the first on", w.on, on, status.TimerOn)

	units := []string{".config", "systemd", "user"}
	files := map[string]string{
		"test-rig-sync.service": `[Unit]
Description=aqt-rig sync

[Service]
Type=oneshot
ExecStart="/opt/aqt rig/aqt-rig" --home /home/me --repo "/home/me/my 100%% repo" sync
`,
		"test-rig-sync.timer": `[Unit]
Description=Run aqt-rig sync

[Timer]
OnActiveSec=1min
OnUnitActiveSec=1800s

[Install]
WantedBy=timers.target
`,
		"test-rig-upgrade.service": `[Unit]
Description=aqt-rig upgrade

[Service]
Type=oneshot
ExecStart="/opt/aqt rig/aqt-rig" --home /home/me --repo "/home/me/my 100%% repo" upgrade
`,
		"test-rig-upgrade.timer": `[Unit]
Description=Run aqt-rig upgrade

[Timer]
OnCalendar=Mon *-*-* 10:00:00
Persistent=true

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
	w.step(t, "the first off", w.off, []string{
		query[0], "systemctl --user disable --now test-rig-sync.timer", query[1], "systemctl --user disable --now test-rig-upgrade.timer", "systemctl --user daemon-reload",
	}, status.TimerOff)
	for name := range files {
		gone(t, w.path(append(units, name)...))
	}
	w.step(t, "the second off", w.off, query, status.TimerOff)

	if _, err := w.timer.On(context.Background(), w.spec); err != nil {
		t.Fatal(err)
	}
	clear(w.fake.loaded)
	w.step(t, "an off with the timers enabled but stopped", w.off, []string{
		query[0], "systemctl --user disable --now test-rig-sync.timer", query[1], "systemctl --user disable --now test-rig-upgrade.timer", "systemctl --user daemon-reload",
	}, status.TimerOff)
}

func TestLaunchdAgents(t *testing.T) {
	w := setup(t, config.Mac)
	query := []string{"launchctl print gui/501/test-rig-sync", "launchctl print gui/501/test-rig-upgrade"}
	agents := w.path("Library", "LaunchAgents")
	syncPlist, upgradePlist := filepath.Join(agents, "test-rig-sync.plist"), filepath.Join(agents, "test-rig-upgrade.plist")
	w.step(t, "the first on", w.on, []string{query[0], "launchctl bootstrap gui/501 " + syncPlist, query[1], "launchctl bootstrap gui/501 " + upgradePlist}, status.TimerOn)

	header := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`
	arguments := func(job string) string {
		return "\t<key>ProgramArguments</key>\n\t<array>\n\t\t<string>/opt/aqt rig/aqt-rig</string>\n\t\t<string>--home</string>\n\t\t<string>/home/me</string>\n" +
			"\t\t<string>--repo</string>\n\t\t<string>/home/me/my 100% repo</string>\n\t\t<string>" + job + "</string>\n\t</array>\n" +
			"\t<key>ProcessType</key>\n\t<string>Background</string>\n"
	}
	want := header + "\t<key>Label</key>\n\t<string>test-rig-sync</string>\n" + arguments("sync") +
		"\t<key>StartInterval</key>\n\t<integer>1800</integer>\n\t<key>RunAtLoad</key>\n\t<true/>\n</dict>\n</plist>\n"
	if got := w.read(t, "Library", "LaunchAgents", "test-rig-sync.plist"); got != want {
		t.Errorf("sync plist:\n%s\nwant:\n%s", got, want)
	}
	want = header + "\t<key>Label</key>\n\t<string>test-rig-upgrade</string>\n" + arguments("upgrade") +
		"\t<key>StartCalendarInterval</key>\n\t<dict>\n\t\t<key>Weekday</key>\n\t\t<integer>1</integer>\n" +
		"\t\t<key>Hour</key>\n\t\t<integer>10</integer>\n\t\t<key>Minute</key>\n\t\t<integer>0</integer>\n\t</dict>\n</dict>\n</plist>\n"
	if got := w.read(t, "Library", "LaunchAgents", "test-rig-upgrade.plist"); got != want {
		t.Errorf("upgrade plist:\n%s\nwant:\n%s", got, want)
	}

	w.step(t, "the second on", w.on, []string{
		query[0], "launchctl bootout gui/501/test-rig-sync", "launchctl bootstrap gui/501 " + syncPlist,
		query[1], "launchctl bootout gui/501/test-rig-upgrade", "launchctl bootstrap gui/501 " + upgradePlist,
	}, status.TimerOn)
	w.step(t, "the first off", w.off, []string{query[0], "launchctl bootout gui/501/test-rig-sync", query[1], "launchctl bootout gui/501/test-rig-upgrade"}, status.TimerOff)
	gone(t, syncPlist, upgradePlist)
	w.step(t, "the second off", w.off, query, status.TimerOff)
}

func TestTaskSchedulerTasks(t *testing.T) {
	w := setup(t, config.Windows)
	w.spec = timer.Spec{Binary: `C:\Program Files\aqt-rig\aqt-rig.exe`, Home: `C:\Users\me`, Repo: `C:\Users\me\dot "files"\`, SyncEvery: time.Hour, UpgradeEvery: config.Daily}
	query := []string{"schtasks /Query /TN test-rig-sync", "schtasks /Query /TN test-rig-upgrade"}
	syncXML, upgradeXML := w.path("state", "timer", "test-rig-sync.xml"), w.path("state", "timer", "test-rig-upgrade.xml")
	on := []string{
		query[0], "schtasks /Create /TN test-rig-sync /XML " + syncXML + " /F",
		query[1], "schtasks /Create /TN test-rig-upgrade /XML " + upgradeXML + " /F",
	}
	w.step(t, "the first on", w.on, on, status.TimerOn)

	task := func(job, trigger string) string {
		return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.4" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>aqt-rig ` + job + `</Description>
  </RegistrationInfo>
  <Triggers>
` + trigger + `  </Triggers>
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
      <Arguments>--headless &#34;C:\Program Files\aqt-rig\aqt-rig.exe&#34; --home C:\Users\me --repo &#34;C:\Users\me\dot \&#34;files\&#34;\\&#34; ` + job + `</Arguments>
    </Exec>
  </Actions>
</Task>
`
	}
	want := task("sync", `    <TimeTrigger>
      <StartBoundary>2026-01-01T00:00:00</StartBoundary>
      <Repetition>
        <Interval>PT60M</Interval>
      </Repetition>
    </TimeTrigger>
`)
	if got := w.read(t, "state", "timer", "test-rig-sync.xml"); got != want {
		t.Errorf("sync task:\n%s\nwant:\n%s", got, want)
	}
	want = task("upgrade", `    <CalendarTrigger>
      <StartBoundary>2026-01-05T10:00:00</StartBoundary>
      <ScheduleByDay>
        <DaysInterval>1</DaysInterval>
      </ScheduleByDay>
    </CalendarTrigger>
`)
	if got := w.read(t, "state", "timer", "test-rig-upgrade.xml"); got != want {
		t.Errorf("upgrade task:\n%s\nwant:\n%s", got, want)
	}

	w.step(t, "the second on", w.on, on, status.TimerOn)
	w.step(t, "the first off", w.off, []string{query[0], "schtasks /Delete /TN test-rig-sync /F", query[1], "schtasks /Delete /TN test-rig-upgrade /F"}, status.TimerOff)
	gone(t, syncXML, upgradeXML)
	w.step(t, "the second off", w.off, query, status.TimerOff)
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

func TestASchedulerThatCannotBeAskedIsUnknown(t *testing.T) {
	noBus := func(_ context.Context, name string, args ...string) ([]byte, error) {
		return nil, &command.Error{Name: name, Args: args, Code: 1, Stderr: "Failed to connect to bus: No medium found", Err: errors.New("exit status 1")}
	}
	s, err := timer.New("test-rig", timer.Host{OS: config.Linux, Home: t.TempDir()}, noBus)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.State(context.Background()); got != status.TimerUnknown || err == nil || !strings.Contains(err.Error(), "Failed to connect to bus") {
		t.Errorf("state %s, %v", got, err)
	}
}

func TestOneJobOfTwoIsNeitherOnNorOff(t *testing.T) {
	w := setup(t, config.Windows)
	w.fake.loaded["test-rig-sync"] = true
	if got, err := w.timer.State(context.Background()); got != status.TimerUnknown || err == nil || !strings.Contains(err.Error(), "only test-rig-sync is scheduled") {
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
