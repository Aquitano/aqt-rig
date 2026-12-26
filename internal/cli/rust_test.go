package cli_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aymanbagabas/go-udiff"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/values"
)

// rustCLI names the Rust program that runs each command line of these tests once more, on what the
// folders of the test held before. cargo test sets it, and a plain go test compares nothing. rustRuns
// is the file that gets a line for each run: what was compared, or why it was not.
var (
	rustCLI  = os.Getenv("AQT_RIG_RUST_CLI")
	rustRuns = os.Getenv("AQT_RIG_RUST_CLI_RUNS")
)

// testFolder is where go test starts the tests.
var testFolder, _ = os.Getwd()

type rustInput struct {
	Args        []string             `json:"args"`
	Version     string               `json:"version"`
	Home        string               `json:"home"`
	Dir         string               `json:"dir"`
	Hostname    string               `json:"hostname"`
	Env         map[string]string    `json:"env"`
	Terminal    bool                 `json:"terminal"`
	Color       bool                 `json:"color"`
	Now         string               `json:"now"`
	Executable  string               `json:"executable"`
	Mapper      string               `json:"mapper"`
	UID         int                  `json:"uid"`
	Linger      string               `json:"linger"`
	HasPrograms bool                 `json:"has_programs"`
	Interrupted bool                 `json:"interrupted"`
	Server      string               `json:"server"`
	Root        []byte               `json:"root"`
	Downloads   map[string]rustAsset `json:"downloads"`
	Stdin       []byte               `json:"stdin"`
}

type rustAsset struct {
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	Program string `json:"program"`
	Packing string `json:"packing"`
}

type rustResult struct {
	Exit   int    `json:"exit"`
	Stdout []byte `json:"stdout"`
	Stderr []byte `json:"stderr"`
}

// script is what the machine of a test answered the Go command, for the Rust one to get the same.
type script struct {
	mu sync.Mutex
	// folders hold what a program of the test may write.
	folders  []string
	picks    []cli.Pick
	programs []programRun
	answers  []answer
	requests []exchange
	handed   []handover
}

type programRun struct {
	line   string
	stdout []byte
	err    error
	// made are the programs that this one installed.
	made []string
	used bool
}

type answer struct {
	question string
	text     *string
}

type exchange struct {
	asked, body string
	code        int
	header      http.Header
	answer      []byte
	err         error
	used        bool
}

type handover struct {
	line string
	code int
	err  error
}

// runBoth runs the command line with Go and then with Rust, and compares both. It leaves what Go did.
func (f *fixture) runBoth(ctx context.Context, args []string, sys cli.System) int {
	f.t.Helper()
	if why := f.notComparable(sys); why != "" {
		note("not compared: " + why)
		return cli.Run(ctx, args, sys)
	}
	fixedDates()
	wasInterrupted := ctx.Err() != nil
	now := sys.Now()
	sys.Now = func() time.Time { return now }
	s := &script{folders: f.folders()}
	in := f.rustInput(args, sys, now)
	in.Interrupted = wasInterrupted
	s.record(&sys)
	var stdout, stderr bytes.Buffer
	sys.Stdout, sys.Stderr = tee(sys.Stdout, sys.Stderr, &stdout, &stderr)

	folders := s.folders
	// Beside the folders of the test, a run would copy the copies of the one before it.
	aside, err := os.MkdirTemp("", "aqt-rig-twin-")
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() {
		if err := os.RemoveAll(aside); err != nil {
			f.t.Errorf("remove the comparison copy: %v", err)
		}
	}()
	before, after := filepath.Join(aside, "before"), filepath.Join(aside, "after")
	for i, folder := range folders {
		mirror(f.t, folder, filepath.Join(before, strconv.Itoa(i)))
	}
	code := cli.Run(ctx, args, sys)
	if len(cli.Picked) > 0 {
		s.picks, cli.Picked = cli.Picked, nil
	}
	if ctx.Err() != nil && !wasInterrupted {
		note("not compared: interrupted while it ran")
		return code
	}
	goes := map[string]string{}
	for i, folder := range folders {
		maps.Copy(goes, f.shot(folder))
		mirror(f.t, folder, filepath.Join(after, strconv.Itoa(i)))
		mirror(f.t, filepath.Join(before, strconv.Itoa(i)), folder)
	}
	defer func() {
		for i, folder := range folders {
			mirror(f.t, filepath.Join(after, strconv.Itoa(i)), folder)
			refreshIndexes(folder)
		}
	}()
	for path := range goes {
		if _, err := os.Stat(path); err != nil && filepath.Base(path) == "job-id" {
			note("not compared: the first timer of another home gets a random name")
			return code
		}
	}
	rust, problems := s.runRust(f.t, in)
	if notRun := []byte("rig.ts: not run, since rig.yaml has a problem"); bytes.Contains(rust.Stdout, notRun) && !bytes.Contains(stdout.Bytes(), notRun) {
		note("not compared: the test gives Go the plan of a rig.ts that Go would not run")
		return code
	}
	if noShell := []byte("bash is required to run install steps"); bytes.Contains(rust.Stdout, noShell) && !bytes.Contains(stdout.Bytes(), noShell) {
		note("not compared: the test gives Go one PATH for git and another for steps")
		return code
	}
	if bytes.Contains(stderr.Bytes(), []byte("this build cannot run other programs")) {
		note("not compared: the test gives Go no way to run programs, which the program always has")
		return code
	}
	name := commandName(args)
	note("compared: " + name)
	if slices.Contains(args, "--json") {
		note("json: " + name)
	}
	left := map[string]string{}
	for _, folder := range folders {
		maps.Copy(left, f.shot(folder))
	}
	if rust.Exit != code {
		problems = append(problems, fmt.Sprintf("exit code %d, and Go %d", rust.Exit, code))
	}
	for what, pair := range map[string][2]string{
		"standard output": {stdout.String(), string(rust.Stdout)},
		"standard error":  {stderr.String(), string(rust.Stderr)},
	} {
		goes, rust := pair[0], pair[1]
		if name == "diff" {
			goes, rust = withheld(goes, rust)
		}
		if goes, rust = plainOutput(goes), plainOutput(rust); goes != rust {
			problems = append(problems, what+":\n"+udiff.Unified("Go", "Rust", goes, rust))
		}
	}
	if diff := differences(goes, left); diff != "" {
		problems = append(problems, "what is on disk after Go and after Rust:\n"+diff)
	}
	if len(problems) > 0 {
		f.t.Errorf("the Rust aqt-rig %s differs:\n%s", strings.Join(args, " "), strings.Join(problems, "\n"))
	}
	return code
}

