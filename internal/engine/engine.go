// Package engine is the one rule that decides every write aqt-rig makes and every give-back, and
// the run that saves a store's records around its write.
package engine

import "errors"

// Kind is what the rule needs to know of a kind of store.
type Kind[V any] interface {
	Equal(a, b V) bool
	// Nothing is the value of an address that holds nothing.
	Nothing() V
	// Orphan says whether a value is replaced without a question, as if nothing were there: a
	// dead link, or a link into the repo.
	Orphan(live V) bool
}

// Record is what aqt-rig remembers of an address: what it held before aqt-rig first changed it,
// and what aqt-rig last wrote there or found there already as wanted. Pending is the value a run
// was about to write, saved before the write and cleared with the base after it, so an address
// that holds it after a run was cut off is known as aqt-rig's own write.
type Record[V any] struct {
	Before, Base V
	Pending      *V
}

type wanting uint8

const (
	released wanting = iota
	declared
	waiting
)

// Want is what the plan wants at an address: a value, nothing any more, or what it cannot decide yet.
type Want[V any] struct {
	state wanting
	value V
}

func Declare[V any](value V) Want[V] { return Want[V]{state: declared, value: value} }

// Release is an address the plan no longer declares.
func Release[V any]() Want[V] { return Want[V]{state: released} }

// Wait is a declared address whose value or m.when cannot be decided here.
func Wait[V any]() Want[V] { return Want[V]{state: waiting} }

// Declared is the wanted value, and whether the plan declares one.
func (w Want[V]) Declared() (V, bool) { return w.value, w.state == declared }

func (w Want[V]) Released() bool { return w.state == released }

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
	Waiting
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
	case Waiting:
		return "waiting for a value"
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
	case Wrote, FoundAsDeclared, GaveBack, Released, InTheWay, ChangedOutside, Conflict, ChangedSince, Waiting, Failed, Raced:
	}
	return false
}

// Kept says whether the outcome keeps a value the plan wants otherwise.
func (o Outcome) Kept() bool {
	switch o {
	case InTheWay, ChangedOutside, Conflict:
		return true
	case Wrote, FoundAsDeclared, Settled, GaveBack, Released, ChangedSince, Waiting, Failed, Raced:
	}
	return false
}

// Decision is the outcome, the value to write when Writes is set, the record to save before the
// write when Claim is set, the base to save after it when Rebase is set, and whether the record
// goes.
type Decision[V any] struct {
	Outcome Outcome
	Write   V
	Writes  bool
	Claim   *Record[V]
	Base    V
	Rebase  bool
	Drop    bool
}

// rules are the safety rules of the model. Every run keeps them all; the tests switch one off at
// a time to show a scenario then fails.
type rules struct {
	beforeFirst, keepChanged, reclaim, pending bool
}

var safe = rules{beforeFirst: true, keepChanged: true, reclaim: true, pending: true}

// Decide is the one rule: what to do at one address, from its record (nil for none), the value it
// holds, what the plan wants and what the owner agreed to.
func Decide[V any](kind Kind[V], record *Record[V], live V, want Want[V], consent Consent) Decision[V] {
	return decide(safe, kind, record, live, want, consent)
}

func decide[V any](r rules, kind Kind[V], record *Record[V], live V, want Want[V], consent Consent) Decision[V] {
	record = settle(r, kind, record, live)
	switch want.state {
	case waiting:
		return Decision[V]{Outcome: Waiting}
	case declared:
		return declare(r, kind, record, live, want.value, consent)
	case released:
	}
	return release(r, kind, record, live)
}

func declare[V any](r rules, kind Kind[V], record *Record[V], live, want V, consent Consent) Decision[V] {
	if kind.Equal(live, want) {
		if record == nil {
			before := live
			if kind.Orphan(live) {
				before = kind.Nothing()
			}
			return Decision[V]{Outcome: FoundAsDeclared, Claim: &Record[V]{Before: before, Base: live}}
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
	untouched := r.reclaim && !consent.Gone && kind.Equal(record.Before, record.Base)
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
func settle[V any](r rules, kind Kind[V], record *Record[V], live V) *Record[V] {
	if record == nil || record.Pending == nil {
		return record
	}
	settled := Record[V]{Before: record.Before, Base: record.Base}
	if r.pending && kind.Equal(live, *record.Pending) {
		settled.Base = *record.Pending
	}
	return &settled
}

// unrecorded is a declared address aqt-rig has no record of, holding another value than wanted.
func unrecorded[V any](kind Kind[V], live V, consent Consent, write Decision[V]) Decision[V] {
	switch {
	case kind.Equal(live, kind.Nothing()) || kind.Orphan(live):
		write.Claim = &Record[V]{Before: kind.Nothing(), Base: live}
	case consent.Yes || consent.Overwrite:
		write.Claim = &Record[V]{Before: live, Base: live}
	default:
		return Decision[V]{Outcome: InTheWay}
	}
	return write
}

func release[V any](r rules, kind Kind[V], record *Record[V], live V) Decision[V] {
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
	if kind.Equal(live, record.Before) || r.reclaim && kind.Equal(record.Before, record.Base) {
		return Decision[V]{Outcome: Released, Drop: true}
	}
	if r.keepChanged {
		return Decision[V]{Outcome: ChangedSince, Drop: true}
	}
	return Decision[V]{Outcome: GaveBack, Write: record.Before, Writes: true, Drop: true}
}

// ErrChanged is a store that no longer holds, at an address the run writes, what it held when
// the run decided: nothing of it is written in this run.
var ErrChanged = errors.New("changed during the run")
