package steps

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

func (r Runner) matches(spec *config.DownloadSpec) (bool, error) {
	path := config.ExpandHome(spec.Target, r.Home)
	if err := links.Reach(path, r.Home, r.Repo); err != nil {
		return false, fmt.Errorf("%s: %w", spec.Target, err)
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular file", spec.Target)
	}
	if spec.Executable && runtime.GOOS != "windows" && info.Mode()&0o100 == 0 {
		return false, fmt.Errorf("%s is not executable", spec.Target)
	}
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = file.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return false, err
	}
	if hex.EncodeToString(sum.Sum(nil)) != spec.SHA256 {
		return false, fmt.Errorf("%s has a different SHA-256, leaving it in place", spec.Target)
	}
	return true, nil
}

func (r Runner) download(ctx context.Context, spec *config.DownloadSpec) error {
	if ok, err := r.matches(spec); err != nil || ok {
		return err
	}
	root, err := os.OpenRoot(r.Home)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	name := filepath.FromSlash(spec.Target[len("~/"):])
	dir := filepath.Dir(name)
	if err := root.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	temp := filepath.Join(dir, ".download-"+rand.Text())
	file, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(temp) }()
	client := r.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	err = secrets.Fetch(ctx, client, secrets.Asset{URL: spec.URL, SHA256: spec.SHA256}, file)
	if err == nil && spec.Executable {
		err = file.Chmod(0o700)
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	// A file that appeared during the download belongs to someone else.
	return root.Link(temp, name)
}