// runHook runs the command of a git hook with Go and then with Rust, which change nothing on disk, on
// the same standard input. Git started this process, so no test hears of a difference: it goes into the
// file of runs, which fails cargo test.
func runHook(args []string, sys cli.System) int {
	if rustCLI == "" {
		return cli.Run(context.Background(), args, sys)
	}
	stdin, err := io.ReadAll(sys.Stdin)
	if err != nil {
		note("differs: " + err.Error())
		return 1
	}
	var stdout, stderr bytes.Buffer
	out, errs := sys.Stdout, sys.Stderr
	sys.Stdin = bytes.NewReader(stdin)
	sys.Stdout, sys.Stderr = tee(out, errs, &stdout, &stderr)
	code := cli.Run(context.Background(), args, sys)

	in := rustInput{
		Mapper: rustCLI, Args: args, Version: sys.Version, Home: sys.Home, Dir: sys.Dir, Hostname: sys.Hostname, Now: time.Now().Format(time.RFC3339Nano),
		Executable: sys.Executable, UID: max(sys.UID, 0), Linger: sys.LingerDir, Server: "127.0.0.1:1", Root: []byte{}, Env: map[string]string{}, Downloads: map[string]rustAsset{}, Stdin: stdin,
	}
	for _, entry := range sys.Environ {
		if name, value, _ := strings.Cut(entry, "="); !strings.HasPrefix(name, "AQT_RIG_") {
			in.Env[name] = value
		}
	}
	asked, err := json.Marshal(in)
	if err != nil {
		note("differs: " + err.Error())
		return code
	}
	cmd := exec.Command(rustCLI)
	cmd.Env = append(os.Environ(), "AQT_RIG_CLI_ONCE=1")
	cmd.Stdin = bytes.NewReader(append(asked, '\n'))
	printed, err := cmd.Output()
	var event struct{ Done *rustResult }
	if err != nil || json.Unmarshal(printed, &event) != nil || event.Done == nil {
		note(fmt.Sprintf("differs: hook: %v: %q", err, printed))
		return code
	}
	goes := fmt.Sprintf("%d\n%s\n%s", code, plainOutput(stdout.String()), plainOutput(stderr.String()))
	rust := fmt.Sprintf("%d\n%s\n%s", event.Done.Exit, plainOutput(string(event.Done.Stdout)), plainOutput(string(event.Done.Stderr)))
	note("compared: " + commandName(args))
	if goes != rust {
		note(fmt.Sprintf("differs: %s: %q", strings.Join(args, " "), udiff.Unified("Go", "Rust", goes, rust)))
	}
	return code
}

// notComparable says why a run cannot be made twice, or "".
func (f *fixture) notComparable(sys cli.System) string {
	if f.once != "" {
		return f.once
	}
	if _, isFile := sys.Stdout.(*os.File); isFile {
		return "the test gives the steps a file to write to"
	}
	if data, err := os.ReadFile(filepath.Join(f.repo, "machines.yaml")); err == nil && bytes.Contains(data, []byte("\n*")) {
		return "the YAML library of Rust reads no alias as a key"
	}
	if _, err := exec.LookPath("git"); err != nil && f.env["PATH"] != os.Getenv("PATH") {
		return "the test gives Go one PATH for git and another for steps"
	}
	return ""
}

func note(line string) {
	file, err := os.OpenFile(rustRuns, os.O_APPEND|os.O_WRONLY, 0)
	if err == nil {
		_, _ = file.WriteString(line + "\n")
		_ = file.Close()
	}
}

func commandName(args []string) string {
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "--repo" || arg == "--home":
			i++
		case !strings.HasPrefix(arg, "-"):
			return arg
		}
	}
	return "no command"
}

// fixedDates makes git give two equal commits one hash.
var fixedDates = sync.OnceFunc(func() {
	for _, name := range []string{"GIT_AUTHOR_DATE", "GIT_COMMITTER_DATE"} {
		_ = os.Setenv(name, "2026-01-02T03:04:05Z")
	}
})

// Only mirror this test's TempDir root. Inferring it from a path outside the test
// could make the restore remove unrelated files.
func (f *fixture) folders() []string {
	f.t.Helper()
	root := filepath.Dir(f.t.TempDir())
	for _, folder := range []string{f.home, f.repo, f.dir} {
		if folder == "" {
			continue
		}
		below, err := filepath.Rel(root, folder)
		if err != nil || below == "." || !filepath.IsLocal(below) {
			f.t.Fatalf("cannot mirror %s outside the test folder %s", folder, root)
		}
	}
	return []string{root}
}

