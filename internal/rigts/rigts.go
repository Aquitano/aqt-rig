// Package rigts runs a repo's rig.ts to get its plan. It runs rig.ts in a JavaScript engine built
// into aqt-rig, in a child process of its own, where only the files of the repo can be imported
// and nothing reads the clock, the environment or the network.
package rigts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// Timeout bounds each run of rig.ts.
const Timeout = 3 * time.Minute

// Runtime runs rig.ts.
type Runtime struct {
	Home string
	// Getenv and Environ are the environment Varlock writes the types of the values in. Without
	// Getenv, Build types every value as public text.
	Getenv  func(string) string
	Environ []string
	// Stderr receives what rig.ts prints.
	Stderr io.Writer
}

// Build writes .rig/aqt-rig.ts for an editor and tsc, and runs rig.ts.
func (rt Runtime) Build(ctx context.Context, repo string) (config.Built, error) {
	if _, err := config.LoadRig(repo); err != nil {
		return config.Built{}, err
	}
	evalCtx, cancelEval := context.WithCancel(ctx)
	defer cancelEval()
	var (
		types    ValueTypes
		writeErr error
		wg       sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		types = ValueTypes{Loose: errors.New("aqt-rig ran varlock in no environment")}
		if rt.Getenv != nil {
			types = GenerateTypes(ctx, secrets.Tools{Home: rt.Home, Repo: repo, Getenv: rt.Getenv, Environ: rt.Environ})
		}
		if _, writeErr = WriteHelper(ctx, repo, types); writeErr != nil {
			cancelEval()
		}
	}()
	built, err := rt.Evaluate(evalCtx, repo)
	wg.Wait()
	if writeErr != nil {
		return config.Built{}, writeErr
	}
	built.Untyped = types.Loose
	return built, err
}

// Evaluate runs rig.ts and returns what it built, and writes nothing.
func (rt Runtime) Evaluate(ctx context.Context, repo string) (config.Built, error) {
	if _, err := config.LoadRig(repo); err != nil {
		return config.Built{}, err
	}
	// An import through a link is one whose real path differs, so the repo is named by its own.
	repo, err := filepath.Abs(repo)
	if err != nil {
		return config.Built{}, err
	}
	if resolved, err := filepath.EvalSymlinks(repo); err == nil {
		repo = resolved
	}
	result, err := rt.run(ctx, repo)
	if err != nil {
		return config.Built{}, err
	}
	if leak := machinePath(result.Config, repo, rt.Home); leak != "" {
		return config.Built{}, fmt.Errorf("rig.ts put %q, a path of this machine, into its result; write paths relative to the module, or under ~/", leak)
	}
	if err := evaluatedFiles(repo, result.Files, result.Missing); err != nil {
		return config.Built{}, err
	}
	files := slices.AppendSeq(result.Missing, maps.Keys(result.Files))
	slices.Sort(files)
	return config.Built{Plan: result.Config, Files: slices.Compact(files)}, nil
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

// absent says whether err, from following a path, means nothing is there: the path, or what a link
// on it points to, does not exist, or a folder on its way is a file.
func absent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// evaluatedFiles fails when a file on disk no longer has the bytes rig.ts ran, or a file rig.ts
// did not find is there now, since an unattended run decides from the files on disk whether what
// it applies is committed.
func evaluatedFiles(repo string, files map[string][]byte, missing []string) error {
	for _, file := range missing {
		if _, err := filepath.EvalSymlinks(filepath.Join(repo, filepath.FromSlash(file))); !absent(err) {
			return fmt.Errorf("%s changed while rig.ts ran; build again", file)
		}
	}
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
