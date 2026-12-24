// Package command starts the programs aqt-rig runs: it finds them on the tool path, ends a
// program's whole process tree at its deadline, and reports a failure as an Error. The scheduler
// and the package managers run through a Runner, so tests see the exact commands.
package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// OutputWait bounds the wait for a program's output after it ends, since a child such as ssh
// can keep its pipes open.
const OutputWait = 5 * time.Second

// Runner runs a program and returns what it wrote to standard output.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// ErrNotFound is a program that is not on the tool path.
var ErrNotFound = exec.ErrNotFound

// Error is a program that ran and did not succeed, or did not start. Code is its exit code, or
// -1 when it did not start or was stopped.
type Error struct {
	Name   string
	Args   []string
	Code   int
	Stderr string
	Err    error
}

// NewError is the Error of name run with args, which ended in err after writing stderr. It holds no
// login of a URL, since an Error reaches output, the state and the report.
func NewError(name string, args []string, stderr string, err error) *Error {
	code := -1
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	}
	shown := make([]string, len(args))
	for i, arg := range args {
		shown[i] = WithoutLogins(arg)
	}
	return &Error{Name: name, Args: shown, Code: code, Stderr: strings.TrimSpace(WithoutLogins(stderr)), Err: err}
}

var (
	httpLogin   = regexp.MustCompile(`(?i)(https?://)[^\s'"/]*@`)
	urlPassword = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://[^\s'"/:@]*):[^\s'"/]*@`)
)

// WithoutLogins is text without the login of each http or https URL in it, where the name alone can
// be a token, and without the password of any other.
func WithoutLogins(text string) string {
	return urlPassword.ReplaceAllString(httpLogin.ReplaceAllString(text, "$1"), "$1@")
}

func (e *Error) Error() string {
	text := fmt.Sprintf("%s %s: %v", e.Name, strings.Join(e.Args, " "), e.Err)
	if e.Stderr != "" {
		text += ": " + e.Stderr
	}
	return text
}

func (e *Error) Unwrap() error { return e.Err }

// Exited says whether err is a program that ran and exited with a code other than 0.
func Exited(err error) bool {
	var failed *Error
	return errors.As(err, &failed) && failed.Code > 0
}

// Real runs programs from the home folder, found on the extended tool path, so a timer finds
// mise and Homebrew where a terminal does.
func Real(home string, getenv func(string) string, environ []string) Runner {
	return RealIn(home, ToolPath(home, getenv), getenv, environ)
}

// RealIn is Real from the folder dir, with path as the tool path.
func RealIn(dir, path string, getenv func(string) string, environ []string) Runner {
	return func(ctx context.Context, name string, args ...string) ([]byte, error) {
		program, err := find(name, path, getenv)
		if err != nil {
			return nil, NewError(name, args, "", err)
		}
		for attempt := 1; ; attempt++ {
			cmd := exec.CommandContext(ctx, program, args...)
			cmd.Dir = dir
			cmd.Env = WithEnv(environ, map[string]string{"PATH": path})
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := Exec(ctx, cmd)
			if err == nil {
				return stdout.Bytes(), nil
			}
			if !errors.Is(err, syscall.ETXTBSY) || attempt == busyAttempts {
				return stdout.Bytes(), NewError(name, args, stderr.String(), err)
			}
			if !pause(ctx, time.Duration(attempt)*busyPause) {
				return nil, NewError(name, args, "", ctx.Err())
			}
		}
	}
}

// Linux refuses to start a program that a process holds open for writing. A program aqt-rig has
// just written, such as a downloaded Varlock, is held that way for a moment by any process another
// goroutine forked before the file was closed, so its start is tried again
// (https://go.dev/issue/22315).
const (
	busyAttempts = 5
	busyPause    = 20 * time.Millisecond
)

