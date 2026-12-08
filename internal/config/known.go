package config

import (
	"bytes"
	"encoding/json/jsontext"
	"slices"
	"strings"
)

// Known is what this machine knows of the values a plan names: the values Varlock gave, the facts
// of the machine, and which names are sensitive or cannot be used here.
type Known struct {
	// Values are the values Varlock gave, as text, and Raw the same as JSON, so a number stays a
	// number in a JSON file.
	Values map[string]string
	Raw    map[string]jsontext.Value
	Facts  map[Fact]string
	// Sensitive are the names Varlock reports as sensitive.
	Sensitive []string
	// Unavailable are names whose value cannot be used here; a call that uses one waits, even
	// where it gives a fallback.
	Unavailable []string
	// Unset are the optional names .env.schema declares that have no value here. A condition on
	// one does not hold, so a machine that leaves a value unset never waits for it.
	Unset []string
}

// Resolved is a value with every value of the machine filled in.
type Resolved struct {
	Value Value
	// Missing are the names a value waits for.
	Missing []string
	// Sensitive are the names it reads that Varlock reports as sensitive, which only a file's
	// content may take.
	Sensitive []string
}

func (r *Resolved) add(other Resolved) {
	r.Missing = appendNew(r.Missing, other.Missing...)
	r.Sensitive = appendNew(r.Sensitive, other.Sensitive...)
}

func appendNew(list []string, names ...string) []string {
	for _, name := range names {
		if !slices.Contains(list, name) {
			list = append(list, name)
		}
	}
	return list
}

// Resolve fills in every value of the machine in v. A value it cannot fill in is named in
// Missing, and stays a reference.
func (k Known) Resolve(v Value) Resolved {
	switch v.Kind {
	case List:
		out := Resolved{Value: Value{Kind: List, Items: make([]Value, len(v.Items))}}
		for i, item := range v.Items {
			r := k.Resolve(item)
			out.Value.Items[i] = r.Value
			out.add(r)
		}
		return out
	case Object:
		out := Resolved{Value: Value{Kind: Object, Members: make([]Member, len(v.Members))}}
		for i, m := range v.Members {
			r := k.Resolve(m.Value)
			out.Value.Members[i] = Member{m.Key, r.Value}
			out.add(r)
		}
		return out
	case Reference:
		return k.resolveRef(*v.Ref, v)
	case Literal:
	}
	return Resolved{Value: v}
}

func (k Known) resolveRef(ref Ref, v Value) Resolved {
	switch ref.Kind {
	case RefFact:
		return k.resolveFact(ref, v)
	case RefFmt:
		return k.resolveFmt(ref, v)
	case RefEnv:
	}
	return k.resolveValue(ref, v)
}

func (k Known) resolveFact(ref Ref, v Value) Resolved {
	value, ok := k.Facts[Fact(ref.Name)]
	switch {
	case !ok:
		return Resolved{Value: v, Missing: []string{"m." + ref.Name}}
	case Fact(ref.Name) == FactWSL:
		return Resolved{Value: Value{Kind: Literal, Raw: jsontext.Value(value)}}
	}
	return Resolved{Value: Text(value)}
}

// resolveFmt joins the parts of fmt, or keeps the reference while a part waits for a value.
func (k Known) resolveFmt(ref Ref, v Value) Resolved {
	var out Resolved
	var text strings.Builder
	for _, part := range ref.Parts {
		r := k.Resolve(part)
		out.add(r)
		text.WriteString(r.Value.plain())
	}
	if len(out.Missing) > 0 {
		out.Value = v
		return out
	}
	out.Value = Text(text.String())
	return out
}

// resolveValue resolves env.NAME, with the fallback of or for a declared value that is optional
// and unset here, and for nothing else.
func (k Known) resolveValue(ref Ref, v Value) Resolved {
	out := Resolved{Value: v}
	if slices.Contains(k.Sensitive, ref.Name) {
		out.Sensitive = []string{ref.Name}
	}
	if value, ok := k.Values[ref.Name]; ok && !slices.Contains(k.Unavailable, ref.Name) {
		if raw, ok := k.Raw[ref.Name]; ok {
			out.Value = Value{Kind: Literal, Raw: raw}
		} else {
			out.Value = Text(value)
		}
		return out
	}
	if ref.Or != nil && slices.Contains(k.Unset, ref.Name) && !slices.Contains(k.Unavailable, ref.Name) {
		fallback := k.Resolve(*ref.Or)
		fallback.Sensitive = appendNew(fallback.Sensitive, out.Sensitive...)
		return fallback
	}
	out.Missing = []string{ref.Name}
	return out
}

// plain is a resolved value as one word of text: a string as it is, anything else as JSON.
func (v Value) plain() string {
	if text, ok := v.Text(); ok {
		return text
	}
	return v.canonical()
}

// Plain is a resolved value as text, for a command or a text file.
func (r Resolved) Plain() string {
	return r.Value.plain()
}

// Decision is whether the conditions of a call hold on this machine.
type Decision int

const (
	Holds Decision = iota
	DoesNotHold
	// Undecided is a condition whose value is missing or cannot be used here.
	Undecided
	// Exposes is a condition that reads a sensitive value, which only a file's content may take:
	// the call fails before the value is compared.
	Exposes
)

// Decide says whether every condition holds. The one that does not hold, the names an undecided
// one waits for, or the sensitive names a condition reads, a fallback's included, come with it.
func (k Known) Decide(conditions []Condition) (Decision, Condition, []string) {
	var exposed []string
	for _, c := range conditions {
		exposed = appendNew(exposed, k.resolveRef(c.Ref, Value{Kind: Reference, Ref: &c.Ref}).Sensitive...)
	}
	if len(exposed) > 0 {
		return Exposes, Condition{}, exposed
	}
	var missing []string
	for _, c := range conditions {
		if c.Ref.Kind == RefEnv && c.Ref.Or == nil && slices.Contains(k.Unset, c.Ref.Name) && !slices.Contains(k.Unavailable, c.Ref.Name) {
			return DoesNotHold, c, nil
		}
		r := k.resolveRef(c.Ref, Value{Kind: Reference, Ref: &c.Ref})
		if len(r.Missing) > 0 {
			missing = appendNew(missing, r.Missing...)
			continue
		}
		if !sameLiteral(r.Value, c.Is) {
			return DoesNotHold, c, nil
		}
	}
	if len(missing) > 0 {
		return Undecided, Condition{}, missing
	}
	return Holds, Condition{}, nil
}

// ExposedError names the sensitive values a call puts outside a file's content, in a step's env or
// a condition, which the run refuses before anything of the call changes.
type ExposedError []string

func (e ExposedError) Error() string {
	problems := make([]string, len(e))
	for i, name := range e {
		problems[i] = "env." + name + " is sensitive, so it may go only into a file's content"
	}
	return strings.Join(problems, "; ")
}

// sameLiteral compares a value of the machine with what rig.ts compares it to. Varlock gives a
// number or a boolean as JSON, and a text value of an enum as a string, so text compares as
// text.
func sameLiteral(value, literal Value) bool {
	if bytes.Equal(value.Raw, literal.Raw) {
		return true
	}
	return value.plain() == literal.plain()
}
