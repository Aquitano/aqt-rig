// Package rigts turns a repo's rig.ts into its lock file. It runs rig.ts in a JavaScript engine
// built into aqt-rig, in a child process of its own, where only the files of the repo can be
// imported and nothing reads the clock, the environment or the network. Every other command
// reads the lock file.
package rigts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Aquitano/aqt-rig/internal/config"
)

// Timeout bounds each run of rig.ts.
const Timeout = 3 * time.Minute

// Runtime runs rig.ts.
type Runtime struct {
	Home string
	// Stderr receives what rig.ts prints.
	Stderr io.Writer
}

// ErrNotTypeScript is a repo whose rig.yaml does not say config: ts.
var ErrNotTypeScript = errors.New("rig.yaml does not say config: ts, so there is no rig.ts to build")

// Build writes the lock file, and .rig/aqt-rig.ts for an editor and tsc, and says whether the
// lock file changed.
func (rt Runtime) Build(ctx context.Context, repo string) (bool, error) {
	if err := typeScript(repo); err != nil {
		return false, err
	}
	if _, err := WriteHelper(ctx, repo); err != nil {
		return false, err
	}
	lock, err := rt.Evaluate(ctx, repo)
	if err != nil {
		return false, err
	}
	if err := insideRepo(repo, filepath.Dir(filepath.FromSlash(config.LockFile))); err != nil {
		return false, err
	}
	return writeIfChanged(filepath.Join(repo, filepath.FromSlash(config.LockFile)), lock)
}

// Evaluate runs rig.ts and returns the lock file it gives, and writes nothing.
func (rt Runtime) Evaluate(ctx context.Context, repo string) ([]byte, error) {
	if err := typeScript(repo); err != nil {
		return nil, err
	}
	// An import through a link is one whose real path differs, so the repo is named by its own.
	repo, err := filepath.Abs(repo)
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(repo); err == nil {
		repo = resolved
	}
	result, err := rt.run(ctx, repo)
	if err != nil {
		return nil, err
	}
	if leak := machinePath(result.Config, repo, rt.Home); leak != "" {
		return nil, fmt.Errorf("rig.ts put %q, a path of this machine, into its result, which goes stale when the checkout moves, since the hashes stay the same and the lock file still counts as fresh; write paths relative to the module, or under ~/", leak)
	}
	if err := evaluatedFiles(repo, result.Files); err != nil {
		return nil, err
	}
	return config.RenderLock(result.Files, result.Config)
}

func typeScript(repo string) error {
	rig, err := config.LoadRig(repo)
	if err != nil {
		return err
	}
	if rig.Config != config.TypeScript {
		return ErrNotTypeScript
	}
	return nil
}

func writeIfChanged(path string, data []byte) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return false, err
	}
	// A sync that reads the file while a build writes it sees the old file or the new one.
	temp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return false, err
	}
	_, err = temp.Write(data)
	err = errors.Join(err, temp.Close())
	if err == nil {
		err = os.Rename(temp.Name(), path)
	}
	if err != nil {
		return false, errors.Join(fmt.Errorf("write %s: %w", path, err), os.Remove(temp.Name()))
	}
	return true, nil
}

// relative shortens the paths and file URLs of the repo in text to slash paths relative to it,
// and those of the home folder to ~/, so no message names a folder of this machine.
func relative(repo, home, text string) string {
	dirs := []struct{ path, short string }{{repo, ""}}
	if home != "" {
		// The resolved home goes first, since it can hold the other: /private/var/x holds /var/x
		// on macOS, where /var is a link.
		if resolved, err := filepath.EvalSymlinks(home); err == nil && resolved != home {
			dirs = append(dirs, struct{ path, short string }{resolved, "~/"})
		}
		dirs = append(dirs, struct{ path, short string }{home, "~/"})
	}
	for _, dir := range dirs {
		text = strings.ReplaceAll(text, repoURL(dir.path), dir.short)
		text = strings.ReplaceAll(text, dir.path+string(filepath.Separator), dir.short)
	}
	return text
}

// repoURL is the file URL of the repo folder, with a slash at the end, as Node writes it.
func repoURL(repo string) string {
	path := filepath.ToSlash(repo)
	if runtime.GOOS == "windows" {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: strings.TrimSuffix(path, "/") + "/"}).String()
}

// machinePath finds a text in the evaluated config that holds the repo's or the home folder's
// absolute path, as import.meta.dirname or a stack trace would give it, or as import.meta.url
// spells it, with a space as %20.
func machinePath(evaluated json.RawMessage, repo, home string) string {
	var value any
	if json.Unmarshal(evaluated, &value) != nil {
		return ""
	}
	var paths []string
	for _, p := range []string{repo, home} {
		// A folder at the root, such as a home folder of /, spells as nothing and holds no path.
		for _, spelling := range []string{filepath.ToSlash(p), strings.TrimPrefix(repoURL(p), "file://")} {
			if spelling = strings.ToLower(strings.TrimRight(spelling, "/")); spelling != "" {
				paths = append(paths, spelling)
			}
		}
	}
	var found string
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			text := strings.ToLower(strings.ReplaceAll(v, "\\", "/"))
			for _, p := range paths {
				if found == "" && holdsPath(text, p) {
					found = v
				}
			}
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			for key, item := range v {
				walk(key)
				walk(item)
			}
		}
	}
	walk(value)
	return found
}

// holdsPath says whether text holds path as a whole path or as the start of one, so /tmp/rig
// holds /tmp/rig/base but not /tmp/rig-cache.
func holdsPath(text, path string) bool {
	for rest := text; ; {
		i := strings.Index(rest, path)
		if i < 0 {
			return false
		}
		rest = rest[i+len(path):]
		if next, _ := utf8.DecodeRuneInString(rest); rest == "" || !unicode.IsLetter(next) && !unicode.IsDigit(next) && !strings.ContainsRune("-_.", next) {
			return true
		}
	}
}

// evaluatedFiles fails when a file on disk no longer has the bytes rig.ts ran, since a lock file
// must not pair one version's result with another's hash.
func evaluatedFiles(repo string, files map[string][]byte) error {
	for file, ran := range files {
		disk, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(file)))
		if err != nil {
			return fmt.Errorf("read %s again after rig.ts ran: %w", file, err)
		}
		if !bytes.Equal(normalize(ran), normalize(disk)) {
			return fmt.Errorf("%s changed while rig.ts ran; build again", file)
		}
	}
	return nil
}

func normalize(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
}
