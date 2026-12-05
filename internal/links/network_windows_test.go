package links_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/links"
)

func TestAFolderSourceThatLinksToANetworkShareIsNeverLinked(t *testing.T) {
	local := t.TempDir()
	share := `\\localhost\` + local[:1] + `$` + local[2:]
	if _, err := os.Stat(share); err != nil {
		t.Skipf("this machine does not share its drive as %s: %v", share, err)
	}
	f := setup(t)
	symlink(t, share, filepath.Join(f.repo, "review"))
	results := links.Execute(f.plan([]links.Want{f.want("review", "review")}, nil, nil), false)
	if len(results) != 1 || !errors.Is(results[0].Err, links.ErrNetworkFolder) {
		t.Errorf("results = %+v, want ErrNetworkFolder", results)
	}
	if links.Exists(filepath.Join(f.home, "review")) {
		t.Error("a link to the network share was made")
	}
}