func (f *fixture) rustInput(args []string, sys cli.System, now time.Time) rustInput {
	in := rustInput{
		Mapper: rustCLI,
		Args:   append([]string{}, args...), Version: sys.Version, Home: sys.Home, Dir: sys.Dir, Hostname: sys.Hostname, Terminal: sys.Terminal, Color: sys.Color,
		Now: now.Format(time.RFC3339Nano), Executable: sys.Executable, UID: sys.UID, Linger: sys.LingerDir,
		HasPrograms: sys.Runner != nil, Env: map[string]string{}, Downloads: map[string]rustAsset{}, Stdin: []byte{},
	}
	for _, entry := range sys.Environ {
		name, value, _ := strings.Cut(entry, "=")
		in.Env[name] = value
	}
	// Go resolves a path of the command line from the folder a test changed to, and Rust from this one.
	if now, err := os.Getwd(); err == nil && now != testFolder {
		in.Dir = now
	}
	// Go reads these only from Getenv, where a test sets what it wants.
	for name := range in.Env {
		if (strings.HasPrefix(name, "AQT_RIG_") || slices.Contains([]string{"LOGNAME", "LNAME", "USERNAME", "NO_COLOR", "MISE_DATA_DIR", "XDG_DATA_HOME", "LOCALAPPDATA"}, name)) && sys.Getenv(name) == "" {
			delete(in.Env, name)
		}
	}
	for name, value := range f.env {
		// Windows starts a process with Path, which is the PATH a test sets.
		maps.DeleteFunc(in.Env, func(other, _ string) bool { return runtime.GOOS == "windows" && strings.EqualFold(other, name) })
		in.Env[name] = value
	}
	toolNames := map[secrets.Tool]string{secrets.Varlock: "varlock", secrets.TypeScript: "typescript", secrets.Node: "node"}
	packings := map[secrets.Packing]string{secrets.TarGz: "tar-gz", secrets.Zip: "zip"}
	for tool, asset := range sys.Downloads {
		in.Downloads[toolNames[tool]] = rustAsset{asset.URL, asset.SHA256, asset.Size, asset.Program, packings[asset.Packing]}
	}
	return in
}

type teeWriter struct {
	to   io.Writer
	kept *bytes.Buffer
	mu   *sync.Mutex
}

func (w teeWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.kept.Write(p)
	return w.to.Write(p)
}

func tee(stdout, stderr io.Writer, out, err *bytes.Buffer) (io.Writer, io.Writer) {
	mu := &sync.Mutex{}
	return teeWriter{stdout, out, mu}, teeWriter{stderr, err, mu}
}

type recordedPrompter struct {
	values.Prompter

	s *script
}

func (p recordedPrompter) keep(question, text string, err error) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	a := answer{question: question}
	if err == nil {
		a.text = &text
	}
	p.s.answers = append(p.s.answers, a)
}

func (p recordedPrompter) ReadLine(ctx context.Context, prompt string) (string, error) {
	text, err := p.Prompter.ReadLine(ctx, prompt)
	p.keep(prompt, text, err)
	return text, err
}

func (p recordedPrompter) ReadSecret(ctx context.Context, prompt string) (string, error) {
	text, err := p.Prompter.ReadSecret(ctx, prompt)
	p.keep(prompt, text, err)
	return text, err
}

func (p recordedPrompter) Confirm(ctx context.Context, question string) (bool, error) {
	yes, err := p.Prompter.Confirm(ctx, question)
	p.keep(question, map[bool]string{true: "y", false: "n"}[yes], err)
	return yes, err
}

type recordedTransport struct {
	http.RoundTripper

	s *script
}

func (r recordedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	e := exchange{asked: asked(req.Method, req.URL.String(), req.Header)}
	if req.Body != nil {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		_ = req.Body.Close()
		e.body, req.Body = string(body), io.NopCloser(bytes.NewReader(body))
	}
	answer, err := r.RoundTripper.RoundTrip(req)
	if e.err = err; err == nil {
		if e.answer, err = io.ReadAll(answer.Body); err != nil {
			return nil, err
		}
		_ = answer.Body.Close()
		e.code, e.header, answer.Body = answer.StatusCode, answer.Header, io.NopCloser(bytes.NewReader(e.answer))
	}
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	r.s.requests = append(r.s.requests, e)
	return answer, e.err
}

// asked is a request with the headers a server could act on.
func asked(method, url string, header http.Header) string {
	parts := []string{method, url}
	for _, name := range []string{"Authorization", "Content-Type", "X-Aqt-Rig-Event", "X-Aqt-Rig-Source"} {
		if value := header.Get(name); value != "" {
			parts = append(parts, name+"="+value)
		}
	}
	return strings.Join(parts, " ")
}

func (s *script) record(sys *cli.System) {
	if sys.Prompter != nil {
		sys.Prompter = recordedPrompter{sys.Prompter, s}
	}
	if runner := sys.Runner; runner != nil {
		sys.Runner = func(home string) command.Runner {
			run := runner(home)
			return func(ctx context.Context, name string, args ...string) ([]byte, error) {
				installs := slices.Contains(args, "install")
				var before []string
				if installs {
					before = programsIn(s.folders)
				}
				out, err := run(ctx, name, args...)
				ran := programRun{line: strings.Join(append([]string{name}, args...), " "), stdout: out, err: err}
				if installs {
					ran.made = slices.DeleteFunc(programsIn(s.folders), func(path string) bool { return slices.Contains(before, path) })
				}
				s.mu.Lock()
				defer s.mu.Unlock()
				s.programs = append(s.programs, ran)
				return out, err
			}
		}
	}
	if sys.HTTP != nil {
		client := *sys.HTTP
		transport := client.Transport
		if transport == nil {
			transport = http.DefaultTransport
		}
		client.Transport = recordedTransport{transport, s}
		sys.HTTP = &client
	}
	if hand := sys.HandOver; hand != nil {
		sys.HandOver = func(ctx context.Context, binary string, args []string) (int, error) {
			code, err := hand(ctx, binary, args)
			s.handed = append(s.handed, handover{strings.Join(append([]string{binary}, args...), " "), code, err})
			return code, err
		}
	}
}

// programsIn are the files that stand for a release of aqt-rig in the folders of a test.
func programsIn(folders []string) []string {
	var found []string
	for _, folder := range folders {
		_ = filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && d.Name() == "aqt-rig" {
				found = append(found, path)
			}
			return nil
		})
	}
	return found
}