// pause waits for d, and says false when ctx ends first.
func pause(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// find looks a program up on path. A program given with its folder is used as it is.
func find(name, path string, getenv func(string) string) (string, error) {
	if filepath.IsAbs(name) {
		return name, nil
	}
	if found, ok := Find(name, path, getenv); ok {
		return found, nil
	}
	return "", fmt.Errorf("%s is not on the tool path: %w", name, ErrNotFound)
}

// Exec runs cmd, made by exec.CommandContext from ctx. When ctx has a deadline, its end stops
// every process cmd started, also while a child still holds the output after cmd exited. Without a
// deadline cmd runs as it is: a process group of its own would lose Ctrl-C and the terminal. Either
// way the wait for output stops OutputWait after cmd ends, and a child that still holds it then,
// such as a service cmd started, does not make a cmd that succeeded fail.
func Exec(ctx context.Context, cmd *exec.Cmd) error {
	cmd.WaitDelay = OutputWait
	run := cmd.Run
	if _, bound := ctx.Deadline(); bound {
		run = func() error { return runTree(ctx, cmd, false) }
	}
	if err := run(); !errors.Is(err, exec.ErrWaitDelay) {
		return err
	}
	return nil
}

// ExecContained runs cmd like Exec with a deadline, and once cmd exits, however it exits, it ends
// every process cmd started, so none outlives it. Its result is cmd's own, even when a child held
// the output. The wait for output a process holds after that, such as one that left the tree with
// setsid, stops after OutputWait.
func ExecContained(ctx context.Context, cmd *exec.Cmd) error {
	out, err := relay(cmd)
	if err != nil {
		return err
	}
	return errors.Join(runTree(ctx, cmd, true), out.finish())
}

// relayed is output that cmd writes to a pipe of this process, so cmd.Wait returns once cmd
// exits, rather than once the last process that holds the output lets go of it.
type relayed struct {
	writes, reads []*os.File
	copied        sync.WaitGroup
}

func relay(cmd *exec.Cmd) (*relayed, error) {
	r := &relayed{}
	pipe := func(w io.Writer) (io.Writer, error) {
		if _, ok := w.(*os.File); ok || w == nil {
			return w, nil
		}
		read, write, err := os.Pipe()
		if err != nil {
			return nil, errors.Join(fmt.Errorf("create an output pipe: %w", err), r.finish())
		}
		r.writes, r.reads = append(r.writes, write), append(r.reads, read)
		r.copied.Go(func() { _, _ = io.Copy(w, read) })
		return write, nil
	}
	shared := cmd.Stderr != nil && reflect.TypeOf(cmd.Stderr).Comparable() && cmd.Stderr == cmd.Stdout
	stdout, err := pipe(cmd.Stdout)
	if err != nil {
		return nil, err
	}
	stderr := stdout
	if !shared {
		if stderr, err = pipe(cmd.Stderr); err != nil {
			return nil, err
		}
	}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	return r, nil
}

func (r *relayed) finish() error {
	var err error
	for _, write := range r.writes {
		err = errors.Join(err, write.Close())
	}
	copied := make(chan struct{})
	go func() {
		r.copied.Wait()
		close(copied)
	}()
	select {
	case <-copied:
	case <-time.After(OutputWait):
		for _, read := range r.reads {
			_ = read.Close()
		}
		<-copied
	}
	for _, read := range r.reads {
		_ = read.Close()
	}
	return err
}

// waitTree waits for a started cmd whose Cancel ends its whole tree. exec stops watching ctx
// once cmd itself exits, so a context that ends while a child holds the output calls Cancel
// here, and cmd counts as stopped, whatever its own exit code was.
func waitTree(ctx context.Context, cmd *exec.Cmd) error {
	stop := context.AfterFunc(ctx, func() { _ = cmd.Cancel() })
	err := cmd.Wait()
	if !stop() {
		return ctx.Err()
	}
	return err
}

// ToolPath is PATH with the bin folders installers add to shell profiles in front, so a tool
// installed by an earlier step is found the same way from a terminal and from a timer.
func ToolPath(home string, getenv func(string) string) string {
	return strings.Join(append(ToolDirs(home, getenv), getenv("PATH")), string(os.PathListSeparator))
}

// ToolDirs are the bin folders installers add to shell profiles that exist on this machine.
func ToolDirs(home string, getenv func(string) string) []string {
	return toolDirsOn(runtime.GOOS, home, getenv)
}

// toolDirsOn offers each folder only on the system goos it belongs to, and keeps it only when it
// is absolute here. On Windows /opt/homebrew/bin names a folder on the current drive, which any
// account may create, and on Linux C:/Program Files/PowerShell/7 a folder under the working
// directory: a program planted there would run before the real one in every step.
func toolDirsOn(goos, home string, getenv func(string) string) []string {
	candidates := []string{filepath.Join(home, ".local", "bin"), filepath.Join(home, ".local", "share", "mise", "shims")}
	switch goos {
	case "windows":
		local := getenv("LOCALAPPDATA")
		if local == "" {
			local = home
		}
		candidates = append(candidates,
			filepath.Join(local, "mise", "shims"),
			filepath.Join(local, "Microsoft", "WinGet", "Links"),
			"C:/Program Files/PowerShell/7",
		)
	case "darwin":
		candidates = append([]string{"/opt/homebrew/bin"}, append(candidates, "/usr/local/bin")...)
	default:
		candidates = append(candidates, "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin")
	}
	var found []string
	for _, candidate := range candidates {
		dir := filepath.FromSlash(candidate)
		if !filepath.IsAbs(dir) {
			continue
		}
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			found = append(found, dir)
		}
	}
	return found
}

