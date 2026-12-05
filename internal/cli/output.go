package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// printer writes one line per item: a short label, then the text.
type printer struct {
	w     io.Writer
	color bool
}

func newPrinter(w io.Writer, color bool) printer {
	return printer{w, color}
}

var colors = map[apply.Level]string{apply.Info: "36", apply.OK: "32", apply.Warn: "33", apply.Fail: "31"}

func (p printer) line(level apply.Level, label, text string) {
	padded := fmt.Sprintf("%-8s", label)
	if p.color {
		padded = "\033[" + colors[level] + "m" + padded + "\033[0m"
	}
	fmt.Fprintln(p.w, padded, strings.ReplaceAll(text, "\n", "\n"+strings.Repeat(" ", 9)))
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
