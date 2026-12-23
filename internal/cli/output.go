package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// printer writes one line per item: a short label, then the text. With lines set it collects
// them for --json instead, and w discards the text a command prints besides its lines.
type printer struct {
	w     io.Writer
	color bool
	lines *[]jsonLine
}

func newPrinter(w io.Writer, color bool) printer {
	return printer{w: w, color: color}
}

var (
	colors     = map[apply.Level]string{apply.Info: "36", apply.OK: "32", apply.Warn: "33", apply.Fail: "31"}
	levelNames = map[apply.Level]string{apply.Info: "info", apply.OK: "ok", apply.Warn: "warn", apply.Fail: "fail"}
)

func (p printer) line(level apply.Level, label, text string) {
	if p.lines != nil {
		*p.lines = append(*p.lines, jsonLine{levelNames[level], label, text})
		return
	}
	padded := fmt.Sprintf("%-8s", label)
	if p.color {
		padded = "\033[" + colors[level] + "m" + padded + "\033[0m"
	}
	fmt.Fprintln(p.w, padded, strings.ReplaceAll(text, "\n", "\n"+strings.Repeat(" ", 9)))
}

// envelopeVersion is the schema_version of the envelope; docs/spec.md says when it changes.
const envelopeVersion = 1

type envelope struct {
	SchemaVersion int        `json:"schema_version"`
	Command       string     `json:"command"`
	ExitCode      int        `json:"exit_code"`
	Lines         []jsonLine `json:"lines"`
	Result        any        `json:"result,omitempty"`
	Error         string     `json:"error,omitempty"`
	ErrorCode     ErrorCode  `json:"error_code,omitempty"`
}

// ErrorCode names, in the envelope, an error a script can act on without reading its message.
type ErrorCode string

const (
	ErrorInvalidConfig  ErrorCode = "config-invalid"
	ErrorPinned         ErrorCode = "rig-version"
	ErrorUsage          ErrorCode = "usage"
	ErrorLockHeld       ErrorCode = "lock-held"
	ErrorUnknownProfile ErrorCode = "profile-unknown"
	ErrorUnknownFile    ErrorCode = "unknown-file"
	ErrorNoRepo         ErrorCode = "no-repo"
	ErrorNotChosen      ErrorCode = "repo-not-chosen"
	ErrorInterrupted    ErrorCode = "interrupted"
)

// notChosenError refuses a repo the user did not choose.
type notChosenError struct{ error }

func (e notChosenError) Unwrap() error { return e.error }

// errorCodeOf is the code of the error a command ended with, or "" for one that has none, such as
// a failure its lines already name.
func errorCodeOf(err error, code int) ErrorCode {
	_, notChosen := errors.AsType[notChosenError](err)
	_, missingRig := errors.AsType[config.MissingRigError](err)
	_, invalid := errors.AsType[*config.Error](err)
	switch {
	case errors.Is(err, errPinned):
		return ErrorPinned
	case err == nil || errors.Is(err, errQuiet):
		return ""
	case errors.Is(err, errRunning) || errors.Is(err, lock.ErrHeld):
		return ErrorLockHeld
	case errors.Is(err, config.ErrUnknownProfile):
		return ErrorUnknownProfile
	case errors.Is(err, apply.ErrUnknownFile):
		return ErrorUnknownFile
	case invalid:
		return ErrorInvalidConfig
	case missingRig || errors.Is(err, config.ErrNoRepo):
		return ErrorNoRepo
	case notChosen || errors.Is(err, secrets.ErrNotChosen):
		return ErrorNotChosen
	case errors.Is(err, context.Canceled):
		return ErrorInterrupted
	case code == ExitUsage:
		return ErrorUsage
	}
	return ""
}

type jsonLine struct {
	Level string `json:"level"`
	Label string `json:"label"`
	Text  string `json:"text"`
}

// document prints v as the one document of --json.
func (g *globals) document(v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(g.stdout, string(data)); err != nil {
		return err
	}
	g.printed = true
	return nil
}

