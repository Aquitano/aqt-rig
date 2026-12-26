// Package engine is the one rule that decides every write aqt-rig makes and every give-back, and
// the run that saves a store's records around its write.
package engine

import "errors"

// Kind is what the rule needs to know of a kind of store.
type Kind[V any] interface {
	Equal(a, b V) bool
	// Nothing is the value of an address that holds nothing.
	Nothing() V
}

// Record is what aqt-rig remembers of an address: what it held before aqt-rig first changed it,
// and what aqt-rig last wrote there or found there already as wanted. Pending is the value a run
// was about to write, saved before the write and cleared with the base after it, so an address
// that holds it after a run was cut off is known as aqt-rig's own write. Enforced says the address
// was adopted: it held the wanted value, or aqt-rig wrote it, while its mode was enforce. Beside a
// pending value, whose write may not have happened, it says that an earlier run adopted the address
// or that the owner agreed to replace what was there.
type Record[V any] struct {
	Enforced     bool
	Before, Base V
	Pending      *V
}

// The zero Want releases the address. Declare can still request the zero value of V.
type Want[V any] struct {
	value    V
	declared bool
}

func Declare[V any](value V) Want[V] { return Want[V]{value: value, declared: true} }

// Release is an address the plan no longer declares.
func Release[V any]() Want[V] { return Want[V]{} }

// Declared is the wanted value, and whether the plan declares one.
func (w Want[V]) Declared() (V, bool) { return w.value, w.declared }

func (w Want[V]) Released() bool { return !w.declared }

// Consent is what the owner agreed to for one address. Yes answers the one question and only
// ever replaces a value that becomes before. Overwrite names the store and may replace a value
// nothing keeps. Gone says the whole store does not exist: it is written as with Overwrite, and a
// record keeps its before.
type Consent struct {
	Yes, Overwrite, Gone bool
}

// Outcome is what the rule decided for an address, or what became of that decision.
type Outcome uint8

const (
	Wrote Outcome = iota + 1
	FoundAsDeclared
	Settled
	GaveBack
	Released
	InTheWay
	ChangedOutside
	Conflict
	ChangedSince
	Failed
	Raced
)

func (o Outcome) String() string {
	switch o {
	case Wrote:
		return "wrote"
	case FoundAsDeclared:
		return "found, already as declared"
	case Settled:
		return "settled"
	case GaveBack:
		return "gave back what was there before"
	case Released:
		return "released, left as it is"
	case InTheWay:
		return "kept, something else is in the way"
	case ChangedOutside:
		return "kept, changed outside aqt-rig"
	case Conflict:
		return "kept, changed outside aqt-rig and in the config"
	case ChangedSince:
		return "kept, changed since aqt-rig wrote it"
	case Failed:
		return "not applied, the store could not be written"
	case Raced:
		return "not applied, the store changed during the run"
	}
	return "unknown"
}

// Quiet says whether the outcome is nothing to report: the address already is as it should be.
func (o Outcome) Quiet() bool {
	switch o {
	case Settled:
		return true
	case Wrote, FoundAsDeclared, GaveBack, Released, InTheWay, ChangedOutside, Conflict, ChangedSince, Failed, Raced:
	}
	return false
}

// Kept says whether the outcome keeps a value the plan wants otherwise.
func (o Outcome) Kept() bool {
	switch o {
	case InTheWay, ChangedOutside, Conflict:
		return true
	case Wrote, FoundAsDeclared, Settled, GaveBack, Released, ChangedSince, Failed, Raced:
	}
	return false
}

// Decision is the outcome, the value to write when Writes is set, the record to save before the
// write when Claim is set, the base to save after it when Rebase is set, and whether the record
// goes. Reset says the write puts the wanted value back over an app's change to an enforced
// address.
type Decision[V any] struct {
	Outcome Outcome
	Write   V
	Writes  bool
	Claim   *Record[V]
	Base    V
	Rebase  bool
	Drop    bool
	Reset   bool
}

// Decide is the one rule: what to do at one address, from its record (nil for none), the value it
// holds, what the plan wants and what the owner agreed to.
func Decide[V any](kind Kind[V], record *Record[V], live V, want Want[V], consent Consent) Decision[V] {
	record = settle(kind, record, live)
	if value, ok := want.Declared(); ok {
		return declare(kind, record, live, value, consent)
	}
	return release(kind, record, live)
}

func declare[V any](kind Kind[V], record *Record[V], live, want V, consent Consent) Decision[V] {
	if kind.Equal(live, want) {
		if record == nil {
			return Decision[V]{Outcome: FoundAsDeclared, Claim: &Record[V]{Before: live, Base: live}}
		}
		return Decision[V]{Outcome: Settled, Base: want, Rebase: true}
	}
	write := Decision[V]{Outcome: Wrote, Write: want, Writes: true, Base: want, Rebase: true}
	if record == nil {
		return unrecorded(kind, live, consent, write)
	}
	if kind.Equal(live, record.Base) {
		return write
	}
	// A record aqt-rig changed nothing under takes the value found as its before at its first
	// write, since that value is what was there before aqt-rig.
	untouched := !consent.Gone && kind.Equal(record.Before, record.Base)
	if untouched {
		write.Claim = &Record[V]{Before: live, Base: live}
	}
	if kind.Equal(want, record.Base) {
		if consent.Overwrite {
			return write
		}
		return Decision[V]{Outcome: ChangedOutside}
	}
	if consent.Overwrite || consent.Yes && untouched {
		return write
	}
	if untouched {
		return Decision[V]{Outcome: InTheWay}
	}
	return Decision[V]{Outcome: Conflict}
}

// settle reads a record whose address holds the value a cut-off run was about to write as if
// that write had been based, and drops a pending value the address does not hold.
func settle[V any](kind Kind[V], record *Record[V], live V) *Record[V] {
	if record == nil || record.Pending == nil {
		return record
	}
	settled := Record[V]{Before: record.Before, Base: record.Base, Enforced: record.Enforced}
	if kind.Equal(live, *record.Pending) {
		settled.Base = *record.Pending
	}
	return &settled
}

// unrecorded is a declared address aqt-rig has no record of, holding another value than wanted.
func unrecorded[V any](kind Kind[V], live V, consent Consent, write Decision[V]) Decision[V] {
	switch {
	case kind.Equal(live, kind.Nothing()):
		write.Claim = &Record[V]{Before: kind.Nothing(), Base: live}
	case consent.Yes || consent.Overwrite:
		write.Claim = &Record[V]{Before: live, Base: live}
	default:
		return Decision[V]{Outcome: InTheWay}
	}
	return write
}

func release[V any](kind Kind[V], record *Record[V], live V) Decision[V] {
	if record == nil {
		return Decision[V]{Outcome: Settled}
	}
	if kind.Equal(live, record.Base) {
		if kind.Equal(live, record.Before) {
			return Decision[V]{Outcome: Released, Drop: true}
		}
		return Decision[V]{Outcome: GaveBack, Write: record.Before, Writes: true, Drop: true}
	}
	// A give-back cut off after its write, or a record aqt-rig changed nothing under.
	if kind.Equal(live, record.Before) || kind.Equal(record.Before, record.Base) {
		return Decision[V]{Outcome: Released, Drop: true}
	}
	return Decision[V]{Outcome: ChangedSince, Drop: true}
}

// ErrChanged is a store that no longer holds, at an address the run writes, what it held when
// the run decided: nothing of it is written in this run.
var ErrChanged = errors.New("changed during the run")
