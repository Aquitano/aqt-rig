package generated_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/generated"
)

// A seed-driven check of the three-way rules on JSON files: a random base, an app's changes to
// it and a template's changes to it, checked against a second, plain implementation of the
// rules. A value the app changed must be in the result, whatever the template did.
//
//	AQT_FUZZ_SEEDS=200000 go test ./internal/generated -run TestFuzzMerge -count=1

var mergeKeys = []string{"a", "b", "c", "d", "e"}

var mergeNumbers = []string{
	"1", "1.0", "1.00", "1e0", "9007199254740992", "9007199254740993", "100", "1e2", "1E2", "0.1", "0.10000000000000001",
	"-0", "0", "0.0", "1e400", "2e400", "123456789012345678901234567890", "123456789012345678901234567891", "-1", "1e-400", "2e-400",
}

type mergeGen struct {
	rng *rand.Rand
	n   int
}

func (g *mergeGen) value(depth int) any {
	switch n := g.rng.IntN(12); {
	case n < 3:
		g.n++
		return fmt.Sprintf("s%d", g.rng.IntN(4))
	case n < 6:
		return json.Number(mergeNumbers[g.rng.IntN(len(mergeNumbers))])
	case n == 6:
		return g.rng.IntN(2) == 0
	case n == 7:
		return nil
	case n == 8:
		return []any{g.value(2), g.value(2)}
	case n == 9:
		return map[string]any{}
	}
	if depth >= 2 {
		return "leaf"
	}
	object := map[string]any{}
	for range g.rng.IntN(4) {
		object[mergeKeys[g.rng.IntN(len(mergeKeys))]] = g.value(depth + 1)
	}
	return object
}

func clone(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, child := range v {
			out[k] = clone(child)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = clone(child)
		}
		return out
	}
	return v
}

// mutate changes a few values anywhere in the object, as an app or a template edit would.
func (g *mergeGen) mutate(v any) any {
	object, ok := v.(map[string]any)
	if !ok {
		return g.value(0)
	}
	for range g.rng.IntN(4) {
		key := mergeKeys[g.rng.IntN(len(mergeKeys))]
		child, has := object[key]
		switch n := g.rng.IntN(10); {
		case n < 2:
			delete(object, key)
		case n < 5 && has:
			object[key] = g.mutate(child)
		default:
			object[key] = g.value(1)
		}
	}
	return object
}

func text(v any, rng *rand.Rand) string {
	var data []byte
	if rng.IntN(2) == 0 {
		data, _ = json.Marshal(v)
	} else {
		data, _ = json.MarshalIndent(v, "", "\t")
	}
	return string(data)
}

func parse(t *testing.T, s string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("the result is not JSON: %v\n%s", err, s)
	}
	return v
}

type absent struct{}

// same compares two values by what they mean: a number by its exact value.
func same(a, b any) bool {
	switch a := a.(type) {
	case json.Number:
		other, ok := b.(json.Number)
		if !ok {
			return false
		}
		x, okX := new(big.Rat).SetString(string(a))
		y, okY := new(big.Rat).SetString(string(other))
		return okX && okY && x.Cmp(y) == 0
	case map[string]any:
		other, ok := b.(map[string]any)
		if !ok || len(a) != len(other) {
			return false
		}
		for k, child := range a {
			if o, has := other[k]; !has || !same(child, o) {
				return false
			}
		}
		return true
	case []any:
		other, ok := b.([]any)
		if !ok || len(a) != len(other) {
			return false
		}
		for i := range a {
			if !same(a[i], other[i]) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(a, b)
}

func child(v any, key string) any {
	if object, ok := v.(map[string]any); ok {
		if c, has := object[key]; has {
			return c
		}
	}
	return absent{}
}

func isObject(v any) bool {
	_, ok := v.(map[string]any)
	return ok
}

// check walks the three versions and the result together and returns what is wrong.
func check(base, live, rendered, out any, path string) []string {
	if isObject(base) && isObject(live) && isObject(rendered) {
		if !isObject(out) {
			return []string{fmt.Sprintf("LOST %s: the result holds no object there", path)}
		}
		keys := map[string]bool{}
		for _, v := range []any{base, live, rendered, out} {
			for k := range v.(map[string]any) {
				keys[k] = true
			}
		}
		var wrong []string
		for _, k := range slices.Sorted(maps.Keys(keys)) {
			wrong = append(wrong, check(child(base, k), child(live, k), child(rendered, k), child(out, k), path+"."+k)...)
		}
		return wrong
	}
	switch {
	case !same(live, base) && !same(out, live):
		return []string{fmt.Sprintf("LOST %s: the app changed %v to %v, the result holds %v (template %v)", path, base, live, out, rendered)}
	case reflect.DeepEqual(live, base) && !same(out, rendered):
		return []string{fmt.Sprintf("STUCK %s: only the template changed %v to %v, the result holds %v", path, base, rendered, out)}
	}
	return nil
}

func TestFuzzMerge(t *testing.T) {
	count, start := uint64(2000), uint64(1)
	if n, err := strconv.ParseUint(os.Getenv("AQT_FUZZ_SEEDS"), 10, 64); err == nil {
		count = n
	}
	if n, err := strconv.ParseUint(os.Getenv("AQT_FUZZ_SEED"), 10, 64); err == nil {
		start = n
	}
	states := map[generated.State]int{}
	shown := map[string]int{}
	for seed := start; seed < start+count; seed++ {
		g := &mergeGen{rng: rand.New(rand.NewPCG(seed, 7))}
		base := g.value(0)
		if g.rng.IntN(10) > 0 {
			base = map[string]any{"a": g.value(1), "b": g.value(1), "c": g.value(1)}
		}
		live, rendered := clone(base), clone(base)
		if g.rng.IntN(5) > 0 {
			live = g.mutate(live)
		}
		if g.rng.IntN(5) > 0 {
			rendered = g.mutate(rendered)
		}
		in := generated.Input{JSON: true, HasLive: true, HasBase: true, Base: text(base, g.rng), Live: text(live, g.rng), Rendered: text(rendered, g.rng)}
		out := generated.Decide(in)
		states[out.State]++
		if out.Err != nil {
			continue
		}
		result := live
		if out.Write {
			result = parse(t, out.Content)
		}
		for _, problem := range check(base, live, rendered, result, "") {
			kind, _, _ := strings.Cut(problem, " ")
			if shown[kind]++; shown[kind] <= 8 {
				t.Errorf("seed %d, state %d: %s\n  base     %s\n  live     %s\n  rendered %s\n  result   %s", seed, out.State, problem,
					oneLine(in.Base), oneLine(in.Live), oneLine(in.Rendered), oneLine(out.Content))
			}
		}
	}
	t.Logf("states reached: %v; problems: %v", states, shown)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
