package lock

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// takeFolder makes an event named after the folder, since Windows locks no folder. The event is there
// for as long as a process has it open. The Rust program uses the same name.
func takeFolder(path string) (func() error, error) {
	folder, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(windows.Handle(folder.Fd()), &info)
	if err := errors.Join(err, folder.Close()); err != nil {
		return nil, err
	}
	index := uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)
	name, err := windows.UTF16PtrFromString(fmt.Sprintf(`Global\aqt-rig-folder-%x-%x`, info.VolumeSerialNumber, index))
	if err != nil {
		return nil, err
	}
	event, err := windows.CreateEvent(nil, 1, 0, name)
	switch {
	case errors.Is(err, windows.ERROR_ALREADY_EXISTS):
		return nil, errors.Join(ErrHeld, windows.CloseHandle(event))
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		// Another user has it.
		return nil, ErrHeld
	case err != nil:
		return nil, err
	}
	return func() error { return windows.CloseHandle(event) }, nil
}
