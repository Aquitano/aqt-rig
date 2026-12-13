package worker

import (
	"context"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Aquitano/aqt-rig/internal/command"
)

var powerStatus = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetSystemPowerStatus")

func power(context.Context, command.Runner) (*bool, *string) {
	var status struct {
		AC, Flag, Percent, Saver byte
		Remaining, Full          uint32
	}
	ok, _, _ := powerStatus.Call(uintptr(unsafe.Pointer(&status))) //nolint:gosec // GetSystemPowerStatus writes a SYSTEM_POWER_STATUS through its only pointer.
	if ok == 0 || status.AC > 1 || status.Flag == 255 {
		return nil, nil
	}
	return powerLabel(status.AC == 0 && status.Flag&128 == 0, int(status.Percent))
}
