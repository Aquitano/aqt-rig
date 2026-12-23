package rigts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigdata"
)

// childArgument, as the first of two arguments, makes aqt-rig the child that evaluates the rig.ts
// of the repo the second names. It is an argument, not a variable, so that the programs a command
// starts do not inherit it.
const childArgument = "__evaluate-rig-ts"

// MemoryLimit is how much memory rig.ts may hold, a hundred times what a config needs.
const MemoryLimit = 512 << 20

// gcLimit is above MemoryLimit so that the garbage collector still has room while rig.ts holds
// close to MemoryLimit: at MemoryLimit itself, collections run back to back and slow rig.ts down
// before the watcher can see it pass.
const gcLimit = MemoryLimit + MemoryLimit/4

// PrintLimit is how much of what rig.ts prints reaches aqt-rig, which holds it in memory.
const PrintLimit = 1 << 20

// ResultLimit is how much JSON rig.ts may evaluate to, a thousand times what a config needs, since
// aqt-rig holds it in memory as the plan.
const ResultLimit = 16 << 20

type limitedWriter struct {
	w       io.Writer
	left    int
	dropped int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	kept := min(len(p), l.left)
	l.left -= kept
	l.dropped += len(p) - kept
	if _, err := l.w.Write(p[:kept]); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Child serves TypeScript or evaluates rig.ts for the parent process. It writes the result to
// stdout, and what rig.ts prints and why it failed to stderr. It returns the code to exit with,
// and ok is false for any other arguments.
func Child(args []string, stdin io.Reader, stdout, stderr io.Writer) (code int, ok bool) {
	if len(args) == 1 && args[0] == rigdata.Argument {
		if err := rigdata.Serve(stdin, stdout, editorProject); err != nil {
			fmt.Fprintln(stderr, err)
			return 1, true
		}
		return 0, true
	}
	if len(args) != 2 || args[0] != childArgument {
		return 0, false
	}
	repo := args[1]
	// sobek reads local time from time.Local, which must not differ from machine to machine.
	time.Local = time.UTC
	debug.SetMemoryLimit(gcLimit)
	// A failure of the Go runtime, such as an allocation the machine cannot give, prints one line.
	debug.SetTraceback("none")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	over := watchMemory(ctx)
	// The parent holds the other end until it exits. A parent that was killed stops nobody, and a
	// rig.ts that never ends would run on without it.
	alone := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, stdin)
		close(alone)
	}()
	type outcome struct {
		result []byte
		err    error
	}
	done := make(chan outcome, 1)
	printed := &limitedWriter{w: stderr, left: PrintLimit}
	go func() {
		result, err := evaluate(repo, printed)
		if err != nil {
			done <- outcome{err: err}
			return
		}
		data, err := json.Marshal(result)
		done <- outcome{data, err}
	}()
	select {
	case <-alone:
		return 1, true
	case reason := <-over:
		// The engine may be inside one builtin, such as Array.prototype.fill, that allocates without
		// returning to it, so it is left running and ends with the process.
		fmt.Fprintf(stderr, "aqt-rig: rig.ts %s, which no config needs\n", reason)
		return 1, true
	case o := <-done:
		if printed.dropped > 0 {
			fmt.Fprintf(stderr, "aqt-rig: rig.ts printed %d bytes more than the %d KiB shown\n", printed.dropped, PrintLimit>>10)
		}
		if o.err != nil {
			var problem *config.Error
			if errors.As(o.err, &problem) {
				data, _ := json.Marshal(failedAt{File: problem.Path, Line: problem.Line, Message: problem.Message})
				_, _ = stdout.Write(data)
			}
			fmt.Fprintln(stderr, readable(o.err.Error()))
			return 1, true
		}
		if _, err := stdout.Write(o.result); err != nil {
			fmt.Fprintln(stderr, err)
			return 1, true
		}
		return 0, true
	}
}

// An empty Message keeps the build's full diagnostic, including the column and stack.
type failedAt struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Message string `json:"message"`
}

// locatedBuildError is a build that failed at a line of the repo: its message, and the problem on
// the line.
type locatedBuildError struct {
	error
	problem *config.Error
}

func (r locatedBuildError) Unwrap() []error { return []error{r.error, r.problem} }

// enginePosition is a position in a stack frame of the engine: a line, a column that counts from
// 0, and the offset of the instruction.
var enginePosition = regexp.MustCompile(`:(\d+):(\d+)\(\d+\)`)

// stackFrames is how many frames of a stack a message keeps, as in Node.
const stackFrames = 10

