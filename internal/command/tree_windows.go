package command

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var ntResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// runTree runs cmd in a job object, which its context's end terminates whole. cmd starts
// suspended and runs only once it is in the job, so nothing it starts can miss the job. Without
// contain the job is not killed when its handle closes, so a service a finished command started
// keeps running. With contain cmd's own end terminates the job too, and so does the end of this
// process, however it ends.
func runTree(ctx context.Context, cmd *exec.Cmd, contain bool) (err error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return fmt.Errorf("create a job object: %w", err)
	}
	defer func() { _ = windows.CloseHandle(job) }()
	if contain {
		if err := killOnClose(job); err != nil {
			return err
		}
		defer func() { err = errors.Join(err, windows.TerminateJobObject(job, 1)) }()
	}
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

func killOnClose(job windows.Handle) error {
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil { //nolint:gosec // SetInformationJobObject takes the address and size of the limits struct.
		return fmt.Errorf("make the job object end with its handle: %w", err)
	}
	return nil
}
