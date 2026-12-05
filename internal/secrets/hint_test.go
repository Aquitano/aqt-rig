package secrets

import (
	"strings"
	"testing"
)

func TestTheInstallHintNamesInitOnlyWhereInitDownloadsTheTool(t *testing.T) {
	const hint = "aqt-rig init downloads one when it sets up this checkout"
	for _, tt := range []struct {
		name     string
		tool     Tool
		needed   bool
		platform string
		want     string
	}{
		{"varlock on windows amd64", Varlock, true, "windows/amd64", hint},
		{"varlock on windows arm64, which has no release", Varlock, true, "windows/arm64", ""},
		{"sops on windows arm64", Sops, true, "windows/arm64", hint},
		{"varlock for a repo without .env.schema", Varlock, false, "linux/amd64", ""},
	} {
		goos, goarch, _ := strings.Cut(tt.platform, "/")
		if got := installHint(tt.tool, tt.needed, Downloads(goos, goarch)); got != tt.want {
			t.Errorf("%s: installHint = %q, want %q", tt.name, got, tt.want)
		}
	}
}
