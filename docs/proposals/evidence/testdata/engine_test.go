package engine

import (
	"bufio"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Values 0, 1 and 2 mean missing, A and B. A nil want releases the address.
type probe struct {
	Mode            string
	Record          *Record[int]
	Live            int
	Want            *int
	Yes             *int
	Overwrite, Gone bool
}

type probedStore struct {
	live, next, writes int
	blocked            bool
}

func (s *probedStore) Equal(a, b int) bool       { return a == b }
func (s *probedStore) Nothing() int              { return 0 }
func (s *probedStore) Look(string) (int, bool)   { return s.live, s.blocked }
func (s *probedStore) Stage(_ string, value int) { s.next = value }
func (s *probedStore) Write() error              { s.live = s.next; s.writes++; return nil }

type snapshot struct {
	Value         int
	Record        *Record[int]
	Saves, Writes int
}

type row struct {
	Input    probe
	Decision Decision[int]
	Blocked  bool
	Stages   []snapshot
}

func observe(t *testing.T, p probe) row {
	t.Helper()
	s := &probedStore{live: p.Live, blocked: p.Mode == "blocked"}
	want := Release[int]()
	if p.Want != nil {
		want = Declare(*p.Want)
	}
	if p.Mode == "pure" {
		d := Decide[int](s, p.Record, p.Live, want, Consent{Yes: p.Yes != nil, Overwrite: p.Overwrite, Gone: p.Gone})
		return row{Input: p, Decision: d}
	}
	addresses := []Address[int]{{Key: "k", Want: want, Record: p.Record, Yes: p.Yes, Enforce: p.Mode == "enforce",
		KeepOnRelease: p.Mode == "keep" || p.Mode == "room", MakeRoom: p.Mode == "room"}}
	opts := Options{Overwrite: p.Overwrite, Gone: p.Gone}
	preview := Plan[int](&probedStore{live: s.live, blocked: s.blocked}, addresses, opts)
	result := row{Input: p}
	var saves int
	saved := p.Record
	save := func(records Records[int]) error {
		saves++
		saved = nil
		if r, ok := records["k"]; ok {
			saved = &r
		}
		return nil
	}
	trace := func(_ Point) bool {
		result.Stages = append(result.Stages, snapshot{s.live, saved, saves, s.writes})
		return false
	}
	actual := run[int](trace, s, addresses, opts, save)
	if actual.Err != nil || !reflect.DeepEqual(preview, actual.Decided) || len(preview) != 1 || len(result.Stages) != 3 {
		t.Fatalf("preview or execution differs for %+v: %v", p, actual.Err)
	}
	result.Decision = preview[0].Decision
	result.Blocked = preview[0].Blocked
	return result
}

func TestRigDesignDecisions(t *testing.T) {
	records := []*Record[int]{nil}
	for _, adopted := range []bool{false, true} {
		for before := range 3 {
			for base := range 3 {
				for _, pending := range []*int{nil, new(0), new(1), new(2)} {
					records = append(records, &Record[int]{Before: before, Base: base, Pending: pending, Enforced: adopted})
				}
			}
		}
	}
	out, err := os.Create(filepath.Join(os.Getenv("RIG_PROBE"), "cases.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	buf := bufio.NewWriter(out)
	encode := json.NewEncoder(buf)
	counts := map[string]int{}
	for _, mode := range []string{"pure", "file", "enforce", "keep", "room", "blocked"} {
		for _, r := range records {
			if mode == "pure" && r != nil && r.Enforced {
				continue
			}
			for live := range 3 {
				for _, want := range []*int{nil, new(0), new(1), new(2)} {
					if (mode == "keep" || mode == "room") && want != nil {
						continue
					}
					if (mode == "enforce" || mode == "blocked") && want == nil {
						continue
					}
					for _, yes := range []*int{nil, &live, new((live + 1) % 3)} {
						if mode == "pure" && yes != nil && *yes != live {
							continue
						}
						for mask := range 4 {
							p := probe{mode, r, live, want, yes, mask&1 != 0, mask&2 != 0}
							if p.Gone && live != 0 {
								continue
							}
							if err := encode.Encode(observe(t, p)); err != nil {
								t.Fatal(err)
							}
							counts[mode]++
						}
					}
				}
			}
		}
	}
	if err := errors.Join(buf.Flush(), out.Close()); err != nil {
		t.Fatal(err)
	}
	t.Logf("synthetic cases %v", counts)
}

func TestRigDesignRecovery(t *testing.T) {
	for _, point := range []Point{Claimed, Written, Based} {
		m := newMachine()
		m.put(npmrc, "x", "original")
		target := resolve([]decl{d(npmrc, "x", "changed"), d(npmrc, "y", "added")})
		if !m.apply(target, options{yes: true, crashAt: point}).cut {
			t.Fatal("did not cut run")
		}
		m.apply(target, options{yes: true})
		if m.get(npmrc, "x") != "changed" || m.get(npmrc, "y") != "added" {
			t.Fatalf("point %d did not converge", point)
		}
		m.apply(nil, options{})
		if m.get(npmrc, "x") != "original" || m.get(npmrc, "y") != absent || len(m.records) != 0 {
			t.Fatalf("point %d lost before", point)
		}
	}

	for _, failure := range []string{"claim", "write", "race", "restore", "base"} {
		t.Run(failure, func(t *testing.T) {
			s := &store{data: map[string]string{"x": "old"}, next: map[string]string{}, seen: map[string]string{}}
			s.fail = failure == "write" || failure == "restore"
			if failure == "race" {
				s.between = func() { s.data["x"] = "app" }
			}
			var saved Records[string]
			saves := 0
			save := func(records Records[string]) error {
				saves++
				if saves == 1 && failure == "claim" || saves == 2 && (failure == "base" || failure == "restore") {
					return errors.New("save failed")
				}
				saved = maps.Clone(records)
				return nil
			}
			a := []Address[string]{{Key: "x", Want: Declare("new"), Yes: new("old")}}
			result := Run[string](s, a, Options{}, save)
			if result.Err == nil {
				t.Fatal("failure lost")
			}
			want := "old"
			if failure == "base" {
				want = "new"
			}
			if failure == "race" {
				want = "app"
			}
			if s.read("x") != want {
				t.Fatalf("live %q, want %q", s.read("x"), want)
			}
			if failure == "base" || failure == "restore" {
				r := saved["x"]
				if r.Before != "old" || r.Pending == nil || *r.Pending != "new" {
					t.Fatal("pending record lost")
				}
				s.fail = false
				s.next = map[string]string{}
				s.staged = nil
				if retried := Run[string](s, []Address[string]{{Key: "x", Record: &r}}, Options{}, save); retried.Err != nil || s.read("x") != "old" || len(saved) != 0 {
					t.Fatalf("release after failure: %+v", retried)
				}
			} else if len(saved) != 0 {
				t.Fatal("left a claim for a failed write")
			}
		})
	}
}