// runRust runs the Rust program and answers it as Go was answered.
func (s *script) runRust(t *testing.T, in rustInput) (result rustResult, problems []string) {
	t.Helper()
	differs := func(format string, args ...any) {
		s.mu.Lock()
		defer s.mu.Unlock()
		problems = append(problems, fmt.Sprintf(format, args...))
	}
	server, root, stop := s.serve(t, differs)
	defer stop()
	in.Server, in.Root = server, root
	cmd := exec.Command(rustCLI)
	cmd.Env = append(os.Environ(), "AQT_RIG_CLI_ONCE=1")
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
	asks, hands, picks, done := 0, 0, 0, false
	for events := bufio.NewReader(stdout); ; {
		data, err := events.ReadBytes('\n')
		if err != nil {
			break
		}
		var event struct {
			Run  *string
			Ask  *string
			Hand *string
			Pick []string
			Done *rustResult
		}
		if err := json.Unmarshal(data, &event); err != nil {
			t.Fatalf("%v: %s", err, data)
		}
		var reply any
		switch {
		case event.Run != nil:
			reply = s.programReply(*event.Run, differs)
		case event.Ask != nil && picks < len(s.picks) && slices.Equal(s.picks[picks].Offered, []string{*event.Ask}):
			// A form of Go asks for a yes too.
			reply = map[string]any{"text": s.picks[picks].Answer}
			picks++
		case event.Ask != nil:
			var text *string
			if asks < len(s.answers) {
				text = s.answers[asks].text
				if want := s.answers[asks].question; want != *event.Ask {
					differs("Rust asked %q, and Go %q", *event.Ask, want)
				}
			} else {
				differs("Rust asked %q, and Go nothing", *event.Ask)
			}
			asks++
			reply = map[string]any{"text": text}
		case event.Pick != nil:
			var text *string
			if picks < len(s.picks) && slices.Equal(s.picks[picks].Offered, event.Pick) {
				text = &s.picks[picks].Answer
			} else {
				differs("Rust offered %q, and Go %v", event.Pick, s.picks)
			}
			picks++
			reply = map[string]any{"text": text}
		case event.Hand != nil:
			answer := map[string]any{"code": 0}
			if hands < len(s.handed) {
				answer["code"] = s.handed[hands].code
				if err := s.handed[hands].err; err != nil {
					answer["error"] = err.Error()
				}
			}
			if hands >= len(s.handed) || s.handed[hands].line != *event.Hand {
				differs("Rust handed over to %q, and Go %v", *event.Hand, s.handed)
			}
			hands++
			reply = answer
		case event.Done != nil:
			result, done = *event.Done, true
			continue
		}
		if err := say.Encode(reply); err != nil {
			t.Fatal(err)
		}
	}
	if err := cmd.Wait(); err != nil || !done {
		t.Fatalf("the Rust aqt-rig %v: %v: %s", in.Args, err, stderr.String())
	}
	if asks < len(s.answers) {
		differs("Rust asked %d questions, and Go %d", asks, len(s.answers))
	}
	if picks < len(s.picks) {
		differs("Rust showed %d menus, and Go %d", picks, len(s.picks))
	}
	if hands < len(s.handed) {
		differs("Rust handed over %d times, and Go %d", hands, len(s.handed))
	}
	for _, run := range s.programs {
		if !run.used && changes(run.line) {
			differs("Go ran %q, and Rust did not", run.line)
		}
	}
	for _, e := range s.requests {
		if !e.used {
			differs("Go asked %q, and Rust did not", e.asked)
		}
	}
	return result, problems
}

// changes says whether a program changes the machine, so both have to run it as often.
func changes(line string) bool {
	words := strings.Fields(line)
	return containsAny(words, loads) || containsAny(words, unloads) || containsAny(words, []string{"upgrade", "install", "use", "daemon-reload"})
}

func (s *script) programReply(line string, differs func(string, ...any)) map[string]any {
	s.mu.Lock()
	found := slices.IndexFunc(s.programs, func(run programRun) bool { return run.line == line && !run.used })
	if found < 0 && !changes(line) {
		for i, run := range s.programs {
			if run.line == line {
				found = i
			}
		}
	}
	if found < 0 {
		s.mu.Unlock()
		differs("Rust ran %q, and Go did not", line)
		return map[string]any{"code": 1, "stderr": "not in the script"}
	}
	s.programs[found].used = true
	run := s.programs[found]
	s.mu.Unlock()
	for _, path := range run.made {
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, nil, 0o755)); err != nil {
			differs("%v", err)
		}
	}
	reply := map[string]any{"code": 0, "stdout": string(run.stdout)}
	var failed *command.Error
	switch {
	case errors.Is(run.err, command.ErrNotFound):
		reply["not_found"] = true
	case errors.As(run.err, &failed):
		reply["code"], reply["stderr"] = failed.Code, failed.Stderr
	case run.err != nil:
		reply["code"], reply["stderr"] = 1, run.err.Error()
	}
	return reply
}

// serve answers the requests of the Rust program as the servers of the test answered Go, over HTTP and
// over HTTPS with a certificate of root for any name.
func (s *script) serve(t *testing.T, differs func(string, ...any)) (address string, root []byte, stop func()) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	authority := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "aqt-rig test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	if root, err = x509.CreateCertificate(rand.Reader, authority, authority, &key.PublicKey, key); err != nil {
		t.Fatal(err)
	}
	certificate := func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		leaf := &x509.Certificate{
			SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "server"}, NotBefore: authority.NotBefore, NotAfter: authority.NotAfter,
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		}
		if hello.ServerName != "" {
			leaf.DNSNames = []string{hello.ServerName}
		}
		der, err := x509.CreateCertificate(rand.Reader, leaf, authority, &key.PublicKey, key)
		return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, err
	}
	plain, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme := map[bool]string{true: "https", false: "http"}[r.TLS != nil]
		s.answer(w, r, asked(r.Method, scheme+"://"+r.Host+r.URL.String(), r.Header), differs)
	})}
	go func() { _ = server.Serve(eitherListener{plain, &tls.Config{GetCertificate: certificate}}) }()
	return plain.Addr().String(), root, func() { _ = server.Close() }
}

