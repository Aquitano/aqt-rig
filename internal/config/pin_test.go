package config_test

import (
	"errors"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
)

func TestTheVerdictOnAPinComparesReleasesAndLetsADevBuildThrough(t *testing.T) {
	for _, tc := range []struct {
		pin       config.Pin
		described string
		want      config.PinVerdict
	}{
		{"", "0.6.0 (commit abc)", config.Unpinned},
		{"", "dev", config.Unpinned},
		{"0.6.1", "0.6.1 (commit abc, built 2026-12-01)", config.PinMatches},
		{"0.6.1", "0.6.0", config.PinMismatch},
		{"0.6.1", "0.7.0", config.PinMismatch},
		{"0.6.1", "dev (commit abc)", config.PinDev},
		{"0.6.1", "0.6.1-rc.1", config.PinDev},
		{"0.6.1", "", config.PinDev},
		{"0.7.0-rc.1", "0.7.0", config.PinMismatch},
	} {
		if got := config.CheckPin(tc.pin, tc.described); got.Verdict != tc.want {
			t.Errorf("pin %q on %q: %s, want %s", tc.pin, tc.described, got.Verdict, tc.want)
		}
	}
}

func TestRigYAMLPinsOneExactReleaseAndKeepsOneItCannotRead(t *testing.T) {
	rig, err := config.ParseRig([]byte("rig: \"0.6.1\"\n"))
	if err != nil || rig.Pin != "0.6.1" {
		t.Fatalf("rig: \"0.6.1\" read as %q, %v", rig.Pin, err)
	}
	for text, pin := range map[string]config.Pin{"rig: v0.6.1\n": "v0.6.1", "rig: \">=0.6\"\n": ">=0.6", "rig: latest\n": "latest", "rig: 1.0\n": "1.0", "rig:\n": "", "rig: [0.6.1]\n": "[0.6.1]", "rig: {release: \"0.7.0\"}\n": "{release: \"0.7.0\"}"} {
		rig, err := config.ParseRig([]byte("sync:\n  branch: main\n" + text))
		var problems config.Errors
		if !errors.As(err, &problems) || problems[0].Line != 3 || rig.Pin != pin {
			t.Errorf("%q: pin %q, %v; want pin %q and a problem on line 3", text, rig.Pin, err, pin)
		}
	}
}
