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
		{">=0.6.1", "0.6.1", config.PinSatisfied},
		{">=0.9.0", "0.10.0 (commit abc)", config.PinSatisfied},
		{">=0.6.1", "1.0.0", config.PinSatisfied},
		{">=0.6.1", "0.6.0", config.PinTooOld},
		{">=0.10.0", "0.9.9", config.PinTooOld},
		{">=0.6.1", "dev", config.PinDev},
		{">=0.6", "0.7.0", config.PinMismatch},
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
	if rig, err := config.ParseRig([]byte("rig: \">=0.6.1\"\n")); err != nil || rig.Pin != ">=0.6.1" {
		t.Fatalf("rig: \">=0.6.1\" read as %q, %v", rig.Pin, err)
	}
	for text, pin := range map[string]config.Pin{"rig: \">= 0.6.1\"\n": ">= 0.6.1", "rig: \">=v0.6.1\"\n": ">=v0.6.1", "rig: \">=\"\n": ">=", "rig: v0.6.1\n": "v0.6.1", "rig: \">=0.6\"\n": ">=0.6", "rig: latest\n": "latest", "rig: 1.0\n": "1.0", "rig:\n": "", "rig: [0.6.1]\n": "[0.6.1]", "rig: {release: \"0.7.0\"}\n": "{release: \"0.7.0\"}"} {
		rig, err := config.ParseRig([]byte("sync:\n  branch: main\n" + text))
		var problems config.Errors
		if !errors.As(err, &problems) || problems[0].Line != 3 || rig.Pin != pin {
			t.Errorf("%q: pin %q, %v; want pin %q and a problem on line 3", text, rig.Pin, err, pin)
		}
	}
}

func TestWithPinChangesOnlyTheRigLine(t *testing.T) {
	for _, tc := range []struct{ name, data, want string }{
		{"added at the end", "# settings\nsync:\n  branch: main\n", "# settings\nsync:\n  branch: main\nrig: \"0.7.0\"\n"},
		{"added after a last line without a line break", "sync: {branch: main}", "sync: {branch: main}\nrig: \"0.7.0\"\n"},
		{"added with CRLF", "# settings\r\nsync:\r\n  branch: main\r\n", "# settings\r\nsync:\r\n  branch: main\r\nrig: \"0.7.0\"\r\n"},
		{"replaced with its comment", "rig: 0.6.1 # the fleet\r\n\r\nsync: {}\r\n", "rig: \"0.7.0\" # the fleet\r\n\r\nsync: {}\r\n"},
		{"into an empty file", "", "rig: \"0.7.0\"\n"},
	} {
		got, err := config.WithPin([]byte(tc.data), "0.7.0")
		if err != nil || string(got) != tc.want {
			t.Errorf("%s: %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
	for _, data := range []string{"rig:\n  0.6.1\n", "rig: >-\n  0.6.1\n", "{sync: {branch: main}}\n"} {
		if got, err := config.WithPin([]byte(data), "0.7.0"); err == nil {
			t.Errorf("%q was rewritten as %q", data, got)
		}
	}
}
