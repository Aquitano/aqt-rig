package links

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestAFolderOnANetworkShareIsNeverLinked(t *testing.T) {
	for _, path := range []string{`\\server\share\repo`, `\\?\UNC\server\share\repo`} {
		if !onNetwork(path) {
			t.Errorf("%s is not on a network share", path)
		}
		link := filepath.Join(t.TempDir(), "link")
		if err := makeFolderLink(link, path); !errors.Is(err, ErrNetworkFolder) {
			t.Errorf("makeFolderLink(%s) = %v", path, err)
		}
		if Exists(link) {
			t.Errorf("a junction to %s was made", path)
		}
	}
	if local := t.TempDir(); onNetwork(local) {
		t.Errorf("%s is on a network share", local)
	}
}
