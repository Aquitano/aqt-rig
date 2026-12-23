package timer

import (
	"context"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/Aquitano/aqt-rig/internal/command"
)

// systemd runs the job as a oneshot service started by a timer in the user's systemd. The
// timer fires a minute after it starts, which is also a minute after each login or boot, so a
// machine that was off catches up.
type systemd struct {
	run command.Runner
	dir string
}

func (b systemd) files(job string, spec Spec) []file {
	service := fmt.Sprintf("[Unit]\nDescription=aqt-rig sync\n\n[Service]\nType=oneshot\nExecStart=%s\n", systemdCommand(spec.args()))
	timer := fmt.Sprintf("[Unit]\nDescription=Run aqt-rig sync\n\n[Timer]\nOnActiveSec=1min\nOnUnitActiveSec=%ds\n\n[Install]\nWantedBy=timers.target\n", int(spec.SyncEvery/time.Second))
	return []file{
		{filepath.Join(b.dir, job+".service"), []byte(service)},
		{filepath.Join(b.dir, job+".timer"), []byte(timer)},
	}
}

func (b systemd) systemctl(ctx context.Context, args ...string) error {
	_, err := b.run(ctx, "systemctl", append([]string{"--user"}, args...)...)
	return err
}

func (b systemd) registered(ctx context.Context, job string) (bool, error) {
	// systemctl says 3 for a unit that is not active and 4 for no such unit.
	return exists(b.systemctl(ctx, "is-active", "--quiet", job+".timer"), 3, 4)
}

func (b systemd) register(ctx context.Context, job string, _ []file, _ bool) error {
	if err := b.systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if err := b.systemctl(ctx, "enable", job+".timer"); err != nil {
		return err
	}
	return b.systemctl(ctx, "restart", job+".timer")
}

// unregister also disables a timer that is enabled but stopped, which would otherwise leave
// its link in timers.target.wants.
func (b systemd) unregister(ctx context.Context, job string, _ bool) error {
	return b.systemctl(ctx, "disable", "--now", job+".timer")
}

func (b systemd) removed(ctx context.Context) error {
	return b.systemctl(ctx, "daemon-reload")
}

func (b systemd) binary(job string) string {
	data, _ := os.ReadFile(filepath.Join(b.dir, job+".service"))
	_, line, _ := strings.Cut(string(data), "\nExecStart=")
	line, _, _ = strings.Cut(line, "\n")
	var first string
	if rest, quoted := strings.CutPrefix(line, `"`); quoted {
		var out strings.Builder
		for i := 0; i < len(rest) && rest[i] != '"'; i++ {
			if rest[i] == '\\' && i+1 < len(rest) {
				i++
			}
			out.WriteByte(rest[i])
		}
		first = out.String()
	} else {
		first, _, _ = strings.Cut(line, " ")
	}
	return strings.NewReplacer("%%", "%", "$$", "$").Replace(first)
}

// overridden compares the command systemd loaded, with every drop-in applied, with the one of spec.
// systemctl show joins the arguments with spaces and leaves $$ as the unit file has it.
func (b systemd) overridden(ctx context.Context, job string, spec Spec) (bool, error) {
	out, err := b.run(ctx, "systemctl", "--user", "show", job+".service", "--property=ExecStart")
	if err != nil {
		return false, err
	}
	want := "argv[]=" + strings.ReplaceAll(strings.Join(spec.args(), " "), "$", "$$") + " ;"
	return strings.Contains(string(out), "argv[]=") && !strings.Contains(string(out), want), nil
}

// systemdCommand quotes each argument for ExecStart, where % and $ are expanded.
func systemdCommand(args []string) string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		arg = strings.NewReplacer("%", "%%", "$", "$$").Replace(arg)
		if arg != "" && !strings.ContainsAny(arg, " \t\"'\\;") {
			quoted = append(quoted, arg)
			continue
		}
		quoted = append(quoted, `"`+strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(arg)+`"`)
	}
	return strings.Join(quoted, " ")
}

// launchd loads the job as an agent in the user's GUI domain. The agent also runs when it loads,
// at login.
type launchd struct {
	run    command.Runner
	dir    string
	domain string
}

func (b launchd) files(job string, spec Spec) []file {
	var plist strings.Builder
	plist.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + escape(job) + `</string>
	<key>ProgramArguments</key>
	<array>
`)
	for _, arg := range spec.args() {
		plist.WriteString("\t\t<string>" + escape(arg) + "</string>\n")
	}
	plist.WriteString("\t</array>\n\t<key>ProcessType</key>\n\t<string>Background</string>\n")
	fmt.Fprintf(&plist, "\t<key>StartInterval</key>\n\t<integer>%d</integer>\n\t<key>RunAtLoad</key>\n\t<true/>\n", int(spec.SyncEvery/time.Second))
	plist.WriteString("</dict>\n</plist>\n")
	return []file{{filepath.Join(b.dir, job+".plist"), []byte(plist.String())}}
}

var firstProgramArgument = regexp.MustCompile(`<key>ProgramArguments</key>\s*<array>\s*<string>([^<]*)</string>`)

func (b launchd) binary(job string) string {
	data, _ := os.ReadFile(filepath.Join(b.dir, job+".plist"))
	if found := firstProgramArgument.FindSubmatch(data); found != nil {
		return html.UnescapeString(string(found[1]))
	}
	return ""
}

func (b launchd) target(job string) string {
	return b.domain + "/" + job
}

