package worker

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/command"
)

var percentPattern = regexp.MustCompile(`([0-9]+)%`)

func power(ctx context.Context, run command.Runner) (*bool, *string) {
	raw, err := run(ctx, "pmset", "-g", "batt")
	match := percentPattern.FindSubmatch(raw)
	if err != nil || len(match) == 0 {
		return nil, nil
	}
	battery := strings.Contains(string(raw), "Battery Power")
	if !battery && !strings.Contains(string(raw), "AC Power") {
		return nil, nil
	}
	n, _ := strconv.Atoi(string(match[1]))
	return powerLabel(battery, n)
}
