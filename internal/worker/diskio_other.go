//go:build !linux

package worker

import (
	"context"

	"github.com/shirou/gopsutil/v4/disk"
)

func diskIO(ctx context.Context) (read, written uint64, ok bool) {
	disks, err := disk.IOCountersWithContext(ctx)
	if err != nil || len(disks) == 0 {
		return 0, 0, false
	}
	for _, d := range disks {
		read += d.ReadBytes
		written += d.WriteBytes
	}
	return read, written, true
}
