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
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/links"
	rigskill "github.com/Aquitano/aqt-rig/skills"
)

const (
	markerPrefix = "<!-- Written by aqt-rig "
	markerSuffix = "; aqt-rig skill install updates this file. -->"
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
		res, err := installInto(parent, links.Display(filepath.Join(parent, rigskill.Name), home), versionTag)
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
	res := InstallResult{Path: dir, Display: display, Version: versionTag}
	want, err := rendered(versionTag)
	if err != nil {
		return res, err
	}

	state, prev, err := inspectInstalled(dir, want)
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
		var written []string
		for _, f := range want {
			path := filepath.Join(dir, f.Name)
			if err := writeNewFile(path, f.Data); err != nil {
				// A folder left here without all its files would count as foreign or stay half written,
				// so the files this install wrote go, and the folder once nothing else is in it.
				return res, errors.Join(fmt.Errorf("write %s: %w", path, err), removeWritten(dir, written))
			}
			written = append(written, path)
		}
		res.Outcome = Installed
		return res, nil
	case existingCurrent:
		res.Outcome = Unchanged
		return res, nil
	case existingManaged:
		if err := update(dir, want); err != nil {
			return res, err
		}
		res.Outcome = Updated
		return res, nil
	case existingForeign:
		res.Outcome = Foreign
		return res, nil
	}
	return res, nil
}

// removeWritten removes the files a failed install wrote into dir, and dir when it is then empty.
// A file another program put there meanwhile stays, and so does dir with it.
func removeWritten(dir string, written []string) error {
	var errs []error
	for _, path := range written {
		errs = append(errs, os.Remove(path))
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
		errs = append(errs, os.Remove(dir))
	}
	return errors.Join(errs...)
}

// update writes want over the skill aqt-rig installed in dir. A path that is not a file stops it
// before it writes anything, and SKILL.md goes last, so an update that fails partway leaves the
// old skill in charge.
func update(dir string, want []rigskill.File) error {
	for _, f := range want {
		path := filepath.Join(dir, f.Name)
		if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
			return fmt.Errorf("update %s: %s is in the way, not a file, so the skill stays as it was", dir, path)
		}
	}
	for _, f := range slices.Backward(want) {
		if err := replaceFile(filepath.Join(dir, f.Name), f.Data); err != nil {
			return fmt.Errorf("update %s: %w", filepath.Join(dir, f.Name), err)
		}
	}
	return nil
}

// rendered is every file of the embedded skill as install writes it, SKILL.md first and marked.
func rendered(versionTag string) ([]rigskill.File, error) {
	files, err := rigskill.Files()
	if err != nil {
		return nil, err
	}
	for i, f := range files {
		if f.Name == rigskill.Main {
			files[i].Data = Render(f.Data, versionTag)
		}
	}
	return files, nil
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
func inspectInstalled(dir string, want []rigskill.File) (existingSkill, string, error) {
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return existingNone, "", nil
	case err != nil:
		return existingNone, "", fmt.Errorf("stat %s: %w", dir, err)
	case links.IsLink(info) || !info.IsDir():
		return existingForeign, "", nil
	}
	main, err := readRegular(filepath.Join(dir, rigskill.Main))
	if err != nil || main == nil {
		return existingForeign, "", err
	}
	prev, ok := parseMarker(main)
	if !ok {
		return existingForeign, "", nil
	}
	for _, f := range want {
		data, err := readRegular(filepath.Join(dir, f.Name))
		if err != nil {
			return existingNone, "", err
		}
		if !bytes.Equal(data, f.Data) {
			return existingManaged, prev, nil
		}
	}
	return existingCurrent, prev, nil
}

// readRegular reads a regular file, and gives nil for a path that is missing, a link or no file.
func readRegular(file string) ([]byte, error) {
	info, err := os.Lstat(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("stat %s: %w", file, err)
	case links.IsLink(info) || !info.Mode().IsRegular():
		return nil, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	return data, nil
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
