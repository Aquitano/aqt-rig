package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// A machine of fake stores: each store maps an address to a value,
// and absent is a value no store holds.

const absent = "\x00absent"

const (
	npmrc = "file:~/.npmrc"
	zshrc = "link:~/.zshrc"
	toml  = "file:~/.codex/config.toml"
	dead  = "-> (dead)"
)

func linkTo(to string) string { return "-> " + to }

type fakeKind string

func (k fakeKind) Equal(a, b string) bool { return a == b }
func (k fakeKind) Nothing() string        { return absent }
func (k fakeKind) Orphan(live string) bool {
	return k == "link" && (live == dead || strings.HasPrefix(live, "-> repo/"))
}

type store struct {
	fakeKind
	data   map[string]string
	writes int
	// seen is what Look first found at each address, staged what the run will write, in order.
	seen   map[string]string
	staged []string
	next   map[string]string
	fail   bool
	// between runs before the write compares again, as an app writing during the run.
	between func()
}

func (s *store) read(address string) string {
	if v, ok := s.data[address]; ok {
		return v
	}
	return absent
}

func (s *store) Look(address string) (string, bool) {
	if v, ok := s.next[address]; ok {
		return v, false
	}
	v := s.read(address)
	s.seen[address] = v
	return v, false
}

func (s *store) Stage(address, value string) {
	s.next[address] = value
	s.staged = append(s.staged, address)
}

func (s *store) Write() error {
	if s.between != nil {
		s.between()
	}
	if s.fail {
		return errors.New("disk full")
	}
	for _, address := range s.staged {
		if seen, ok := s.seen[address]; ok && s.read(address) != seen {
			return ErrChanged
		}
	}
	for _, address := range s.staged {
		if v := s.next[address]; v == absent {
			delete(s.data, address)
		} else {
			s.data[address] = v
		}
	}
	s.writes++
	return nil
}

type key struct{ store, address string }

type machine struct {
	stores  map[string]*store
	records map[key]Record[string]
}

func newMachine() *machine {
	return &machine{stores: map[string]*store{}, records: map[key]Record[string]{}}
}

func (m *machine) store(name string) *store {
	if m.stores[name] == nil {
		kind, _, _ := strings.Cut(name, ":")
		m.stores[name] = &store{fakeKind: fakeKind(kind), data: map[string]string{}}
	}
	return m.stores[name]
}

func (m *machine) get(name, address string) string { return m.store(name).read(address) }

// put is what an app does: change a store outside aqt-rig.
func (m *machine) put(name, address, value string) {
	if value == absent {
		delete(m.store(name).data, address)
	} else {
		m.store(name).data[address] = value
	}
}

func (m *machine) before(name, address string) string {
	if r, ok := m.records[key{name, address}]; ok {
		return r.Before
	}
	return "nothing"
}

func (m *machine) snapshot() string {
	type s struct {
		Data   map[string]string
		Writes int
	}
	stores := map[string]s{}
	for name, st := range m.stores {
		stores[name] = s{st.data, st.writes}
	}
	records := map[string]Record[string]{}
	for k, r := range m.records {
		records[k.store+" "+k.address] = r
	}
	data, _ := json.Marshal([]any{stores, records})
	return string(data)
}

// decl is one line of a plan: a value at an address, under conditions on values of the machine.
type decl struct {
	store, address, value string
	// ref names the value of the machine the address takes instead of value.
	ref  string
	when map[string]string
}

const invalid = "\x00invalid"

// resolve is the wanted value of each declared address, after every condition is decided.
func resolve(plan []decl, values map[string]string) map[key]Want[string] {
	known := func(name string) (string, bool) {
		v, ok := values[name]
		return v, ok && v != invalid
	}
	desired := map[key]Want[string]{}
	for _, d := range plan {
		holds, undecided := true, false
		for name, literal := range d.when {
			v, ok := known(name)
			switch {
			case !ok:
				undecided = true
			case v != literal:
				holds = false
			}
		}
		if !holds {
			continue
		}
		value, ok := d.value, true
		if d.ref != "" {
			value, ok = known(d.ref)
		}
		if undecided || !ok {
			desired[key{d.store, d.address}] = Wait[string]()
			continue
		}
		desired[key{d.store, d.address}] = Declare(value)
	}
	return desired
}