func (s *script) answer(w http.ResponseWriter, r *http.Request, line string, differs func(string, ...any)) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	found := slices.IndexFunc(s.requests, func(e exchange) bool { return e.asked == line && !e.used })
	if found < 0 {
		s.mu.Unlock()
		differs("Rust asked %q, and Go did not", line)
		w.WriteHeader(http.StatusTeapot)
		return
	}
	s.requests[found].used = true
	e := s.requests[found]
	s.mu.Unlock()
	if goes, rust := plainOutput(e.body), plainOutput(string(body)); goes != rust {
		differs("%s has in Go the body\n%s\nand in Rust\n%s", line, goes, rust)
	}
	if e.err != nil {
		panic(http.ErrAbortHandler)
	}
	for name, values := range e.header {
		w.Header()[name] = values
	}
	w.WriteHeader(e.code)
	_, _ = w.Write(e.answer)
}

// eitherListener speaks TLS with a client that starts with it, and plain HTTP with any other.
type eitherListener struct {
	net.Listener

	config *tls.Config
}

type peekedConn struct {
	net.Conn

	from io.Reader
}

func (c peekedConn) Read(p []byte) (int, error) { return c.from.Read(p) }

func (l eitherListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	first := make([]byte, 1)
	if _, err := io.ReadFull(conn, first); err != nil {
		return conn, nil //nolint:nilerr // The server finds the connection closed.
	}
	peeked := peekedConn{conn, io.MultiReader(bytes.NewReader(first), conn)}
	if first[0] == 0x16 {
		return tls.Server(peeked, l.config), nil
	}
	return peeked, nil
}

// worded are the texts that each program words by itself or that differ between two equal runs, with how
// the comparison reads them.
var worded = []struct {
	from *regexp.Regexp
	to   string
}{
	{regexp.MustCompile(`interrupted: context canceled`), "interrupted"},
	{regexp.MustCompile(`"duration_ms": \d+`), `"duration_ms": 0`},
	{regexp.MustCompile(`git ([a-z-]+)[^\n"]*?: (?:exit status \d+: )?(?:Cloning into '[^']*'\.\.\.\n +)?fatal: `), "git $1: fatal: "},
	{regexp.MustCompile(`: git rev-parse -q --verify --end-of-options \S+: exit status 1`), ""},
	{regexp.MustCompile(`(?:mkdir )?(\S+): (?:not a directory|File exists \(os error 17\)|Cannot create a file when that file already exists\. \(os error 183\))`), "$1: no folder"},
	{regexp.MustCompile(`mkdir (\S+): The system cannot find the path specified\.`), "$1: no folder"},
	// Go counts the bytes of a command and pads by characters.
	{regexp.MustCompile(` {2,}(shows what|sets this machine) `), "  $1 "},
	{regexp.MustCompile(`(?:open \S+: n|N)o such file or directory(?: \(os error 2\))?|(?:open \S+: )?The system cannot find the (?:file|path) specified\.(?: \(os error \d\))?`), "missing"},
	{regexp.MustCompile(`unexpected end of JSON input|EOF while parsing an? [a-z]+ at line \d+ column \d+`), "cut off"},
	{regexp.MustCompile(`state\.json (?:is damaged: |does not parse \()([^;)\n]*)\)?; `), "state.json is damaged: $1; "},
	{regexp.MustCompile(`: parse (json|toml): .*`), ": parse $1: why"},
	{regexp.MustCompile(`(machine|rig)\.yaml:\d+: (?:did not find expected (?:node content|',' or '\]')|unclosed bracket '\[')`), "$1.yaml: no YAML"},
	{regexp.MustCompile(`: RIG1: (?:parse )?toml: .*`), ": RIG1: no TOML"},
	{regexp.MustCompile(`"error": "read the state: `), `"error": "`},
	{regexp.MustCompile(`not a git repository \(or any of the parent directories\)[^"\n]*`), "not a git repository"},
	// A copy of the extensions has random letters in its name, and Rust keeps it for the next commit
	// when that has the same extensions.
	{regexp.MustCompile(`(extensions/|"folder": ")[0-9a-f]{40}-\w+`), "${1}copy"},
	// A Go test that ran rig.ts before does not list it as not run next to a broken rig.yaml.
	{regexp.MustCompile(`(rig\.yaml:[^\n"]*) \(and 1 more; aqt-rig validate lists them\)`), "$1"},
	// Each clone gets a folder with random letters in its name, and git says where it clones into.
	{regexp.MustCompile(`\.aqt-rig-clone-\w+`), ".aqt-rig-clone"},
	{regexp.MustCompile(`failed: check: `), "failed: "},
	{regexp.MustCompile(`read the report token: \S+: missing`), "read the report token: missing"},
	{regexp.MustCompile(`((?:systemctl|launchctl|schtasks) [^\n"]*): (?:executable file not found in (?:\$PATH|%PATH%)|(?:systemctl|launchctl|schtasks) is not on the tool path)`), "$1: not found"},
	{regexp.MustCompile(`read mise ls: [^\n"]*`), "read mise ls: no JSON"},
	{regexp.MustCompile(`not on the tool path: executable file not found in (?:\$PATH|%PATH%)`), "not on the tool path"},
	{regexp.MustCompile(`--version: (?:fork/exec \S+: |start it: )(?:exec format error|Exec format error \(os error 8\)|This version of %1 is not compatible .*)`), "--version: no program"},
	{regexp.MustCompile(`download(?:: Get "\S+"| \S+): refusing a redirect to .*`), "download: refusing a redirect"},
	{regexp.MustCompile(`download(?:: Get "([^"]+)"| (\S+)): (?:dial tcp: .*|no route to host|io: Peer disconnected)`), "download $1$2: no answer"},
	// The engines count columns otherwise and word their own errors.
	{regexp.MustCompile(`%20`), " "},
	{regexp.MustCompile(`((?:Error|TypeError): .*\.ts:\d+):\d+`), "$1"},
	{regexp.MustCompile(`TypeError: (?:Object has no member '\w+'|not a function)`), "TypeError: no function"},
	{regexp.MustCompile(`[Cc]annot read property 'y' of (?:undefined|null)`), "cannot read property 'y'"},
	{regexp.MustCompile(`(could not run rig\.ts:(?:\n|\\n)[^\n:]+\.ts:\d+):\d+: [^\n]*`), "$1: no TypeScript"},
	// Rust links the modules before it runs one.
	{regexp.MustCompile(`modules/base\.ts:1: (does not build: could not run rig\.ts:\n)Error: not yet at modules/base\.ts:1|rig\.ts:2: (does not build: could not run rig\.ts:\n)SyntaxError: The requested module .*`), "$1$2 no export"},
	{regexp.MustCompile(`(does not build: could not run rig\.ts:\n)(?:Error: not yet at mods/a\.ts:1|SyntaxError: The requested module .*)`), "$1 no export"},
	{regexp.MustCompile(`put back (?:open|1 key), which changed outside aqt-rig; stopped managing (?:token|1 key),`), "put back a key; stopped managing another,"},
	// A file with a secret in it is told without the names of its keys, which Go shows.
	{regexp.MustCompile(`keeps the file's own (?:color, token|2 keys)`), "keeps the file's own keys"},
	{regexp.MustCompile(`"path": "token",\s*"segments": \[\s*"token"\s*\],`), `"path": "",
            "withheld": true,`},
	{regexp.MustCompile(`"exec":\["[^"]*"`), `"exec":["aqt-rig"`},
	// Go has no resume, and takes the marker of a rollback for one whatever it holds.
	{regexp.MustCompile(`a rollback hold stops this run; end it with aqt-rig resume in the release that rolled back, since this one has no resume|a rollback holds this machine at \w+; run aqt-rig resume first|a rollback may hold this machine, since [^\n]*?; aqt-rig resume says what to do`), "held"},
	// Only Rust has these commands.
	{regexp.MustCompile(`(?:\n|\\n)  (?:history|resume|revision|rollback) [^\n"\\]*`), ""},
}

