package worker

import (
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestOnlyPhysicalNetworkAdaptersCount(t *testing.T) {
	sys := fstest.MapFS{
		"eth0/device":            {Mode: fs.ModeDir},
		"wlp2s0/device":          {Mode: fs.ModeDir},
		"lo/type":                {},
		"docker0/bridge":         {Mode: fs.ModeDir},
		"br-79ba43aa894c/bridge": {Mode: fs.ModeDir},
		"veth4e59f9c/type":       {},
		"tailscale0/tun_flags":   {},
	}
	for name, want := range map[string]bool{
		"eth0": true, "wlp2s0": true, "lo": false, "docker0": false, "br-79ba43aa894c": false, "veth4e59f9c": false,
		"tailscale0": false,
	} {
		if got := physicalLinux(sys, name); got != want {
			t.Errorf("Linux %s counts: %v, want %v", name, got, want)
		}
	}
	for name, want := range map[string]bool{
		"en0": true, "en5": true, "lo0": false, "bridge0": false, "bridge100": false, "utun3": false, "awdl0": false,
		"llw0": false, "vmenet0": false, "anpi0": false,
	} {
		if got := physicalMac(name); got != want {
			t.Errorf("macOS %s counts: %v, want %v", name, got, want)
		}
	}
	// Bit 0 is HardwareInterface, bit 1 FilterInterface and bit 2 ConnectorPresent.
	for flags, want := range map[uint8]bool{0b101: true, 0b100: true, 0b001: false, 0b011: false, 0b110: false, 0: false} {
		if got := physicalWindows(flags); got != want {
			t.Errorf("Windows flags %03b count: %v, want %v", flags, got, want)
		}
	}
}
