package config_test

import (
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
)

// FuzzParseValue reads any JSON that rig.ts hands back as a value of the plan, and the JSON of a
// value without references reads back as the same value.
func FuzzParseValue(f *testing.F) {
	f.Add(`{"a": [1, 2.50, "x"], "b": {"$rig": {"var": "NAME", "or": {"$rig": {"fact": "home"}}}}}`)
	f.Add(`{"$rig": {"fmt": ["a", {"$rig": {"secret": "TOKEN"}}, 1e3]}}`)
	f.Add(`{"$rig": {"var": 1}, "x": null}`)
	f.Fuzz(func(t *testing.T, raw string) {
		v, err := config.ParseValue([]byte(raw))
		if err != nil {
			return
		}
		refs := v.Refs()
		_ = v.Shape()
		_ = v.Leaves()
		_ = v.String()
		if len(refs) > 0 {
			return
		}
		again, err := config.ParseValue([]byte(v.JSON()))
		if err != nil {
			t.Fatalf("ParseValue(%q) gave %s, which does not read back: %v", raw, v.JSON(), err)
		}
		if again.JSON() != v.JSON() {
			t.Fatalf("ParseValue(%q) gave %s, which reads back as %s", raw, v.JSON(), again.JSON())
		}
	})
}

// FuzzParseRig reads any rig.yaml, as a commit a push sends holds it, without a panic.
func FuzzParseRig(f *testing.F) {
	f.Add([]byte("skills:\n  source: skills/\nhooks:\n  pre-push: true\nsync:\n  commit: [a]\nupgrade:\n  every: 7d\n"))
	f.Add([]byte("a: &x 1\nb: *x\n<<: {c: 1}\n---\nd: 2\n"))
	f.Fuzz(func(_ *testing.T, data []byte) {
		_, _ = config.ParseRig(data)
	})
}