var (
	namedLeaf    = regexp.MustCompile(`(?m)^  [^:\n]+: the profile wants .*?, the file holds .*?; `)
	withheldLeaf = "  a key: the profile wants a value not shown, the file holds a value not shown; "
)

// withheld takes from what diff printed in Go the names and values of the keys that Rust withholds,
// which are those of every file with a secret in it.
func withheld(goes, rust string) (string, string) {
	lines, rustLines := strings.SplitAfter(goes, "\n"), strings.SplitAfter(rust, "\n")
	for i := range min(len(lines), len(rustLines)) {
		if strings.HasPrefix(rustLines[i], withheldLeaf) {
			lines[i] = namedLeaf.ReplaceAllLiteralString(lines[i], withheldLeaf)
		}
	}
	goes = strings.Join(lines, "")
	type document struct {
		Result struct {
			Files []struct {
				Leaves []map[string]any
			}
		}
	}
	var here, there document
	var whole, wholeRust map[string]any
	if !strings.Contains(rust, `"withheld": true`) || json.Unmarshal([]byte(goes), &here) != nil || json.Unmarshal([]byte(rust), &there) != nil ||
		json.Unmarshal([]byte(goes), &whole) != nil || json.Unmarshal([]byte(rust), &wholeRust) != nil || len(here.Result.Files) != len(there.Result.Files) {
		return goes, rust
	}
	for i, file := range here.Result.Files {
		for j, leaf := range file.Leaves {
			if theirs := there.Result.Files[i].Leaves; j < len(theirs) && theirs[j]["withheld"] == true {
				delete(leaf, "segments")
				leaf["path"], leaf["withheld"], leaf["want"], leaf["holds"], leaf["hidden"] = "", true, nil, nil, true
			}
		}
		if file.Leaves != nil {
			whole["result"].(map[string]any)["files"].([]any)[i].(map[string]any)["leaves"] = file.Leaves
		}
	}
	one, _ := json.MarshalIndent(whole, "", "  ")
	other, _ := json.MarshalIndent(wholeRust, "", "  ")
	return string(one), string(other)
}

func plainOutput(text string) string {
	for _, w := range worded {
		text = w.from.ReplaceAllString(text, w.to)
	}
	return text
}

func differences(goes, rust map[string]string) string {
	var out strings.Builder
	names := slices.Collect(maps.Keys(goes))
	for name := range rust {
		if _, ok := goes[name]; !ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		if filepath.Base(name) == "ran" {
			// The list of the programs a test's own git started, of which Rust may need fewer.
			continue
		}
		if goes[name] != rust[name] {
			out.WriteString(name + ":\n" + udiff.Unified("Go", "Rust", goes[name]+"\n", rust[name]+"\n"))
		}
	}
	return out.String()
}

// shot is every file, link and folder below root with its mode and content, and the history, the
// changes and the hooks of each repository in place of git's own files.
func (f *fixture) shot(root string) map[string]string {
	f.t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := info.Mode().String()
		if info.Mode().IsRegular() && strings.Contains(filepath.ToSlash(path), "/lib/") {
			// An update of a module gives a file a new mode in Go, and Rust keeps the one it has.
			mode = "a file"
		}
		switch {
		case d.IsDir() && isGit(path):
			found[path] = history(path)
			hook, err := os.ReadFile(filepath.Join(path, "hooks", "pre-push"))
			if err == nil {
				found[path+"/hooks/pre-push"] = string(hook)
			}
			return fs.SkipDir
		case d.IsDir() && (d.Name() == "runs" || d.Name() == "revisions") && filepath.Base(filepath.Dir(path)) == "aqt-rig":
			// The journal of runs and what each applied, which only Rust keeps.
			return fs.SkipDir
		case d.IsDir():
			found[plainOutput(path)] = mode
		case links.IsLink(info):
			target, err := os.Readlink(path)
			found[path] = "link to " + target
			return err
		default:
			data, err := readFile(path)
			if err != nil {
				return err
			}
			found[plainOutput(path)] = mode + " " + plainFile(d.Name(), data)
		}
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return found
}

// refreshIndexes tells git of the files that were put back, so its next status rewrites no index.
func refreshIndexes(root string) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Name() == ".git" {
			_ = unwatched("-C", filepath.Dir(path), "update-index", "-q", "--refresh").Run()
			return fs.SkipDir
		}
		return nil
	})
}

