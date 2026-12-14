package cli

import (
	"errors"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

var getConsoleWindow = syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleWindow")

// hasConsoleWindow says whether the console has a window, which a person could type into. The
// console `conhost.exe --headless` gives a scheduled task has none, although its handles look
// like a terminal.
func hasConsoleWindow() bool {
	window, _, _ := getConsoleWindow.Call()
	return window != 0
}

// rename moves from to to and never replaces what is at to, even when it appeared after new
// looked. It retries for about a second while a virus scanner or indexer holds a file new just
// wrote.
func rename(from, to string) error {
	err := moveNoReplace(from, to)
	for wait := 10 * time.Millisecond; held(err) && wait < time.Second; wait *= 2 {
		time.Sleep(wait)
		err = moveNoReplace(from, to)
	}
	return err
}

func moveNoReplace(from, to string) error {
	source, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	target, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	if err := windows.MoveFileEx(source, target, 0); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

func held(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
