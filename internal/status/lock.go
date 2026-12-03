package status

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
)

// HeadLock says when the lock file of HEAD is not fresh for HEAD's TypeScript and HEAD's
// runtime, while it is fresh for the working tree's files, which a commit of the lock file
// without the files it was built from causes, and which files to commit. It is "" otherwise, for
// a YAML repo, and for one with lock: local, which commits no lock file.
func HeadLock(ctx context.Context, repo string) string {
	rig, err := config.LoadRig(repo)
	if err != nil || rig.Config != config.TypeScript || rig.Lock != config.LockCommitted {
		return ""
	}
	head, err := config.LockAt(func(paths []string) (map[string][]byte, error) {
		return git.Repo{Dir: repo}.ReadFilesAt(ctx, "HEAD", paths)
	})
	if err != nil || head.Files[config.LockFile] == nil || head.Status.State != config.LockStale {
		return ""
	}
	work, err := config.CheckLockWith(rig.Runtime.Use, func(file string) ([]byte, error) {
		if file == config.LockFile {
			return head.Files[config.LockFile], nil
		}
		return os.ReadFile(filepath.Join(repo, filepath.FromSlash(file)))
	})
	if err != nil || work.State != config.LockFresh {
		return ""
	}
	uncommitted := differFromHead(repo, head.Inputs, head.Files)
	if config.RuntimeIn(head.Files["rig.yaml"]) != rig.Runtime.Use {
		uncommitted = append(uncommitted, "rig.yaml")
	}
	if len(uncommitted) == 0 {
		return ""
	}
	list := strings.Join(uncommitted, ", ")
	return "HEAD's " + config.LockFile + " was built from uncommitted changes to " + list + "; commit " + list
}

// differFromHead lists the files whose working tree content is not HEAD's.
func differFromHead(repo string, files []string, head map[string][]byte) []string {
	var differ []string
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(file)))
		if errors.Is(err, fs.ErrNotExist) || !slices.Equal(normalize(data), normalize(head[file])) {
			differ = append(differ, file)
		}
	}
	return differ
}

func normalize(data []byte) []byte {
	return []byte(strings.ReplaceAll(string(data), "\r\n", "\n"))
}
