package state_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/state"
)

// TestOracleState reads everything the Rust code saved in one home folder and saves it in another.
func TestOracleState(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var homes struct{ From, To string }
	if err := json.Unmarshal(in, &homes); err != nil {
		t.Fatal(err)
	}
	from, to := state.Open(homes.From), state.Open(homes.To)
	all, err := from.AllRecords()
	if err != nil {
		t.Fatal(err)
	}
	for _, records := range all {
		if err := to.SaveRecords(records); err != nil {
			t.Fatal(err)
		}
	}
	st, err := from.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := to.Save(st); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}
