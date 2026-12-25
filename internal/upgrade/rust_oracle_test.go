package upgrade_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/upgrade"
)

// oracleEnd is how one start of a program ends. The code -1 is a program that is not there.
type oracleEnd struct {
	Code int
	Text string
}

type oracleCase struct {
	// Do is upgrade, preview, install, follow or binary.
	Do         string
	Managers   []config.Manager
	Executable string
	Release    string
	Pin        config.Pin
	Ends       []oracleEnd
}

type oracleAnswer struct {
	Ran    [][]string
	Lines  [][]string
	Result any
	Error  string
}

func (c oracleCase) answer(t *testing.T) oracleAnswer {
	t.Helper()
	var got oracleAnswer
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		end := c.Ends[len(got.Ran)%len(c.Ends)]
		got.Ran = append(got.Ran, append([]string{name}, args...))
		switch {
		case end.Code == -1:
			return nil, command.NewError(name, args, "", fmt.Errorf("%s is not on the tool path: %w", name, command.ErrNotFound))
		case end.Code != 0:
			failed := command.NewError(name, args, end.Text, fmt.Errorf("exit status %d", end.Code))
			failed.Code = end.Code
			return nil, failed
		}
		return []byte(end.Text), nil
	}
	store := state.Open(t.TempDir())
	ctx := context.Background()
	self := upgrade.Self{Run: run, Executable: c.Executable, Store: store}
	var err error
	switch c.Do {
	case "upgrade", "preview":
		env := upgrade.Env{
			Run: run, Managers: c.Managers, Store: store, Now: func() time.Time { return time.Unix(1_790_000_000, 0).UTC() },
			Print: func(level apply.Level, label, text string) {
				got.Lines = append(got.Lines, []string{strconv.Itoa(int(level)), label, text})
			},
		}
		var result state.UpgradeResult
		result, err = upgrade.Run(ctx, env, c.Do == "preview")
		got.Result = result.Managers
	case "install":
		got.Result, err = self.Install(ctx, c.Release)
	case "follow":
		var path, release string
		path, release, err = self.Follow(ctx, c.Release, c.Pin)
		got.Result = path + " " + release
	case "binary":
		got.Result, _, err = self.Binary(ctx, c.Release)
	}
	if err != nil {
		got.Result, got.Error = nil, err.Error()
	}
	return got
}

// TestOracleUpgrades says what each upgrade runs, prints and ends with.
func TestOracleUpgrades(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []oracleCase
	if err := json.Unmarshal(in, &cases); err != nil {
		t.Fatal(err)
	}
	answers := make([]oracleAnswer, 0, len(cases))
	for _, c := range cases {
		answers = append(answers, c.answer(t))
	}
	out, err := json.Marshal(answers)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