// unwatched is git without the programs a test's repository names and without a fetch.
func unwatched(args ...string) *exec.Cmd {
	cmd := exec.Command("git", append([]string{"-c", "core.fsmonitor=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0")
	return cmd
}

func isGit(path string) bool {
	_, objects := os.Stat(filepath.Join(path, "objects"))
	_, head := os.Stat(filepath.Join(path, "HEAD"))
	return objects == nil && head == nil
}

func history(dir string) string {
	var out strings.Builder
	for _, args := range [][]string{{"for-each-ref"}, {"log", "--all", "--topo-order", "--format=%H %P %T %an %s"}, {"status", "--porcelain", "-uall"}, {"config", "--local", "--list"}} {
		cmd := unwatched(append([]string{"--git-dir", dir}, args...)...)
		if filepath.Base(dir) == ".git" {
			cmd = unwatched(append([]string{"-C", filepath.Dir(dir)}, args...)...)
		}
		data, _ := cmd.Output()
		out.Write(data)
	}
	return out.String()
}

// plainFile leaves out of the state what differs between two equal runs.
func plainFile(name string, data []byte) string {
	var state map[string]any
	if name != "state.json" || json.Unmarshal(data, &state) != nil {
		return plainOutput(string(data))
	}
	data, _ = json.MarshalIndent(plainValue(state), "", " ")
	return plainOutput(string(data))
}

func plainValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		for name, inner := range value {
			inner = plainValue(inner)
			if list, isList := inner.([]any); inner == nil || isList && len(list) == 0 {
				delete(value, name)
				continue
			}
			value[name] = inner
		}
	case []any:
		for i := range value {
			value[i] = plainValue(value[i])
		}
	}
	return value
}

// mirror makes to hold what from holds, with modes, links and times. A file that is the same stays
// where it is, since someone may hold a lock on it.
func mirror(t *testing.T, from, to string) {
	t.Helper()
	if err := mirrored(from, to); err != nil {
		t.Fatalf("copy %s: %v", from, err)
	}
}

func mirrored(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	old, err := os.Lstat(to)
	isThere := err == nil
	if isThere && old.Mode().Type() != info.Mode().Type() {
		if err := os.RemoveAll(to); err != nil {
			return err
		}
		isThere = false
	}
	switch {
	case links.IsLink(info):
		target, err := os.Readlink(from)
		if err != nil {
			return err
		}
		if now, err := os.Readlink(to); err == nil && now == target {
			return nil
		}
		if isThere {
			if err := os.Remove(to); err != nil {
				return err
			}
		}
		return os.Symlink(target, to)
	case info.IsDir():
		if !isThere {
			if err := os.MkdirAll(to, 0o700); err != nil {
				return err
			}
		}
		if err := mirrorEntries(from, to); err != nil {
			return err
		}
	case !info.Mode().IsRegular():
		return nil
	case isThere && filepath.Ext(from) == ".lock":
		return nil
	case isThere && old.Size() == info.Size() && old.ModTime().Equal(info.ModTime()) && sameContent(from, to):
	default:
		data, err := readFile(from)
		if err != nil {
			return err
		}
		if isThere {
			if err := os.Remove(to); err != nil {
				return err
			}
		}
		if err := os.WriteFile(to, data, 0o600); err != nil {
			return err
		}
	}
	// A change of the same mode or time is one more that git's index would not know.
	if now, err := os.Lstat(to); err == nil && now.Mode() == info.Mode() && now.ModTime().Equal(info.ModTime()) {
		return nil
	}
	if err := os.Chmod(to, info.Mode().Perm()); err != nil {
		return err
	}
	return os.Chtimes(to, info.ModTime(), info.ModTime())
}

// readFile takes a lock file for empty that Windows does not let it read, since someone holds it.
func readFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil && runtime.GOOS == "windows" && filepath.Ext(path) == ".lock" {
		return nil, nil
	}
	return data, err
}

