package worker

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/command"
)

func power(context.Context, command.Runner) (*bool, *string) {
	files, _ := filepath.Glob("/sys/class/power_supply/*/status")
	for _, path := range files {
		dir := filepath.Dir(path)
		read := func(key string) string {
			data, _ := os.ReadFile(filepath.Join(dir, key))
			return strings.TrimSpace(string(data))
		}
		if read("type") == "Battery" && read("scope") != "Device" {
			percent, err := strconv.Atoi(read("capacity"))
			if err != nil {
				percent = -1
			}
			return powerLabel(read("status") == "Discharging", percent)
		}
	}
	return nil, nil
}
