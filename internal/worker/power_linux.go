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
	var unknown, mainsOnline bool
	for _, entry := range entries {
		read := func(key string) string {
			data, _ := fs.ReadFile(supplies, entry.Name()+"/"+key)
			return strings.TrimSpace(string(data))
		}
		if read("scope") == "Device" || read("present") == "0" {
			continue
		}
		kind := read("type")
		if kind == "" {
			unknown = true
		}
		if kind == "Mains" && read("online") == "1" {
			mainsOnline = true
		}
		if kind != "Battery" {
			continue
		}
		percent := batteryPercent(read("capacity"))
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
	if mainsOnline {
		return powerLabel(false, -1)
	}
	return nil, nil
}

func batteryPercent(capacity string) int {
	percent, err := strconv.Atoi(capacity)
	if err != nil {
		return -1
	}
	return percent
}
