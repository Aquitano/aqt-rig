package worker

import (
	"context"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The interface table lists adapters with no IP binding too, such as the uplink of an external Hyper-V switch,
// which carries the host's traffic while the virtual adapter on top of it is not physical.
func networkIO(context.Context) (received, sent uint64, ok bool) {
	var table *windows.MibIfTable2
	if windows.GetIfTable2Ex(windows.MibIfTableNormal, &table) != nil {
		return 0, 0, false
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	for _, row := range unsafe.Slice(&table.Table[0], table.NumEntries) {
		if physicalWindows(row.InterfaceAndOperStatusFlags) {
			received, sent, ok = received+row.InOctets, sent+row.OutOctets, true
		}
	}
	return received, sent, ok
}
