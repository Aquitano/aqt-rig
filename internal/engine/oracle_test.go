package engine

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// question is one address of a store. Values are 1 and 2, and 0 is an address that holds nothing.
type question struct {
	Policy    string       `json:"policy"`
	Record    *Record[int] `json:"record"`
	Live      int          `json:"live"`
	Want      int          `json:"want"`
	Yes       *int         `json:"yes"`
	Authority string       `json:"authority"`
}

type moment struct {
	Live   int          `json:"live"`
	Record *Record[int] `json:"record"`
	Saves  int          `json:"saves"`
	Writes int          `json:"writes"`
}

type answer struct {
	Question question `json:"question"`
	Outcome  string   `json:"outcome"`
	Reset    bool     `json:"reset"`
	Moments  []moment `json:"moments"`
}

type cell struct {
	live, next, writes int
	blocked            bool
}

func (s *cell) Equal(a, b int) bool       { return a == b }
func (s *cell) Nothing() int              { return 0 }
func (s *cell) Look(string) (int, bool)   { return s.live, s.blocked }
func (s *cell) Stage(_ string, value int) { s.next = value }
func (s *cell) Write() error              { s.live = s.next; s.writes++; return nil }

func (q question) ask() answer {
	s := &cell{live: q.Live, blocked: q.Policy == "blocked"}
	a := Address[int]{Record: q.Record, Yes: q.Yes, Enforce: q.Policy == "enforce", KeepOnRelease: q.Policy == "keep" || q.Policy == "make-room", MakeRoom: q.Policy == "make-room"}
	if q.Want != 0 {
		a.Want = Declare(q.Want)
	}
	saved, saves := q.Record, 0
	save := func(records Records[int]) error {
		saves++
		saved = nil
		if r, ok := records[""]; ok {
			saved = &r
		}
		return nil
	}
	out := answer{Question: q}
	seen := func(Point) bool {
		out.Moments = append(out.Moments, moment{s.live, saved, saves, s.writes})
		return false
	}
	result := run(seen, s, []Address[int]{a}, Options{Overwrite: q.Authority == "overwrite", Gone: q.Authority == "store-missing"}, save)
	out.Outcome, out.Reset = result.Decided[0].Outcome.String(), result.Decided[0].Reset
	return out
}

// TestOracleDecisions writes every decision for one address, which the Rust engine has to match.
func TestOracleDecisions(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	records := []*Record[int]{nil}
	for before := range 3 {
		for base := range 3 {
			for _, pending := range []*int{nil, new(1), new(2)} {
				for _, enforced := range []bool{false, true} {
					records = append(records, &Record[int]{Before: before, Base: base, Pending: pending, Enforced: enforced})
				}
			}
		}
	}
	var out bytes.Buffer
	encode := json.NewEncoder(&out)
	for _, policy := range []string{"enforce", "local", "blocked", "give-back", "keep", "make-room"} {
		wants := []int{1, 2}
		if policy == "give-back" || policy == "keep" || policy == "make-room" {
			wants = []int{0}
		}
		for _, record := range records {
			for live := range 3 {
				for _, want := range wants {
					for _, yes := range []*int{nil, new(0), new(1), new(2)} {
						for _, authority := range []string{"normal", "overwrite", "store-missing"} {
							if authority == "store-missing" && live != 0 {
								continue
							}
							if err := encode.Encode(question{policy, record, live, want, yes, authority}.ask()); err != nil {
								t.Fatal(err)
							}
						}
					}
				}
			}
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}
