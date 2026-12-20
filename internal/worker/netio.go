package worker

import (
	"io/fs"
	"strings"
)

// The network rates count only the machine's own adapters. Loopback, container bridges, veth pairs and VPN or
// Tailscale tunnels carry traffic that never leaves the machine or that one of its adapters counts as well.

// physicalLinux says whether sysfs links a device, such as a PCI or USB card, to the interface.
func physicalLinux(sys fs.FS, name string) bool {
	_, err := fs.Stat(sys, name+"/device")
	return err == nil
}

// physicalMac says whether the interface is one macOS names for an Ethernet or Wi-Fi port. Bridges, utun
// tunnels, AWDL and the interfaces of virtual machines have other names.
func physicalMac(name string) bool {
	return strings.HasPrefix(name, "en")
}

// physicalWindows reads InterfaceAndOperStatusFlags in MIB_IF_ROW2: ConnectorPresent, the third bit, which
// Windows sets for a physical network adapter, without FilterInterface, the second bit, which a filter driver's
// copy of that adapter carries with the same counters.
func physicalWindows(flags uint8) bool {
	return flags&4 != 0 && flags&2 == 0
}
