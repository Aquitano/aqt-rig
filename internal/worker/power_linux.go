package worker

import (
	"context"
	"io/fs"
	"os"
	"strconv"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/command"
)

func power(context.Context, command.Runner) (*bool, *string) {
	return linuxPower(os.DirFS("/sys/class/power_supply"))
}

func linuxPower(supplies fs.FS) (*bool, *string) {
	entries, err := fs.ReadDir(supplies, ".")
	if err != nil {
		return nil, nil
	}
	var acPercent *int
	var unknown, externalPower bool
	for _, entry := range entries {
		read := func(key string) string {
			data, _ := fs.ReadFile(supplies, entry.Name()+"/"+key)
			return strings.TrimSpace(string(data))
		}
		scope := read("scope")
		if scope == "Device" || read("present") == "0" {
			continue
		}
		kind := read("type")
		if kind == "" {
			unknown = true
		}
		if kind != "Battery" {
			externalPower = externalPower || adapterOnline(entry.Name(), kind, scope, read)
			continue
		}
		percent, err := strconv.Atoi(read("capacity"))
		if err != nil {
			percent = -1
		}
		switch read("status") {
		case "Discharging":
			return powerLabel(true, percent)
		case "Charging", "Full", "Not charging":
			acPercent = &percent
		default:
			unknown = true
		}
	}
	// A second, idle battery cannot rule out discharge on an unreadable one.
	if !unknown && acPercent != nil {
		return powerLabel(false, *acPercent)
	}
	if externalPower {
		return powerLabel(false, -1)
	}
	return nil, nil
}

func adapterOnline(name, kind, scope string, read func(string) string) bool {
	// Linux reports 1 for fixed voltage and 2 for programmable voltage.
	if online := read("online"); online != "1" && online != "2" {
		return false
	}
	if kind == "Mains" || scope == "System" && strings.HasPrefix(kind, "USB") {
		return true
	}
	// ChromeOS EC omits scope and reports even an inactive input as online.
	return kind == "USB" && scope == "" && strings.HasPrefix(name, "CROS_USBPD_CHARGER") && read("status") == "Charging"
}
