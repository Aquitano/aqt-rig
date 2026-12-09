package skills

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/links"
	rigskill "github.com/Aquitano/aqt-rig/skills"
)

const (
	skillFileName = "SKILL.md"
	markerPrefix  = "<!-- Written by aqt-rig "
	markerSuffix  = "; aqt-rig skill install updates this file. -->"
)

// InstallOutcome is what installing the embedded aqt-rig skill did for one target folder.
type InstallOutcome string

const (
	Installed InstallOutcome = "installed"
	Updated   InstallOutcome = "updated"
	Unchanged InstallOutcome = "unchanged"
	// Foreign is an existing path at the skill folder that aqt-rig did not write, which stays.
	Foreign InstallOutcome = "foreign"
)

// InstallResult describes what installing the embedded aqt-rig skill did at one target folder.
type InstallResult struct {
	// Path is the absolute path of the skill folder (<parent>/aqt-rig).
	Path string
	// Display is Path as shown to the user (~/.claude/skills/aqt-rig or common/agents/skills/aqt-rig).
	Display string
	Outcome InstallOutcome
	// Previous is the version the installed file carried before an update or unchanged check.
	Previous string
	// Version is the version tag written (the release version, or "dev").
	Version string
}

// GlobalFolders are the user skills folders that --global installs into: Claude's and the shared
// ~/.agents/skills folder that Codex and OpenCode read.
func GlobalFolders() []string {
	return []string{config.SkillFolder("claude"), config.SkillFolder("codex")}
}

// VersionTag is the version stamped into an installed SKILL.md: the release version, or "dev".
func VersionTag(versionLine string) string {
	return cmp.Or(config.ReleaseVersion(versionLine), "dev")
}

// Render inserts aqt-rig's ownership marker after the YAML frontmatter of raw.
func Render(raw []byte, versionTag string) []byte {
	normalized := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	line := markerPrefix + versionTag + markerSuffix
	front, body, ok := splitFrontmatter(normalized)
	if !ok {
		return append([]byte(line+"\n\n"), normalized...)
	}
	var out bytes.Buffer
	out.Grow(len(normalized) + len(line) + 4)
	out.Write(front)
	out.WriteByte('\n')
	out.WriteString(line)
	out.WriteString("\n\n")
	out.Write(bytes.TrimLeft(body, "\n"))
	return out.Bytes()
}

// InstallGlobal writes the embedded aqt-rig skill into each user skills folder under home.
func InstallGlobal(home, versionLine string) ([]InstallResult, error) {
	versionTag := VersionTag(versionLine)
	folders := GlobalFolders()
	results := make([]InstallResult, 0, len(folders))
	for _, folder := range folders {
		parent := config.ExpandHome(folder, home)
		if !insideHome(home, parent) {
			return results, fmt.Errorf("%s leads out of the home folder through a link", folder)
		}
		if target, ok := links.Target(parent); ok {
			return results, fmt.Errorf("%s is a link to %s, so aqt-rig writes no skill there", folder, target)
		}
		res, err := installInto(parent, Display(filepath.Join(parent, rigskill.Name), home), versionTag)
		if err != nil {
			return results, err
		}
		results = append(results, res)
	}
	return results, nil
}

// InstallLocal writes the embedded aqt-rig skill into the config repository's shared skills folder.
func InstallLocal(repo, source, versionLine string) (InstallResult, error) {
	source = cmp.Or(source, config.DefaultSkillSource)
	cleaned := filepath.Clean(filepath.FromSlash(source))
	if !filepath.IsLocal(cleaned) {
		return InstallResult{}, fmt.Errorf("skills.source %s is outside the repository", source)
	}
	parent := filepath.Join(repo, cleaned)
	if err := links.OnTheWay(filepath.Join(parent, rigskill.Name), repo); err != nil {
		return InstallResult{}, fmt.Errorf("skills.source %s: %w", source, err)
	}
	return installInto(parent, path.Join(filepath.ToSlash(cleaned), rigskill.Name), VersionTag(versionLine))
}

