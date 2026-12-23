package config

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Releases is where aqt-rig's releases are published.
const Releases = "https://github.com/Aquitano/aqt-rig/releases"

// Pin is what rig.yaml's rig: key says: one release every machine applies the repo with, such as
// 0.6.1, or the lowest release that may, such as >=0.6.1. Empty pins nothing. A pin this release
// cannot read, such as one a newer release wrote, is no release it is, so it holds every run back.
type Pin string

type PinVerdict string

const (
	Unpinned    PinVerdict = "unpinned"
	PinMatches  PinVerdict = "matches"
	PinMismatch PinVerdict = "mismatch"
	// PinSatisfied is a release at or above the minimum the repo pins.
	PinSatisfied PinVerdict = "satisfied"
	// PinTooOld is a release below the minimum the repo pins, which holds back as a mismatch does.
	PinTooOld PinVerdict = "too-old"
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
	minimum, isMinimum := pin.Minimum()
	switch {
	case pin == "":
		c.Verdict = Unpinned
	case c.Have == "":
		c.Verdict = PinDev
	case isMinimum && CompareReleases(c.Have, minimum) >= 0:
		c.Verdict = PinSatisfied
	case isMinimum:
		c.Verdict = PinTooOld
	case string(pin) == c.Have:
		c.Verdict = PinMatches
	default:
		c.Verdict = PinMismatch
	}
	return c
}

// Holds says whether the verdict holds a run back: this release is not the one the pin names, is
// below its minimum, or cannot read it.
func (v PinVerdict) Holds() bool {
	switch v {
	case PinMismatch, PinTooOld:
		return true
	case Unpinned, PinMatches, PinSatisfied, PinDev:
	}
	return false
}

// Met says whether this release is one the pin asks for, rather than one that gets by without a
// pin or as a dev build.
func (v PinVerdict) Met() bool {
	switch v {
	case PinMatches, PinSatisfied:
		return true
	case Unpinned, PinMismatch, PinTooOld, PinDev:
	}
	return false
}

// PinOf is the pin of the repo's rig.yaml, also when this release cannot read the rest of the file.
// It fails when it cannot tell whether the file pins a release.
func PinOf(repo string) (Pin, error) {
	rig, err := LoadRig(repo)
	if err == nil || rig.Pin != "" {
		return rig.Pin, nil
	}
	data, readErr := os.ReadFile(filepath.Join(repo, rigFile))
	var written map[string]any
	if readErr != nil || yaml.Unmarshal(data, &written) != nil {
		return "", err
	}
	if _, pinned := written["rig"]; pinned {
		return "", err
	}
	return "", nil
}

var exactVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// minimumPrefix marks a pin that names the lowest release that may apply the repo.
const minimumPrefix = ">="

// FirstMinimumRelease is the first release that reads a minimum pin. An earlier one holds back on
// it as on any pin it cannot read.
const FirstMinimumRelease = "0.6.0"

// ParsePin reads text as a pin: one release as MAJOR.MINOR.PATCH, or >= and the lowest one.
func ParsePin(text string) (Pin, error) {
	version, minimum := strings.CutPrefix(text, minimumPrefix)
	switch {
	case text == "":
		return "", errors.New("needs a release, such as 0.6.1")
	case !exactVersion.MatchString(version) && minimum:
		return "", fmt.Errorf("%s is no minimum release, such as >=0.6.1: >= and one release, with no v and no space", text)
	case !exactVersion.MatchString(version):
		return "", fmt.Errorf("%s is not one release, such as 0.6.1, or a minimum, such as >=0.6.1: no v, no other range and no latest", text)
	}
	return Pin(text), nil
}

// MinimumPin is the pin that lets release and every later one apply the repo.
func MinimumPin(release Pin) Pin {
	return minimumPrefix + release
}

// Minimum is the lowest release a minimum pin lets apply the repo, and whether p is one.
func (p Pin) Minimum() (string, bool) {
	version, minimum := strings.CutPrefix(string(p), minimumPrefix)
	return version, minimum && exactVersion.MatchString(version)
}

// Release is the one release p names, the lowest one for a minimum, or "" for a pin this release
// cannot read.
func (p Pin) Release() string {
	if version, ok := p.Minimum(); ok {
		return version
	}
	if exactVersion.MatchString(string(p)) {
		return string(p)
	}
	return ""
}

// Allows says whether release, written as MAJOR.MINOR.PATCH, meets the pin.
func (p Pin) Allows(release string) bool {
	return !CheckPin(p, release).Verdict.Holds()
}

