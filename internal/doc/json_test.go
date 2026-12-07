package doc

import "testing"

func FuzzJSON(f *testing.F) { fuzzFormat(f, JSON) }

func TestJSONRefuses(t *testing.T) {
	t.Parallel()
	refuses(t, JSON, `{"a": 1}`, Change{Path{"a", "b"}, text("x")})
	refuses(t, JSON, `{"a": `, Change{Path{"a"}, nil})
	broken(t, JSON, `{"a": }`, `[1]`, `{"a": 1} x`, `{"a": 1, "a": 2}`)
}

func FuzzJSONGiveBack(f *testing.F) { fuzzGiveBack(f, JSON) }
