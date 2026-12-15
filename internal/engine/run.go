package engine

import (
	"errors"
	"fmt"
	"maps"
)

// Store is one store as a run decides and writes it.
type Store[V any] interface {
	Kind[V]
	// Look is what an address holds, as the store will be once the writes staged so far are made,
	// and whether the store's shape keeps a value out of the address, so that nothing may be
	// written there.
	Look(address string) (live V, blocked bool)
	// Stage notes a write, so that Look sees it.
	Stage(address string, value V)
	// Write makes the staged writes in one write of the store. When an address it writes no
	// longer holds what Look first saw there, it writes nothing and returns ErrChanged.
	Write() error
}

// Address is one address of a store as the run decides it.
type Address[V any] struct {
	Sync          bool
	Enforce       bool
	Initial       bool
	KeepOnRelease bool
	Key           string
	Want          Want[V]
	Record        *Record[V]
	// Yes is the value the owner agreed to replace here. It covers the address only while the
	// address holds that value.
	Yes *V
}

// Decided is an address with what the rule decided for it, the value the rule saw there, and
// whether the store's shape kept the value out of it.
type Decided[V any] struct {
	Address[V]
	Live    V
	Blocked bool
	Decision[V]
}

// Point is a place in a run where it may be cut off: after the records with before are saved,
// after the store is written, and after base is saved.
type Point uint8

const (
	Claimed Point = iota + 1
	Written
	Based
)

// Options are what the owner asked of the run for one store, and whether the store is gone.
type Options struct {
	Overwrite, Gone bool
}

// Records is the records of one store by address.
type Records[V any] map[string]Record[V]

// Saver saves the records of a store, replacing what was saved before.
type Saver[V any] func(Records[V]) error

// Result is the addresses of a store as the run left them. Err says why the store or its records
// could not be saved; every address it changed is then Failed or Raced.
type Result[V any] struct {
	Decided []Decided[V]
	Err     error
}

// Run decides every address of a store and saves it in three steps: the records with before,
// then the store, then base. A run cut off between any two of them converges on the next.
// Addresses the plan no longer declares are decided first, so a leaf given back makes room for
// one that takes its place.
func Run[V any](store Store[V], addresses []Address[V], opts Options, save Saver[V]) Result[V] {
	return run(nil, store, addresses, opts, save)
}

// Plan decides every address of a store as Run does, and writes nothing.
func Plan[V any](store Store[V], addresses []Address[V], opts Options) []Decided[V] {
	return decideAll(store, addresses, opts)
}

// cut stops a run at a point when it returns true; tests use it to cut a run off.
type cut func(Point) bool

func run[V any](stop cut, store Store[V], addresses []Address[V], opts Options, save Saver[V]) Result[V] {
	decided := decideAll(store, addresses, opts)
	held, settled := heldRecords(Kind[V](store), decided)
	records, claimed := claims(held, decided)
	claimed = claimed || settled
	if claimed {
		if err := saveRecords(save, records); err != nil {
			return failed(decided, Failed, err)
		}
	}
	if stop != nil && stop(Claimed) {
		return Result[V]{Decided: decided}
	}
	if err := write(store, decided); err != nil {
		outcome := Failed
		if errors.Is(err, ErrChanged) {
			outcome = Raced
		}
		if claimed {
			// Records that could not be put back are the worse news: they may hold a pending
			// value for a write that did not happen, so this is no longer a race to retry.
			if restore := save(held); restore != nil {
				outcome, err = Failed, fmt.Errorf("put the records back after %s: %w", err.Error(), restore)
			}
		}
		return failed(decided, outcome, err)
	}
	if stop != nil && stop(Written) {
		return Result[V]{Decided: decided}
	}
	var err error
	if based(store, records, decided) {
		err = saveRecords(save, records)
	}
	if stop != nil {
		stop(Based)
	}
	return Result[V]{Decided: decided, Err: err}
}

// heldRecords are the records the run found, each pending value settled, and whether any record
// had one, which makes the records worth saving although nothing else changes.
func heldRecords[V any](kind Kind[V], decided []Decided[V]) (Records[V], bool) {
	held, settled := Records[V]{}, false
	for _, d := range decided {
		if d.Record != nil {
			held[d.Key] = *settle(kind, d.Record, d.Live)
			settled = settled || d.Record.Pending != nil
		}
	}
	return held, settled
}

func saveRecords[V any](save Saver[V], records Records[V]) error {
	if err := save(records); err != nil {
		return fmt.Errorf("save the records: %w", err)
	}
	return nil
}

// claims are the records with the claims of the decisions added: before, saved before the write,
// and the value each declared write is about to put there. They are saved also when they hold
// nothing new but the store writes, so a store whose records cannot be saved changes nothing and
// its base never falls behind what it holds.
func claims[V any](held Records[V], decided []Decided[V]) (Records[V], bool) {
	records, claimed := maps.Clone(held), false
	for _, d := range decided {
		claimed = claimed || d.Writes
		if d.Claim != nil {
			records[d.Key], claimed = *d.Claim, true
		}
		if d.Want.declared && d.Writes {
			record := records[d.Key]
			record.Pending = &d.Write
			records[d.Key] = record
		}
	}
	return records, claimed
}