// writeEnvelope prints the envelope of cmd, unless it printed a document of its own.
func (g *globals) writeEnvelope(cmd *cobra.Command, code int, message string, errCode ErrorCode) error {
	if g.printed {
		return nil
	}
	name := ""
	if cmd != nil && cmd.HasParent() {
		_, name, _ = strings.Cut(cmd.CommandPath(), " ")
		if args := cmd.Flags().Args(); len(args) > 0 && slices.Contains(cmd.ValidArgs, args[0]) {
			name += " " + args[0]
		}
	}
	return g.document(envelope{envelopeVersion, name, code, append([]jsonLine{}, g.lines...), g.result, message, errCode})
}

// copyable says the paths survive in a command to copy. Output indents the line after a line
// break, which would change a path that holds one.
func copyable(paths ...string) bool {
	return !slices.ContainsFunc(paths, func(path string) bool { return strings.ContainsAny(path, "\r\n") })
}

// homeFlag is the --home a command to copy needs to work on this home in the same shell, or ""
// when neither --home nor AQT_RIG_HOME chose it.
func (g *globals) homeFlag(sys *System) string {
	if g.home == "" && sys.Getenv("AQT_RIG_HOME") == "" {
		return ""
	}
	return " --home " + command.ShellArg(sys.Home)
}

func joinNames(names []string) string {
	return strings.Join(names, ", ")
}

// Terminal is the System of a real process.
func Terminal(version string) System {
	home, _ := os.UserHomeDir()
	dir, _ := os.Getwd()
	environ := os.Environ()
	hostname, _ := os.Hostname()
	stdin := int(os.Stdin.Fd())
	stdout := int(os.Stdout.Fd())
	reader := bufio.NewReader(os.Stdin)
	return System{
		Version:    version,
		Home:       home,
		Dir:        dir,
		Hostname:   hostname,
		Stdin:      os.Stdin,
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
		Getenv:     os.Getenv,
		Environ:    environ,
		Terminal:   term.IsTerminal(stdin) && hasConsoleWindow(),
		Color:      term.IsTerminal(stdout),
		Prompter:   terminalPrompter{reader: reader, fd: stdin, out: os.Stdout},
		Now:        time.Now,
		Runner:     func(home string) command.Runner { return command.Real(home, os.Getenv, environ) },
		Executable: executable(),
		HandOver:   runRelease,
		UID:        os.Getuid(),
		LingerDir:  "/var/lib/systemd/linger",
		HTTP:       &http.Client{},
		Downloads:  secrets.Downloads(secrets.HostOS(), runtime.GOARCH),
	}
}

// terminalPrompter reads answers from a terminal. Secrets are read without echo.
type terminalPrompter struct {
	reader *bufio.Reader
	fd     int
	out    io.Writer
}

func (t terminalPrompter) ReadLine(ctx context.Context, prompt string) (string, error) {
	line, err := t.ask(ctx, prompt, func() (string, error) { return t.reader.ReadString('\n') })
	if err != nil {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func (t terminalPrompter) ReadSecret(ctx context.Context, prompt string) (string, error) {
	echoing, err := term.GetState(t.fd)
	if err != nil {
		return "", err
	}
	secret, err := t.ask(ctx, prompt, func() (string, error) {
		secret, err := term.ReadPassword(t.fd)
		return string(secret), err
	})
	if ctx.Err() != nil {
		// The abandoned read leaves echo off, and the terminal would stay so after aqt-rig ends.
		_ = term.Restore(t.fd, echoing)
	}
	fmt.Fprintln(t.out)
	return secret, err
}

// ask prints prompt and returns what read returns, or the context's error as soon as the
// context ends. A read from a terminal cannot be stopped, so it is left to end with the process.
func (t terminalPrompter) ask(ctx context.Context, prompt string, read func() (string, error)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	fmt.Fprint(t.out, prompt)
	type answer struct {
		text string
		err  error
	}
	answered := make(chan answer, 1)
	go func() {
		text, err := read()
		answered <- answer{text, err}
	}()
	select {
	case a := <-answered:
		return a.text, a.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (t terminalPrompter) Confirm(ctx context.Context, question string) (bool, error) {
	answer, err := t.ReadLine(ctx, question)
	if err != nil {
		return false, err
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes", nil
}