func (b launchd) registered(ctx context.Context, job string) (bool, error) {
	_, err := b.run(ctx, "launchctl", "print", b.target(job))
	// launchctl documents no exit code for a service it cannot find, so any refusal counts.
	if command.Exited(err) {
		return false, nil
	}
	return exists(err)
}

// register replaces a loaded agent, since bootstrap refuses one that is already loaded.
func (b launchd) register(ctx context.Context, job string, files []file, loaded bool) error {
	if err := b.unregister(ctx, job, loaded); err != nil {
		return err
	}
	_, err := b.run(ctx, "launchctl", "bootstrap", b.domain, files[0].path)
	return err
}

func (b launchd) unregister(ctx context.Context, job string, loaded bool) error {
	if !loaded {
		return nil
	}
	_, err := b.run(ctx, "launchctl", "bootout", b.target(job))
	return err
}

func (b launchd) removed(context.Context) error { return nil }

// taskScheduler registers the job as a task of the current user with an interactive logon,
// so git reaches the remote with the same ssh-agent and credential manager as in a terminal.
// The task starts aqt-rig through `conhost.exe --headless`, which gives it a console without a
// window; started directly, a console program opens a window on every run. StartWhenAvailable
// runs a start the machine missed while it was off.
type taskScheduler struct {
	run     command.Runner
	dir     string
	conhost string
}

func (b taskScheduler) files(job string, spec Spec) []file {
	arguments := []string{"--headless"}
	for _, arg := range spec.args() {
		arguments = append(arguments, windowsArg(arg))
	}
	task := `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.4" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>aqt-rig sync</Description>
  </RegistrationInfo>
  <Triggers>
    <TimeTrigger>
      <StartBoundary>2026-01-01T00:00:00</StartBoundary>
      <Repetition>
        <Interval>PT` + strconv.Itoa(int(spec.SyncEvery/time.Minute)) + `M</Interval>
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
      <Command>` + escape(b.conhost) + `</Command>
      <Arguments>` + escape(strings.Join(arguments, " ")) + `</Arguments>
    </Exec>
  </Actions>
</Task>
`
	return []file{{filepath.Join(b.dir, job+".xml"), utf16File(strings.ReplaceAll(task, "\n", "\r\n"))}}
}

var taskArguments = regexp.MustCompile(`<Arguments>--headless ([^<]*)</Arguments>`)

func (b taskScheduler) binary(job string) string {
	data, _ := os.ReadFile(filepath.Join(b.dir, job+".xml"))
	if len(data) < 2 {
		return ""
	}
	units := make([]uint16, 0, len(data)/2)
	for i := 2; i+1 < len(data); i += 2 {
		units = append(units, binary.LittleEndian.Uint16(data[i:]))
	}
	if found := taskArguments.FindStringSubmatch(string(utf16.Decode(units))); found != nil {
		return firstWindowsArg(html.UnescapeString(found[1]))
	}
	return ""
}

// firstWindowsArg is the first argument of a command line, split the way windowsArg quotes it.
func firstWindowsArg(line string) string {
	var out strings.Builder
	quoted, backslashes := false, 0
	for _, r := range line {
		switch r {
		case '\\':
			backslashes++
			continue
		case '"':
			out.WriteString(strings.Repeat(`\`, backslashes/2))
			if backslashes%2 == 1 {
				out.WriteRune(r)
			} else {
				quoted = !quoted
			}
			backslashes = 0
			continue
		}
		out.WriteString(strings.Repeat(`\`, backslashes))
		backslashes = 0
		if (r == ' ' || r == '\t') && !quoted {
			return out.String()
		}
		out.WriteRune(r)
	}
	out.WriteString(strings.Repeat(`\`, backslashes))
	return out.String()
}

func (b taskScheduler) registered(ctx context.Context, job string) (bool, error) {
	_, err := b.run(ctx, "schtasks", "/Query", "/TN", job)
	// schtasks says 1 for a task it cannot find, and for most other failures too; its message
	// is translated, so the code is all there is to go on.
	return exists(err, 1)
}

func (b taskScheduler) register(ctx context.Context, job string, files []file, _ bool) error {
	_, err := b.run(ctx, "schtasks", "/Create", "/TN", job, "/XML", files[0].path, "/F")
	return err
}

func (b taskScheduler) unregister(ctx context.Context, job string, loaded bool) error {
	if !loaded {
		return nil
	}
	_, err := b.run(ctx, "schtasks", "/Delete", "/TN", job, "/F")
	return err
}

func (b taskScheduler) removed(context.Context) error { return nil }

// utf16File encodes text as UTF-16 with a byte order mark, the only encoding schtasks reads.
func utf16File(text string) []byte {
	out := []byte{0xff, 0xfe}
	for _, unit := range utf16.Encode([]rune(text)) {
		out = binary.LittleEndian.AppendUint16(out, unit)
	}
	return out
}

// windowsArg quotes an argument the way Windows programs split their command line.
func windowsArg(arg string) string {
	if arg != "" && !strings.ContainsAny(arg, " \t\"") {
		return arg
	}
	var out strings.Builder
	out.WriteByte('"')
	backslashes := 0
	for _, r := range arg {
		switch r {
		case '\\':
			backslashes++
			continue
		case '"':
			out.WriteString(strings.Repeat(`\`, 2*backslashes+1))
		default:
			out.WriteString(strings.Repeat(`\`, backslashes))
		}
		backslashes = 0
		out.WriteRune(r)
	}
	out.WriteString(strings.Repeat(`\`, 2*backslashes))
	out.WriteByte('"')
	return out.String()
}

func escape(text string) string {
	var out strings.Builder
	_ = xml.EscapeText(&out, []byte(text))
	return out.String()
}
