package config

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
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
