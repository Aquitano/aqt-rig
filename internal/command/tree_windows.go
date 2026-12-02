package command

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

var ntResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// runTree runs cmd in a job object, which its context's end terminates whole. cmd starts
// suspended and runs only once it is in the job, so nothing it starts can miss the job. The job
// is not killed when its handle closes, so a service a finished command started keeps running.
func runTree(ctx context.Context, cmd *exec.Cmd) error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return fmt.Errorf("create a job object: %w", err)
	}
	defer func() { _ = windows.CloseHandle(job) }()
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	// Killing the process too covers a context that ends before the process is in the job.
	cmd.Cancel = func() error { return errors.Join(cmd.Process.Kill(), windows.TerminateJobObject(job, 1)) }
	if err := cmd.Start(); err != nil {
		return err
	}
	var entered error
	if err := cmd.Process.WithHandle(func(process uintptr) { entered = enter(job, process) }); err != nil {
		entered = err
	}
	if entered != nil {
		return errors.Join(entered, cmd.Process.Kill(), cmd.Wait())
	}
	return waitTree(ctx, cmd)
}

// enter puts a process that was started suspended into job and lets it run.
func enter(job windows.Handle, process uintptr) error {
	if err := windows.AssignProcessToJobObject(job, windows.Handle(process)); err != nil {
		return fmt.Errorf("put the process in a job object: %w", err)
	}
	if status, _, _ := ntResumeProcess.Call(process); status != 0 {
		return fmt.Errorf("resume the process: NTSTATUS %#x", status)
	}
	return nil
}
