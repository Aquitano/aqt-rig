//go:build darwin || linux

package worker

import (
	"context"
	"os"
	"runtime"

	network "github.com/shirou/gopsutil/v4/net"
)

func networkIO(ctx context.Context) (received, sent uint64, ok bool) {
	nics, err := network.IOCountersWithContext(ctx, true)
	if err != nil {
		return 0, 0, false
	}
	physical := physicalMac
	if runtime.GOOS == "linux" {
		sys := os.DirFS("/sys/class/net")
		physical = func(name string) bool { return physicalLinux(sys, name) }
	}
	for _, nic := range nics {
		if physical(nic.Name) {
			received, sent, ok = received+nic.BytesRecv, sent+nic.BytesSent, true
		}
	}
	return received, sent, ok
}