type event struct {
	store, address string
	outcome        Outcome
}

type report struct {
	events []event
	cut    bool
}

func (r report) of(o Outcome) []key {
	var out []key
	for _, e := range r.events {
		if e.outcome == o {
			out = append(out, key{e.store, e.address})
		}
	}
	return out
}

// outcome is the outcome of an address of ~/.npmrc, the one store the scenarios ask about.
func (r report) outcome(address string) Outcome {
	for _, e := range r.events {
		if e.store == npmrc && e.address == address {
			return e.outcome
		}
	}
	return 0
}

// render is what a person sees: stores, addresses and outcomes, never a value.
func (r report) render() string {
	var lines []string
	for _, e := range r.events {
		lines = append(lines, fmt.Sprintf("%s %s: %s", e.store, e.address, e.outcome))
	}
	if r.cut {
		lines = append(lines, "run cut off")
	}
	return strings.Join(lines, "\n")
}

// status is what status --json shows: the managed addresses.
func (m *machine) status() string {
	var managed []string
	for k := range m.records {
		managed = append(managed, k.store+" "+k.address)
	}
	slices.Sort(managed)
	data, _ := json.Marshal(map[string][]string{"managed": managed})
	return string(data)
}

type options struct {
	attended, yes bool
	overwrite     []string
	crashAt       Point
	fail          []string
	between       func(*machine)
}

// apply runs the engine over every store of the machine with a record or a declared address.
func (m *machine) apply(r rules, desired map[key]Want[string], o options) report {
	byStore := map[string]map[string]Want[string]{}
	add := func(k key, w Want[string]) {
		if byStore[k.store] == nil {
			byStore[k.store] = map[string]Want[string]{}
		}
		byStore[k.store][k.address] = w
	}
	for k := range m.records {
		if _, ok := desired[k]; !ok {
			add(k, Release[string]())
		}
	}
	for k, w := range desired {
		add(k, w)
	}
	names := slices.Sorted(maps.Keys(byStore))
	for _, name := range names {
		st := m.store(name)
		st.seen, st.next, st.staged, st.fail, st.between = map[string]string{}, map[string]string{}, nil, slices.Contains(o.fail, name), nil
	}
	if o.between != nil && len(names) > 0 {
		// The first store written runs it, after the run read every store.
		m.store(names[0]).between = func() { o.between(m) }
	}
	var rep report
	for _, name := range names {
		st := m.store(name)
		var addresses []Address[string]
		for _, address := range slices.Sorted(maps.Keys(byStore[name])) {
			a := Address[string]{Key: address, Want: byStore[name][address]}
			if record, ok := m.records[key{name, address}]; ok {
				a.Record = &record
			}
			if o.yes {
				// A yes covers what the question saw, which is what the store holds now.
				seen := st.read(address)
				a.Yes = &seen
			}
			addresses = append(addresses, a)
		}
		save := func(records Records[string]) error {
			for k := range m.records {
				if k.store == name {
					delete(m.records, k)
				}
			}
			for address, record := range records {
				m.records[key{name, address}] = record
			}
			return nil
		}
		stop := func(p Point) bool {
			if p == o.crashAt {
				rep.cut = true
			}
			return rep.cut
		}
		opts := Options{Overwrite: slices.Contains(o.overwrite, name)}
		decided := run(r, stop, Store[string](st), addresses, opts, save).Decided
		for _, d := range decided {
			if !d.Outcome.Quiet() {
				rep.events = append(rep.events, event{name, d.Key, d.Outcome})
			}
		}
		if rep.cut {
			break
		}
	}
	return rep
}
