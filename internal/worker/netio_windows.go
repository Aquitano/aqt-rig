package worker

import (
	"context"
	"net"

	"golang.org/x/sys/windows"
)

func networkIO(context.Context) (received, sent uint64, ok bool) {
	nics, err := net.Interfaces()
	if err != nil {
		return 0, 0, false
	}
	for _, nic := range nics {
		row := windows.MibIfRow2{InterfaceIndex: uint32(nic.Index)} //nolint:gosec // Windows interface indexes are 32-bit.
		if windows.GetIfEntry2Ex(windows.MibIfEntryNormal, &row) == nil && physicalWindows(row.InterfaceAndOperStatusFlags) {
			received, sent, ok = received+row.InOctets, sent+row.OutOctets, true
		}
	}
	return received, sent, ok
}
