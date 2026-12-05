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

func TestAMissingToolWithoutADownloadSaysToInstallItAnotherWay(t *testing.T) {
	downloads := Downloads("windows", "arm64")
	if got := missingHint(Varlock, true, false, downloads); !strings.Contains(got, "no download of varlock for this machine") || !strings.Contains(got, "with mise") {
		t.Errorf("varlock on windows arm64: %q", got)
	}
	if got := missingHint(Sops, true, false, downloads); got != "aqt-rig init downloads one when it sets up this checkout" {
		t.Errorf("sops on windows arm64: %q", got)
	}
	if got := missingHint(Varlock, false, false, downloads); got != "" {
		t.Errorf("varlock for a repo that does not need it: %q", got)
	}
	if got := missingHint(Varlock, true, true, downloads); !strings.Contains(got, "put varlock "+varlockVersion+" itself on the tool path") || strings.Contains(got, "with mise") {
		t.Errorf("varlock for a 1Password repo on windows arm64: %q", got)
	}
}
