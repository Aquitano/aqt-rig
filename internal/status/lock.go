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
	r := git.Repo{Dir: repo}
	top, err := r.ReadAt(ctx, "HEAD", []string{"rig.yaml", config.LockFile})
	if err != nil || top[config.LockFile] == nil {
		return ""
	}
	inputs := config.LockInputsOf(top[config.LockFile])
	blobs, err := r.ReadAt(ctx, "HEAD", inputs)
	if err != nil {
		return ""
	}
	blobs[config.LockFile] = top[config.LockFile]
	head, err := config.CheckLockWith(config.RuntimeIn(top["rig.yaml"]), func(file string) ([]byte, error) {
		if data, ok := blobs[file]; ok {
			return data, nil
		}
		return nil, fs.ErrNotExist
	})
	if err != nil || head.State != config.LockStale {
		return ""
	}
	work, err := config.CheckLockWith(rig.Runtime.Use, func(file string) ([]byte, error) {
		if file == config.LockFile {
			return top[config.LockFile], nil
		}
		return os.ReadFile(filepath.Join(repo, filepath.FromSlash(file)))
	})
	if err != nil || work.State != config.LockFresh {
		return ""
	}
	uncommitted := differFromHead(repo, inputs, blobs)
	if config.RuntimeIn(top["rig.yaml"]) != rig.Runtime.Use {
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