func mirrorEntries(from, to string) error {
	names := map[string]bool{}
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		names[entry.Name()] = true
		if err := mirrored(filepath.Join(from, entry.Name()), filepath.Join(to, entry.Name())); err != nil {
			return err
		}
	}
	there, err := os.ReadDir(to)
	if err != nil {
		return err
	}
	for _, entry := range there {
		if names[entry.Name()] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(to, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func sameContent(a, b string) bool {
	one, err := os.ReadFile(a)
	if err != nil {
		return false
	}
	other, err := os.ReadFile(b)
	return err == nil && reflect.DeepEqual(one, other)
}

// The help and the refusals of every command are those of Go.
func TestRustHelpAndUsage(t *testing.T) {
	t.Parallel()
	if rustCLI == "" {
		t.Skip("cargo test runs it with the Rust program")
	}
	f := setup(t)
	for _, path := range cli.CommandPaths() {
		for _, more := range [][]string{{"--help"}, {"--help", "--json"}, {"--nope"}, {"-x"}, {"--json=maybe"}, {"a", "b", "c", "--no-color=x"}} {
			f.run(append(slices.Clone(path), more...)...)
		}
	}
	for _, line := range []string{
		"", "--version", "-v --json", "help", "help plan", "help nope", "help module add", "nope", "aply", "module lst", "--json module", "apply x", "apply x --help",
		"timer", "timer maybe", "timer maybe --json", "apply --nope=3", "--repo", "--json=true plan a b", "plan --from", "--repo= plan x", "--repo --json plan x",
		"--home --dry-run apply", "apply --dry-run=maybe", "init a b", "completion", "module add", "plan x --exit-code", "-- plan", "plan -h --nope",
	} {
		f.run(strings.Fields(line)...)
	}
}

// What diff and why say of a file in every state it can be in, as text and as a document.
func TestRustDiffAndWhyInEveryState(t *testing.T) {
	t.Parallel()
	if rustCLI == "" {
		t.Skip("cargo test runs it with the Rust program")
	}
	f := setup(t)
	bin := t.TempDir()
	fakeVarlock(t, bin, 0, `{"config":{"NAME":{"value":"me & <you>","isSensitive":false},"PORT":{"value":8080,"isSensitive":false},"LIST":{"value":["a","b"],"isSensitive":false},
		"TOKEN":{"value":"s3cr3t-value","isSensitive":true},"UNUSED":{"value":"other-s3cret","isSensitive":true},"BROKEN":{"value":"broken-s3cret","isSensitive":true},
		"UNSET":{"isSensitive":false},"HIDDEN_UNSET":{"isSensitive":true}},"errors":{"configItems":{"BROKEN":"must be a number"}}}`)
	f.env["PATH"] = bin + string(os.PathListSeparator) + os.Getenv("PATH")
	f.write(f.repo, ".env.schema", "# ---\nNAME=\n")
	f.committed()
	f.write(f.repo, ".env.local", "NAME=x\n")
	paths := []string{
		"~/keys.json", "~/keys.toml", "~/whole.txt", "~/whole.ini", "~/.gitconfig", "~/.npmrc", "~/secret.json", "~/secret.txt", "~/values.json", "~/waits.txt", "~/when.ini", "~/when.txt",
		"~/linked", "~/in-the-way.txt", "~/later.txt", "~/pasted.txt", "~/pasted.json", "~/tool", "~", "keys.json", "~/keys.jsn",
	}
	look := func(paths ...string) {
		t.Helper()
		for _, args := range [][]string{{"diff"}, {"diff", "--json"}, {"diff", "--show-content", "~/.npmrc", "--exit-code"}, {"why", "~/keys.json", "--json"}, {"why", "~/values.json", "--json"}, {"why", "~/secret.json", "--json"}} {
			f.run(append([]string{"--repo", f.repo}, args...)...)
		}
		for _, path := range paths {
			f.run("--repo", f.repo, "why", path)
		}
	}
	f.writeBase(`m.json("~/keys.json", { model: "opus", ratio: 1.50, size: 1e21, html: "<a&b>\u2028", list: [1, { a: null }], nested: { on: true, "a.b": 1 }, gone: 1, both: 1, soft: local("x") });`,
		`m.toml("~/keys.toml", { n: 1, f: 0.5, table: { s: "x" }, gone: "x" });`,
		`m.text("~/whole.txt", "one\ntwo\nthree");`,
		`m.ini("~/whole.ini", { a: 1, section: { b: "x" } });`,
		`m.gitconfig("~/.gitconfig", { user: { name: env.NAME } });`,
		`m.ini("~/.npmrc", { fund: false });`,
		`m.json("~/secret.json", { token: env.TOKEN, open: 1 });`,
		`m.text("~/secret.txt", fmt`+"`token ${env.TOKEN} of ${m.user} at ${env.HIDDEN_UNSET.or(\"nowhere\")}\\n`"+`);`,
		`m.json("~/values.json", { name: env.NAME, port: env.PORT, list: env.LIST, unset: env.UNSET.or(3), arch: m.arch, both: fmt`+"`${m.home}/${env.NAME}`"+` });`,
		`m.text("~/waits.txt", env.BROKEN);`,
		`m.when(env.NAME.is("nobody"), () => { m.ini("~/when.ini", { a: 1 }); });`,
		`m.ini("~/when.ini", { b: 2 });`,
		`m.when(env.NAME.is("me & <you>"), () => { m.text("~/when.txt", "x"); });`,
		`m.link("~/linked", "base/rig.ts");`,
		`m.text("~/in-the-way.txt", "x\n");`,
		`m.text("~/pasted.txt", "x\n");`,
		`m.json("~/pasted.json", { note: "x" });`,
		"m.step(\"tool\", { check: exists(\"~/tool\"), run: shell`true` });",
	)
	base := filepath.Join(f.repo, "base", "rig.ts")
	first := strings.Replace(mustRead(t, base), "import { env, exists, shell,", "import { env, exists, fmt, local, shell,", 1)
	f.write(f.repo, "base/rig.ts", first)
	f.write(f.home, "keys.json", `{"model": "own", "nested": 5}`)
	f.write(f.home, "in-the-way.txt/inner", "x")
	f.write(f.home, "pasted.txt", "other-s3cret and broken-s3cret\n")
	f.write(f.home, "pasted.json", `{"note": "broken-s3cret"}`)
	look()
	f.run("--repo", f.repo, "plan", "main")
	f.run("--repo", f.repo, "plan", "main", "--json")
	for _, path := range paths {
		f.run("--repo", f.repo, "diff", path)
	}
	f.run("--repo", f.repo, "apply")
	look(paths...)

	f.write(f.home, "keys.json", strings.NewReplacer(`"<a`, `"<b`, `"x"`, `"mine"`, `"both": 1`, `"both": 3`).Replace(mustRead(t, filepath.Join(f.home, "keys.json"))))
	f.write(f.home, "keys.toml", "n = inf\nf = 1979-05-27\ntable = 3\n")
	f.write(f.home, "whole.txt", "one\r\n2\r\nthree\r\nfour")
	f.write(f.home, ".gitconfig", "[user]\n\tname = other\n")
	f.write(f.home, ".npmrc", "fund=true\n//registry/:_authToken=x\n")
	f.write(f.home, "secret.json", `{"token": "old", "open": 2}`)
	f.write(f.home, "secret.txt", "old\n")
	f.write(f.home, "values.json", "{")
	look()

	second := strings.NewReplacer(`gone: 1, both: 1`, `both: 2`, `, gone: "x"`, ``, "three", "3", `{ token: env.TOKEN, open: 1 }`, `{ open: 1 }`, `m.ini("~/whole.ini", { a: 1, section: { b: "x" } });`, `m.text("~/later.txt", "x");`,
		`m.text("~/secret.txt"`, `m.text("~/secret-2.txt"`, `m.ini("~/.npmrc", { fund: false })`, `m.text("~/.npmrc", "fund=false\n")`,
		`is("me & <you>")`, `is("nobody")`).Replace(first)
	f.write(f.repo, "base/rig.ts", second)
	look()
	f.run("--repo", f.repo, "apply")
	look(paths...)
}
