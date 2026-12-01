package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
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
	fmt.Fprintln(p.w, padded, text)
}

func joinNames(names []string) string {
	return strings.Join(names, ", ")
}

// Terminal is the System of a real process.
func Terminal(version string) System {
	home, _ := os.UserHomeDir()
	environ := os.Environ()
	hostname, _ := os.Hostname()
	stdin := int(os.Stdin.Fd())
	stdout := int(os.Stdout.Fd())
	reader := bufio.NewReader(os.Stdin)
	return System{
		Version:    version,
		Home:       home,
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
	}
}

// terminalPrompter reads answers from a terminal. Secrets are read without echo.
type terminalPrompter struct {
	reader *bufio.Reader
	fd     int
	out    io.Writer
}

func (t terminalPrompter) ReadLine(prompt string) (string, error) {
	fmt.Fprint(t.out, prompt)
	line, err := t.reader.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func (t terminalPrompter) ReadSecret(prompt string) (string, error) {
	fmt.Fprint(t.out, prompt)
	secret, err := term.ReadPassword(t.fd)
	fmt.Fprintln(t.out)
	return string(secret), err
}

func (t terminalPrompter) Confirm(question string) (bool, error) {
	answer, err := t.ReadLine(question)
	if err != nil {
		return false, err
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes", nil
}