// based sets base and drops the records the decisions drop, after the write, and says whether
// any record changed.
func based[V any](kind Kind[V], records Records[V], decided []Decided[V]) bool {
	changed := false
	for _, d := range decided {
		if d.Drop {
			delete(records, d.Key)
			changed = true
		}
		record, ok := records[d.Key]
		if !ok {
			continue
		}
		if d.updatePolicy(&record) {
			changed = true
		}
		if record.Pending != nil {
			record.Pending = nil
			changed = true
		}
		if d.Rebase && !kind.Equal(record.Base, d.Base) {
			record.Base = d.Base
			changed = true
		}
		records[d.Key] = record
	}
	return changed
}

// decideAll decides the addresses no longer declared first, then the rest in order, staging
// each write so the next address sees the store as it will be.
func decideAll[V any](store Store[V], addresses []Address[V], opts Options) []Decided[V] {
	decided := make([]Decided[V], 0, len(addresses))
	for _, declaring := range []bool{false, true} {
		for _, a := range addresses {
			if a.Want.declared != declaring {
				continue
			}
			live, blocked := store.Look(a.Key)
			d := Decided[V]{Address: a, Live: live}
			if declaring && blocked {
				d.Blocked, d.Decision = true, Decision[V]{Outcome: InTheWay}
				decided = append(decided, d)
				continue
			}
			consent := Consent{Yes: a.Yes != nil && store.Equal(*a.Yes, live), Overwrite: opts.Overwrite || opts.Gone && !a.Sync, Gone: opts.Gone}
			d.Decision = a.Decide(store, live, consent)
			if d.Writes {
				store.Stage(a.Key, d.Write)
			}
			decided = append(decided, d)
		}
	}
	return decided
}

// Decide applies the address policy to the observed value.
func (a Address[V]) Decide(kind Kind[V], live V, consent Consent) Decision[V] {
	if a.Want.Released() && a.KeepOnRelease {
		return Decision[V]{Outcome: Released, Drop: true}
	}
	if a.Initial {
		if a.Record != nil && (a.Record.Pending == nil || !kind.Equal(live, kind.Nothing())) {
			return Decision[V]{Outcome: Settled}
		}
		if !kind.Equal(live, kind.Nothing()) {
			return Decision[V]{Outcome: FoundAsDeclared, Claim: &Record[V]{}}
		}
	}
	a.Record = settle(kind, a.Record, live)
	if a.Sync && a.Record != nil && !consent.Overwrite {
		return a.synced(kind, live, consent)
	}
	if a.Enforce && a.Record != nil {
		return a.enforced(kind, live, consent)
	}
	return Decide(kind, a.Record, live, a.Want, consent)
}

// write writes the store when any address has something to write.
func write[V any](store Store[V], decided []Decided[V]) error {
	for _, d := range decided {
		if d.Writes {
			return store.Write()
		}
	}
	return nil
}

// failed marks every address the run would have changed with outcome: nothing of it changed.
func failed[V any](decided []Decided[V], outcome Outcome, err error) Result[V] {
	out := make([]Decided[V], len(decided))
	for i, d := range decided {
		if d.Writes || d.Claim != nil || d.Drop || d.Rebase {
			d.Decision = Decision[V]{Outcome: outcome}
		}
		out[i] = d
	}
	return Result[V]{Decided: out, Err: err}
}

func (a Address[V]) enforced(kind Kind[V], live V, consent Consent) Decision[V] {
	if consent.Yes && (!a.Enforce || !a.Record.Enforced) {
		return Decide(kind, nil, live, a.Want, consent)
	}
	if a.Enforce && a.Record.Enforced {
		consent.Overwrite = true
	} else if !kind.Equal(live, a.Record.Base) && !kind.Equal(live, a.Want.value) && !consent.Overwrite {
		return Decision[V]{Outcome: InTheWay}
	}
	return Decide(kind, a.Record, live, a.Want, consent)
}

func (d Decided[V]) updatePolicy(r *Record[V]) bool {
	if !d.Want.declared {
		return false
	}
	accepted := d.Writes || d.Outcome == FoundAsDeclared || d.Outcome == Settled
	enforced, synced := d.Enforce && (accepted || r.Enforced), d.Sync && (accepted || r.Synced)
	if r.Enforced == enforced && r.Synced == synced {
		return false
	}
	r.Enforced, r.Synced = enforced, synced
	return true
}

func (a Address[V]) synced(kind Kind[V], live V, consent Consent) Decision[V] {
	if !a.Record.Synced {
		return a.enforced(kind, live, consent)
	}
	if !kind.Equal(live, a.Record.Base) && !kind.Equal(live, a.Want.value) && !kind.Equal(a.Want.value, a.Record.Base) {
		return Decision[V]{Outcome: Conflict}
	}
	return Decide(kind, a.Record, live, a.Want, consent)
}