// readable is an error of the engine as a person reads it: at most stackFrames frames, each at
// line:column with the column from 1, as an editor counts.
func readable(text string) string {
	var kept []string
	frames := 0
	for line := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(line, "\tat ") {
			if frames++; frames > stackFrames {
				continue
			}
		}
		kept = append(kept, enginePosition.ReplaceAllStringFunc(line, func(position string) string {
			parts := enginePosition.FindStringSubmatch(position)
			column, _ := strconv.Atoi(parts[2])
			return ":" + parts[1] + ":" + strconv.Itoa(column+1)
		}))
	}
	if frames > stackFrames {
		kept = append(kept, fmt.Sprintf("\t... %d more", frames-stackFrames))
	}
	return strings.Join(kept, "\n")
}

// watchMemory sends why rig.ts stops once the last collection found rig.ts holding more than
// MemoryLimit, or once the heap, garbage included, passes gcLimit, which a single huge allocation
// does before any collection.
func watchMemory(ctx context.Context) <-chan string {
	over := make(chan string, 1)
	sample := []metrics.Sample{{Name: "/gc/heap/live:bytes"}, {Name: "/memory/classes/heap/objects:bytes"}}
	go func() {
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			metrics.Read(sample)
			switch {
			case sample[0].Value.Uint64() > MemoryLimit:
				over <- fmt.Sprintf("used more than %d MiB of memory", MemoryLimit>>20)
				return
			case sample[1].Value.Uint64() > gcLimit:
				over <- fmt.Sprintf("made the heap pass %d MiB, uncollected garbage included", gcLimit>>20)
				return
			}
		}
	}()
	return over
}

// execWithParent runs cmd with a standard input that closes when this process ends, however it ends,
// which is what tells Child to end too.
func execWithParent(ctx context.Context, cmd *exec.Cmd) error {
	if _, err := cmd.StdinPipe(); err != nil {
		return err
	}
	return command.Exec(ctx, cmd)
}

// run starts this program again as the child that evaluates rig.ts, so that a rig.ts that runs
// away ends that process and not this one. The child gets no environment but the SYSTEMROOT
// os/exec adds on Windows, and stops at Timeout or the caller's deadline, whichever comes first.
func (rt Runtime) run(ctx context.Context, repo string) (evaluated, error) {
	self, err := os.Executable()
	if err != nil {
		return evaluated{}, fmt.Errorf("find aqt-rig itself to run %s with: %w", config.EntryFile, err)
	}
	limit := Timeout
	if deadline, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(deadline))
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, childArgument, repo)
	cmd.Env = []string{}
	var stdout, stderr bytes.Buffer
	sent := &limitedWriter{w: &stdout, left: ResultLimit}
	diagnostics := &limitedWriter{w: &stderr, left: 2 * PrintLimit}
	cmd.Stdout, cmd.Stderr = sent, diagnostics
	err = execWithParent(ctx, cmd)
	printed := strings.TrimSpace(relative(repo, rt.Home, stderr.String()))
	if diagnostics.dropped > 0 {
		printed += fmt.Sprintf("\naqt-rig: rig.ts printed %d bytes more than the %d KiB shown", diagnostics.dropped, 2*PrintLimit>>10)
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return evaluated{}, fmt.Errorf("could not run %s: stopped after %s", config.EntryFile, limit.Round(100*time.Millisecond))
	case ctx.Err() != nil:
		return evaluated{}, fmt.Errorf("could not run %s: %w", config.EntryFile, ctx.Err())
	case err != nil && printed != "":
		failed := fmt.Errorf("could not run %s:\n%s", config.EntryFile, printed)
		var at failedAt
		if json.Unmarshal(stdout.Bytes(), &at) == nil && at.File != "" {
			return evaluated{}, locatedBuildError{failed, &config.Error{Path: at.File, Line: at.Line, Message: at.Message}}
		}
		return evaluated{}, failed
	case err != nil:
		return evaluated{}, fmt.Errorf("could not run %s: %w", config.EntryFile, err)
	}
	if printed != "" && rt.Stderr != nil {
		fmt.Fprintln(rt.Stderr, printed)
	}
	if sent.dropped > 0 {
		return evaluated{}, fmt.Errorf("%s evaluated to more than %d MiB, which no config needs", config.EntryFile, ResultLimit>>20)
	}
	var result evaluated
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		return evaluated{}, fmt.Errorf("read what %s evaluated to: %w", config.EntryFile, err)
	}
	return result, nil
}
