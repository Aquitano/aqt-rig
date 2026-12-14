package worker

import (
	"context"
	"os"
	"strconv"
	"strings"
)

// gopsutil reads udev data for every block device on each call, and its sum counts a disk's bytes again for
// each partition, loop, device-mapper or md device stacked on it. Only whole disks have a device link.
func diskIO(context.Context) (read, written uint64, ok bool) {
	data, err := os.ReadFile("/proc/diskstats")
	if err != nil {
		return 0, 0, false
	}
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) < 10 {
			continue
		}
		if _, err := os.Stat("/sys/block/" + fields[2] + "/device"); err != nil {
			continue
		}
		// diskstats counts 512-byte sectors whatever the device's sector size.
		sectorsRead, errRead := strconv.ParseUint(fields[5], 10, 64)
		sectorsWritten, errWritten := strconv.ParseUint(fields[9], 10, 64)
		if errRead != nil || errWritten != nil {
			continue
		}
		read, written, ok = read+sectorsRead*512, written+sectorsWritten*512, true
	}
	return read, written, ok
}
