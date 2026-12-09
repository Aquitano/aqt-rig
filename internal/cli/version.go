package cli

import (
	"cmp"
	"regexp"
	"runtime/debug"
	"strings"
)

// Build is what a release stamps into the binary.
type Build struct {
	Version string
	Commit  string
	Date    string
}

// pseudo matches the version Go makes up for a commit without a tag, which says less than
// the commit itself.
var pseudo = regexp.MustCompile(`\d{14}-[0-9a-f]{12}`)

// Describe is the text of --version. What the release did not stamp comes from Go's build
// information: `go install` of a tag records the module version, and a build in a checkout
// records the commit and its time.
func Describe(b Build, info *debug.BuildInfo) string {
	found := readBuildInfo(info)
	b.Version = cmp.Or(b.Version, found.Version, "dev")
	b.Commit = cmp.Or(b.Commit, found.Commit)
	var details []string
	if b.Commit != "" {
		details = append(details, "commit "+b.Commit)
	}
	switch {
	case b.Date != "":
		details = append(details, "built "+b.Date)
	case found.Date != "":
		details = append(details, "committed "+found.Date)
	}
	if len(details) == 0 {
		return b.Version
	}
	return b.Version + " (" + strings.Join(details, ", ") + ")"
}

// readBuildInfo is what Go recorded: a tagged module version, and the commit and its time.
func readBuildInfo(info *debug.BuildInfo) Build {
	var found Build
	if info == nil {
		return found
	}
	if v := info.Main.Version; v != "(devel)" && !pseudo.MatchString(v) {
		found.Version = strings.TrimPrefix(v, "v")
	}
	modified := false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			found.Commit = s.Value[:min(12, len(s.Value))]
		case "vcs.time":
			found.Date = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	if modified && found.Commit != "" {
		found.Commit += " with local changes"
	}
	return found
}

// release is the first word of the version line: the release, or dev for a build that is none.
func release(version string) string {
	name, _, _ := strings.Cut(version, " ")
	return name
}

// Version describes the running binary.
func Version(b Build) string {
	info, _ := debug.ReadBuildInfo()
	return Describe(b, info)
}
