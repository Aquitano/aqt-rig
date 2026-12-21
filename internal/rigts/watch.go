package rigts

import (
	"context"
	"crypto/rand"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigdata"
)

// TypeScript 7.1 matches watchedFiles by exact path. A newly created path
// cannot be in that list. Change the already watched module when names change.
func watchPaths(repo string) *fsnotify.Watcher {
	if os.Getenv(rigdata.Once) == "1" {
		return nil
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil
	}
	if watchTree(w, repo) != nil {
		_ = w.Close()
		return nil
	}
	return w
}

func editorFiles(ctx context.Context, repo string) ([]string, func(), error) {
	w := watchPaths(repo)
	files, err := repoFiles(ctx, repo)
	if w == nil || err != nil {
		if w != nil {
			_ = w.Close()
		}
		return files, nil, err
	}
	watchCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = w.Close() }()
		watchNames(watchCtx, w, repo, files)
	}()
	return files, func() {
		cancel()
		<-done
	}, nil
}

func watchTree(w *fsnotify.Watcher, dir string) error {
	return filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		if name != dir && slices.Contains(skippedFolders, d.Name()) {
			return filepath.SkipDir
		}
		return w.Add(name)
	})
}

func pathsChanged(w *fsnotify.Watcher, event fsnotify.Event) bool {
	if !event.Has(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) || slices.Contains(skippedFolders, filepath.Base(event.Name)) {
		return false
	}
	if event.Has(fsnotify.Create) {
		if info, err := os.Lstat(event.Name); err == nil && info.IsDir() {
			_ = watchTree(w, event.Name)
		}
	}
	return true
}

func watchNames(ctx context.Context, w *fsnotify.Watcher, repo string, files []string) {
	var pending <-chan time.Time
	markerChanged := false
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-w.Events:
			if !ok {
				return
			}
			if !pathsChanged(w, event) {
				continue
			}
			// A tracked file replaced by a directory still appears in git ls-files.
			markerChanged = markerChanged || filepath.Base(event.Name) == config.SkillFile
		case _, ok := <-w.Errors:
			if !ok {
				return
			}
			markerChanged = true
		case <-pending:
			current, err := repoFiles(ctx, repo)
			if err == nil && (markerChanged || !slices.Equal(files, current)) && refreshIndex(repo) == nil {
				files = current
				markerChanged = false
			}
			pending = nil
			continue
		}
		pending = time.After(100 * time.Millisecond)
	}
}

func refreshIndex(repo string) error {
	root, err := os.OpenRoot(repo)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if linkOnPath(root, rigdata.Index) != "" || !rigdata.MapperReady(repo) {
		return fs.ErrPermission
	}
	return writeInRoot(root, rigdata.Index, []byte("// Repo paths changed. "+rand.Text()+"\n"), 0o600)
}
