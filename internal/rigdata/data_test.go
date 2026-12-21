package rigdata_test

import (
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/rigdata"
)

func TestUnsafeNumberPointsAtTheOriginalLine(t *testing.T) {
	t.Parallel()
	for name, content := range map[string]string{
		"prefs.json": "{\n  \"ids\": [1,\n    9007199254740993]\n}",
		"prefs.toml": "[app]\nids = [0x10,\n  0x20_0000_0000_0000]\n",
		"prefs.yaml": "ids:\n  - 1\n  - -9007199254740992\n",
	} {
		if _, err := rigdata.Parse(name, []byte(content)); err == nil || !strings.Contains(err.Error(), "safe range") || rigdata.Line(err) != 3 {
			t.Errorf("%s: expected unsafe number on line 3, got %v on line %d", name, err, rigdata.Line(err))
		}
	}
}
