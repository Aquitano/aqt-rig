package engine

import (
	"fmt"
	"testing"
)

// TestDecideEveryCombination decides every record, live value, wanted value and consent over a
// few values, a dead link among them, and checks the rules of the spec that hold for each: a write
// replaces a value nobody keeps only with the consent it needs, a yes loses nothing, before is
// never replaced once aqt-rig changed something, waiting and never touched change nothing, a
// second run writes nothing, and removing the line then gives back before.
func TestDecideEveryCombination(t *testing.T) {
	t.Parallel()
	for _, kind := range []fakeKind{"file", "link"} {
		values := []string{absent, "a", "b"}
		if kind == "link" {
			values = append(values, dead)
		}
		records := []*Record[string]{nil}
		for _, before := range values {
			for _, base := range values {
				records = append(records, &Record[string]{Before: before, Base: base})
				for _, pending := range values {
					records = append(records, &Record[string]{Before: before, Base: base, Pending: &pending})
				}
			}
		}
		wants := []Want[string]{Release[string](), Wait[string]()}
		for _, v := range values {
			wants = append(wants, Declare(v))
		}
		for _, record := range records {
			for _, live := range values {
				for _, want := range wants {
					for consent := range 8 {
						c := Consent{Yes: consent&1 != 0, Overwrite: consent&2 != 0, Gone: consent&4 != 0}
						if c.Gone && live != absent {
							continue
						}
						checkDecision(t, kind, record, live, want, c)
					}
				}
			}
		}
	}
}

func checkDecision(t *testing.T, kind fakeKind, record *Record[string], live string, want Want[string], consent Consent) {
	t.Helper()
	d := Decide(kind, record, live, want, consent)
	name := fmt.Sprintf("%s record %s live %q want %s consent %+v: %s", kind, showRecord(record), live, showWant(want), consent, d.Outcome)
	read := readAsSpec(record, live)
	after, now, err := applyDecision(read, live, d)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	ownValue := read != nil && live == read.Base
	if d.Writes && d.Write != live && !ownValue && live != absent && !kind.Orphan(live) && !consent.Overwrite && !consent.Gone {
		if !consent.Yes {
			t.Errorf("%s: replaced %q with no consent", name, live)
		} else if after == nil || after.Before != live {
			t.Errorf("%s: a yes replaced %q, which is not before afterwards", name, live)
		}
	}
	if read != nil && read.Before != read.Base && after != nil && after.Before != read.Before {
		t.Errorf("%s: before became %q", name, after.Before)
	}
	if want.state == waiting && (d.Writes || d.Claim != nil || d.Rebase || d.Drop) {
		t.Errorf("%s: a waiting address changed: %+v", name, d)
	}
	if record == nil && want.Released() && (d.Writes || d.Claim != nil || !d.Outcome.Quiet()) {
		t.Errorf("%s: an address never touched changed or was reported: %+v", name, d)
	}
	if want.Released() && read != nil && live == read.Base && now != read.Before {
		t.Errorf("%s: gave back %q, want before %q", name, now, read.Before)
	}
	again := Decide(kind, after, now, want, Consent{})
	if again.Writes {
		t.Errorf("%s: the next run writes %q (%s)", name, again.Write, again.Outcome)
	}
	if value, ok := want.Declared(); ok && now == value && after != nil {
		gave := Decide(kind, after, now, Release[string](), Consent{})
		if back, _, err := applyDecision(after, now, gave); err != nil || back != nil {
			t.Errorf("%s: removing the line then keeps the record: %v", name, err)
		}
		if _, given, _ := applyDecision(after, now, gave); given != after.Before {
			t.Errorf("%s: removing the line then leaves %q, want before %q", name, given, after.Before)
		}
	}
}

// readAsSpec is the record as the spec says a run reads it: pending lasts one run, and an address
// that holds its pending value is read as if that value were base.
func readAsSpec(record *Record[string], live string) *Record[string] {
	if record == nil {
		return nil
	}
	read := Record[string]{Before: record.Before, Base: record.Base}
	if record.Pending != nil && *record.Pending == live {
		read.Base = live
	}
	return &read
}

// applyDecision is what a run that is not cut off leaves: the claimed record, the written value,
// the base saved after the write, and no record once it is dropped.
func applyDecision(record *Record[string], live string, d Decision[string]) (*Record[string], string, error) {
	if d.Claim != nil {
		claimed := *d.Claim
		record = &claimed
	}
	if d.Writes {
		live = d.Write
	}
	if d.Rebase {
		if record == nil {
			return nil, "", fmt.Errorf("saves base %q with no record to save it in", d.Base)
		}
		rebased := *record
		rebased.Base = d.Base
		record = &rebased
	}
	if d.Drop {
		record = nil
	}
	return record, live, nil
}

func showRecord(r *Record[string]) string {
	if r == nil {
		return "none"
	}
	pending := "none"
	if r.Pending != nil {
		pending = fmt.Sprintf("%q", *r.Pending)
	}
	return fmt.Sprintf("{before %q base %q pending %s}", r.Before, r.Base, pending)
}

func showWant(w Want[string]) string {
	switch w.state {
	case released:
		return "released"
	case waiting:
		return "waiting"
	case declared:
	}
	return fmt.Sprintf("%q", w.value)
}
