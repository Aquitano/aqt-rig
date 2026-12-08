package config

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Releases is where aqt-rig's releases are published.
const Releases = "https://github.com/Aquitano/aqt-rig/releases"

// Pin is the release rig.yaml's rig: key names: the one aqt-rig every machine applies the repo
// with. Empty pins nothing. A pin this release cannot read, such as one a newer release wrote, is
// no release it is, so it holds every run back.
type Pin string

type PinVerdict string

const (
	Unpinned    PinVerdict = "unpinned"
	PinMatches  PinVerdict = "matches"
	PinMismatch PinVerdict = "mismatch"
	// PinDev is a build that is no release, which applies with a warning.
	PinDev PinVerdict = "dev"
)

type PinCheck struct {
	Verdict PinVerdict
	Want    Pin
	// Have is the release this aqt-rig is, empty for a dev build.
	Have string
}

// CheckPin judges pin against the release whose --version prints versionLine.
func CheckPin(pin Pin, versionLine string) PinCheck {
	c := PinCheck{Want: pin, Have: ReleaseVersion(versionLine)}
	switch {
	case pin == "":
		c.Verdict = Unpinned
	case c.Have == "":
		c.Verdict = PinDev
	case string(pin) == c.Have:
		c.Verdict = PinMatches
	default:
		c.Verdict = PinMismatch
	}
	return c
}

var exactVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// ParsePin reads text as a pin, which names one release as MAJOR.MINOR.PATCH.
func ParsePin(text string) (Pin, error) {
	switch {
	case text == "":
		return "", errors.New("needs a release, such as 0.6.1")
	case !exactVersion.MatchString(text):
		return "", fmt.Errorf("%s is not one release, such as 0.6.1: no v, no range and no latest", text)
	}
	return Pin(text), nil
}

// ReleaseVersion is the version of the GitHub release whose --version prints versionLine, or "" for
// a build that is none, such as dev or a version with a suffix.
func ReleaseVersion(versionLine string) string {
	version, _, _ := strings.Cut(versionLine, " ")
	if !exactVersion.MatchString(version) {
		return ""
	}
	return version
}

// Held says why a mismatch holds a run back. It names no command, since status --json carries it.
func (c PinCheck) Held() string {
	if !exactVersion.MatchString(string(c.Want)) {
		return fmt.Sprintf("the repo pins %s, which release %s cannot read; fix rig: in rig.yaml, or install the release that wrote it", c.Want, c.Have)
	}
	return fmt.Sprintf("the repo pins release %s and this is release %s; install %[1]s and turn the timer on again, so it runs %[1]s", c.Want, c.Have)
}

// Install says how to install the pinned release, and is empty for a pin this release cannot read.
func (p Pin) Install() string {
	if !exactVersion.MatchString(string(p)) {
		return ""
	}
	return fmt.Sprintf("install it with mise use -g github:Aquitano/aqt-rig@%s or from %s/tag/v%[1]s, then run aqt-rig timer on, since the timer keeps running the binary it was turned on with", p, Releases)
}

func (c PinCheck) DevWarning() string {
	return fmt.Sprintf("the repo pins release %s and this is a dev build, which applies anyway", c.Want)
}
