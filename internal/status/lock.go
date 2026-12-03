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

// HeadLock says when the lock file of HEAD is not fresh for HEAD's TypeScript while the working
// tree's is, which a commit of the lock file without the files it was built from causes, and
// which files to commit. It is "" otherwise, and for a YAML repo.
func HeadLock(ctx context.Context, repo string) string {
	rig, err := config.LoadRig(repo)
	if err != nil || rig.Config != config.TypeScript {
		return ""
	}
	work, err := config.CheckLock(repo)
	if err != nil || work.State != config.LockFresh {
		return ""
	}
	files, err := git.Repo{Dir: repo}.ReadAt(ctx, "HEAD", append([]string{config.LockFile}, work.Files...))
	if err != nil {
		return ""
	}
	head, err := config.CheckLockWith(rig.Runtime.Use, func(file string) ([]byte, error) {
		if data, ok := files[file]; ok {
			return data, nil
		}
		return nil, fs.ErrNotExist
	})
	if err != nil || head.State == config.LockFresh {
		return ""
	}
	var uncommitted []string
	for _, file := range work.Files {
		data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(file)))
		if errors.Is(err, fs.ErrNotExist) || !slices.Equal(normalize(data), normalize(files[file])) {
			uncommitted = append(uncommitted, file)
		}
	}
	if len(uncommitted) == 0 {
		return ""
	}
	list := strings.Join(uncommitted, ", ")
	return "HEAD's " + config.LockFile + " was built from uncommitted changes to " + list + "; commit " + list
}

func normalize(data []byte) []byte {
	return []byte(strings.ReplaceAll(string(data), "\r\n", "\n"))
}