func installInto(parent, display, versionTag string) (InstallResult, error) {
	dir := filepath.Join(parent, rigskill.Name)
	file := filepath.Join(dir, skillFileName)
	want := Render(rigskill.Markdown, versionTag)
	res := InstallResult{Path: dir, Display: display, Version: versionTag}

	state, prev, err := inspectInstalled(dir, file, want)
	if err != nil {
		return res, err
	}
	res.Previous = prev
	switch state {
	case existingNone:
		if err := os.MkdirAll(parent, 0o750); err != nil {
			return res, fmt.Errorf("create %s: %w", parent, err)
		}
		if err := os.Mkdir(dir, 0o750); err != nil {
			return res, fmt.Errorf("create %s: %w", dir, err)
		}
		if err := writeNewFile(file, want); err != nil {
			// An empty folder left here would count as foreign, and no later install would write it.
			_ = os.Remove(dir)
			return res, fmt.Errorf("write %s: %w", file, err)
		}
		res.Outcome = Installed
		return res, nil
	case existingCurrent:
		res.Outcome = Unchanged
		return res, nil
	case existingManaged:
		if err := replaceFile(file, want); err != nil {
			return res, fmt.Errorf("update %s: %w", file, err)
		}
		res.Outcome = Updated
		return res, nil
	case existingForeign:
		res.Outcome = Foreign
		return res, nil
	}
	return res, nil
}

type existingSkill int

const (
	existingNone existingSkill = iota
	existingCurrent
	existingManaged
	existingForeign
)

// inspectInstalled never follows a link: an existing folder or SKILL.md that is a link (or a
// junction on Windows) belongs to someone else, as does any folder without aqt-rig's marker.
func inspectInstalled(dir, file string, want []byte) (existingSkill, string, error) {
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return existingNone, "", nil
	case err != nil:
		return existingNone, "", fmt.Errorf("stat %s: %w", dir, err)
	case links.IsLink(info) || !info.IsDir():
		return existingForeign, "", nil
	}
	fileInfo, err := os.Lstat(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return existingForeign, "", nil
	case err != nil:
		return existingNone, "", fmt.Errorf("stat %s: %w", file, err)
	case links.IsLink(fileInfo) || !fileInfo.Mode().IsRegular():
		return existingForeign, "", nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return existingNone, "", fmt.Errorf("read %s: %w", file, err)
	}
	prev, ok := parseMarker(data)
	if !ok {
		return existingForeign, "", nil
	}
	if bytes.Equal(data, want) {
		return existingCurrent, prev, nil
	}
	return existingManaged, prev, nil
}

func writeNewFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

func replaceFile(path string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, err = temp.Write(data)
	err = errors.Join(err, temp.Close())
	if err == nil {
		err = os.Rename(temp.Name(), path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(temp.Name()))
	}
	return nil
}

func splitFrontmatter(data []byte) (front, body []byte, ok bool) {
	if !bytes.HasPrefix(data, []byte("---\n")) {
		return nil, nil, false
	}
	rest := data[4:]
	idx := bytes.Index(rest, []byte("\n---\n"))
	if idx < 0 {
		return nil, nil, false
	}
	end := 4 + idx + 5
	return data[:end], data[end:], true
}

func parseMarker(data []byte) (string, bool) {
	normalized := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	body := normalized
	if _, rest, ok := splitFrontmatter(normalized); ok {
		body = rest
	}
	body = bytes.TrimLeft(body, "\n")
	line, _, _ := strings.Cut(string(body), "\n")
	rest, ok := strings.CutPrefix(line, markerPrefix)
	if !ok {
		return "", false
	}
	version, ok := strings.CutSuffix(rest, markerSuffix)
	if !ok || version == "" {
		return "", false
	}
	return version, true
}
