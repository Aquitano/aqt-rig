package doc

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestRigDesignRustDocuments(t *testing.T) {
	for name, format := range map[string]Format{"settings": JSON, "codex": TOML, "tables-only": TOML} {
		t.Run(name, func(t *testing.T) {
			got := readFile(t, filepath.Join(os.Getenv("RIG_PROBE"), name+".rust."+string(format)))
			want := readFile(t, filepath.Join("testdata", string(format), name+".want."+string(format)))
			a, err := Parse(format, got)
			if err != nil {
				t.Fatal(err)
			}
			b, err := Parse(format, want)
			if err != nil {
				t.Fatal(err)
			}
			if !Equal(a, b) {
				t.Fatalf("%s changed the document contents", name)
			}
			t.Logf("%s: same tree, identical bytes = %t", name, bytes.Equal(got, want))
		})
	}
}