// CompareReleases orders two releases written as MAJOR.MINOR.PATCH by their numbers.
func CompareReleases(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range as {
		x, _ := strconv.Atoi(as[i])
		y, _ := strconv.Atoi(bs[i])
		if x != y {
			return cmp.Compare(x, y)
		}
	}
	return 0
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

// Newer is the release to install when the pin holds this one back for being older: the one it
// names, or its minimum. It is "" when the pin allows this release, asks for an older one, or cannot
// be read.
func (c PinCheck) Newer() string {
	release := c.Want.Release()
	if !c.Verdict.Holds() || release == "" || CompareReleases(release, c.Have) <= 0 {
		return ""
	}
	return release
}

// Held says why the pin holds a run back. It names no command, since status --json carries it.
func (c PinCheck) Held() string {
	if minimum, ok := c.Want.Minimum(); ok {
		return fmt.Sprintf("the repo needs release %s or later and this is release %s; install %[1]s or a later release; a sync you then start by hand can move the timer to it, and if status still says the timer is outdated, turn it on again", minimum, c.Have)
	}
	if c.Want.Release() == "" {
		return fmt.Sprintf("the repo pins %s, which release %s cannot read; fix rig: in rig.yaml, or install the release that wrote it", c.Want, c.Have)
	}
	return fmt.Sprintf("the repo pins release %s and this is release %s; install %[1]s; a sync you then start by hand can move the timer to it, and if status still says the timer is outdated, turn it on again", c.Want, c.Have)
}

// Install says how to install a release the pin lets apply the repo, and is empty for a pin this
// release cannot read.
func (p Pin) Install() string {
	release := p.Release()
	if release == "" {
		return ""
	}
	latest := ""
	if _, minimum := p.Minimum(); minimum {
		latest = ", or without a version for the latest one"
	}
	return fmt.Sprintf("run aqt-rig self-upgrade %s%s, which installs it through mise and moves the timer to it; without mise, install it from %s/tag/v%[1]s; then run aqt-rig sync, and aqt-rig timer on if status still says the timer is outdated", release, latest, Releases)
}

func (c PinCheck) DevWarning() string {
	if minimum, ok := c.Want.Minimum(); ok {
		return fmt.Sprintf("the repo needs release %s or later and this is a dev build, which applies anyway", minimum)
	}
	return fmt.Sprintf("the repo pins release %s and this is a dev build, which applies anyway", c.Want)
}

// WithPin is rig.yaml's data with rig: set to pin and every other line as it was: it replaces a
// rig: line of its own, keeping its comment, or adds one at the end. It refuses a layout where
// that would change anything else.
func WithPin(data []byte, pin Pin) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", rigFile, err)
	}
	newline := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		newline = "\r\n"
	}
	entry := `rig: "` + string(pin) + `"`
	cannot := errors.New(rigFile + " is written in a way this edit cannot keep; write " + entry + " there yourself")
	var top *yaml.Node
	if len(doc.Content) > 0 {
		top = doc.Content[0]
		if top.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("%s holds no mapping to add rig: to", rigFile)
		}
	}
	out := slices.Clone(data)
	if len(out) > 0 && !bytes.HasSuffix(out, []byte("\n")) {
		out = append(out, newline...)
	}
	out = append(out, entry+newline...)
	for i := 0; top != nil && i+1 < len(top.Content); i += 2 {
		key, value := top.Content[i], top.Content[i+1]
		if key.Value != "rig" {
			continue
		}
		if key.Column != 1 || value.Line != key.Line || value.Kind != yaml.ScalarNode {
			return nil, cannot
		}
		lines := bytes.SplitAfter(slices.Clone(data), []byte("\n"))
		old := lines[key.Line-1]
		ending := old[len(bytes.TrimRight(old, "\r\n")):]
		if value.LineComment != "" {
			entry += " " + value.LineComment
		}
		lines[key.Line-1] = append([]byte(entry), ending...)
		out = bytes.Join(lines, nil)
		break
	}
	if !onlyPinChanged(data, out, pin) {
		return nil, cannot
	}
	return out, nil
}

func onlyPinChanged(before, after []byte, pin Pin) bool {
	var was, is map[string]any
	if yaml.Unmarshal(before, &was) != nil || yaml.Unmarshal(after, &is) != nil || is["rig"] != string(pin) {
		return false
	}
	delete(was, "rig")
	delete(is, "rig")
	return len(was) == 0 && len(is) == 0 || reflect.DeepEqual(was, is)
}