// Find looks a command up on the absolute folders of a PATH-style list, honouring PATHEXT on
// Windows. It passes over a relative folder, such as ., which would run a program from whatever
// folder aqt-rig was started in.
func Find(command, path string, getenv func(string) string) (string, bool) {
	extensions := []string{""}
	if runtime.GOOS == "windows" {
		// Windows runs no file without an extension, so a bare pwsh must not hide a later pwsh.exe.
		if filepath.Ext(command) == "" {
			extensions = nil
		}
		pathext := getenv("PATHEXT")
		if pathext == "" {
			pathext = ".com;.exe;.bat;.cmd"
		}
		extensions = append(extensions, strings.Split(strings.ToLower(pathext), ";")...)
	}
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, ext := range extensions {
			candidate := filepath.Join(dir, command+ext)
			info, err := os.Stat(candidate)
			if err == nil && info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode().Perm()&0o111 != 0) {
				return candidate, true
			}
		}
	}
	return "", false
}

// serviceTokens are the names a 1Password service-account token goes by: 1Password's own and the
// one Varlock's docs use. The scheduled job's environment is where an owner puts one for Varlock.
var serviceTokens = []string{"OP_SERVICE_ACCOUNT_TOKEN", "OP_TOKEN"}

// ServiceToken says whether name is a 1Password service-account token, in any case.
func ServiceToken(name string) bool {
	return slices.ContainsFunc(serviceTokens, func(token string) bool { return strings.EqualFold(name, token) })
}

// WithEnv is the environment of a program aqt-rig starts: environ without the service tokens,
// with set replacing or adding variables. Names compare without case on Windows. Only set brings a
// token back, which the Varlock run that reads the values does.
func WithEnv(environ []string, set map[string]string) []string {
	same := func(a, b string) bool {
		if runtime.GOOS == "windows" {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	out := make([]string, 0, len(environ)+len(set))
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		if ServiceToken(name) {
			continue
		}
		replaced := false
		for key := range set {
			replaced = replaced || same(name, key)
		}
		if !replaced {
			out = append(out, entry)
		}
	}
	for key, value := range set {
		out = append(out, key+"="+value)
	}
	return out
}
