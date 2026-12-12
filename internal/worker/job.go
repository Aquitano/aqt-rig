package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Aquitano/aqt-rig/internal/command"
)

type output struct {
	mu      sync.Mutex
	pending []byte
	part    part
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	const limit = 512 << 10
	o.pending = append(o.pending, p...)
	if len(o.pending) > limit {
		o.pending = o.pending[len(o.pending)-limit:]
	}
	return len(p), nil
}

func (o *output) take() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := min(len(o.pending), 60000)
	for n > 0 && n < len(o.pending) && !utf8.RuneStart(o.pending[n]) {
		n--
	}
	if n == 0 {
		n = min(len(o.pending), 60000)
	}
	msg := strings.ToValidUTF8(string(bytes.ReplaceAll(o.pending[:n], []byte{0}, nil)), "�")
	o.pending = o.pending[n:]
	return msg
}

func (o *output) flush(ctx context.Context, api client, path string, cancel context.CancelFunc, final bool) error {
	retries := 0
	if final {
		retries = 4
	}
	for {
		if o.part.Log == "" {
			o.part.Log = o.take()
		}
		if o.part.Log == "" && !final {
			return nil
		}
		o.part.Publishing = final
		var reply struct{ Cancel bool }
		if err := api.post(ctx, path+"/output", o.part, &reply, retries); err != nil {
			return err
		}
		if reply.Cancel {
			cancel()
		}
		o.part.Sequence++
		o.part.Log = ""
		if !final || len(o.pending) == 0 {
			return nil
		}
	}
}

func (c client) perform(ctx context.Context, cfg settings, job *assignment) error {
	path := job.ID
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := &output{part: part{Sequence: 1}}
	done := make(chan completion, 1)
	go func() { done <- execute(ctx, cfg, job, out) }()
	tick := time.NewTicker(400 * time.Millisecond)
	defer tick.Stop()
	publish := context.WithoutCancel(ctx)
	for {
		select {
		case <-tick.C:
			if err := out.flush(publish, c, path, cancel, false); err != nil {
				log.Print(err)
			}
		case result := <-done:
			if err := out.flush(publish, c, path, cancel, true); err != nil {
				log.Print(err)
				msg := "Output is incomplete: the worker could not deliver the end of the log."
				if result.Error != nil {
					msg += " " + *result.Error
				}
				result.Error = new(short(msg))
			}
			return c.post(publish, path+"/finish", result, nil, 4)
		}
	}
}

func short(msg string) string {
	return strings.ToValidUTF8(msg[:min(len(msg), 4096)], "�")
}

func execute(parent context.Context, cfg settings, job *assignment, out *output) completion {
	p := cfg.Projects[job.Project]
	r, ok := p.Jobs[job.Task]
	if !ok {
		return completion{State: failed, ExitCode: -1, Error: new("Job is not configured on this worker")}
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(r.seconds())*time.Second)
	defer cancel()
	exit := -1
	err := inWorktree(ctx, p, job, func(dir string) error {
		fmt.Fprintf(out, "%s · %s · %.10s\n", job.Project, job.Task, job.Commit)
		args := r.Command
		if q, err := exec.LookPath("q"); err == nil && args[0] != "q" {
			args = append([]string{q}, args...)
		}
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, jobEnv(), out, out
		err := command.Exec(ctx, cmd)
		if cmd.ProcessState != nil {
			exit = cmd.ProcessState.ExitCode()
		}
		var status *exec.ExitError
		if errors.As(err, &status) {
			return nil
		}
		return err
	})
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return completion{State: timedOut, ExitCode: -1, Error: new(fmt.Sprintf("Timed out after %d s", r.seconds()))}
	case ctx.Err() != nil:
		return completion{State: cancelled, ExitCode: -1, Error: new("Cancelled")}
	case err != nil:
		return completion{State: failed, ExitCode: -1, Error: new(short(err.Error()))}
	case exit != 0:
		return completion{State: failed, ExitCode: exit}
	default:
		return completion{State: succeeded}
	}
}

func jobEnv() []string {
	env := []string{"CI=true", "Q_TIMEOUT=600", "GIT_TERMINAL_PROMPT=0"}
	for _, pair := range os.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		switch strings.ToUpper(key) {
		case "PATH", "HOME", "USER", "LANG", "SHELL", "TMP", "TEMP", "TMPDIR", "USERPROFILE", "APPDATA",
			"LOCALAPPDATA", "SYSTEMROOT", "COMSPEC", "PATHEXT", "PROGRAMFILES", "WINDIR", "HOMEDRIVE", "HOMEPATH":
			env = append(env, pair)
		}
	}
	return env
}
