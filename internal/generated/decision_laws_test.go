package generated_test

import (
	"testing"

	"github.com/Aquitano/aqt-rig/internal/generated"
)

func TestPlainTextApplyPreservesEditsAndReachesAFixedPoint(t *testing.T) {
	contents := []string{"", "a", "b"}
	flags := []bool{false, true}
	for _, hasBase := range flags {
		for _, hasLive := range flags {
			for _, overwrite := range flags {
				for _, base := range contents {
					for _, live := range contents {
						for _, rendered := range contents {
							checkPlainText(t, generated.Input{
								Base: base, Live: live, Rendered: rendered,
								HasBase: hasBase, HasLive: hasLive, Overwrite: overwrite,
							})
						}
					}
				}
			}
		}
	}
}

func checkPlainText(t *testing.T, in generated.Input) {
	t.Helper()
	out := generated.Decide(in)
	authorized := in.Overwrite || !in.HasLive || (in.HasBase && in.Live == in.Base)
	wantWrite := authorized && (!in.HasLive || in.Live != in.Rendered)
	if out.Err != nil || out.Write != wantWrite || (out.Write && out.Content != in.Rendered) {
		t.Fatalf("input %+v: unexpected write decision %+v", in, out)
	}
	if out.SetBase != (out.Write || in.Live == in.Rendered) || (out.SetBase && out.Base != in.Rendered) {
		t.Fatalf("input %+v: unexpected next base %+v", in, out)
	}
	if out.Write {
		in.HasLive, in.Live = true, out.Content
	}
	if out.SetBase {
		in.HasBase, in.Base = true, out.Base
	}
	if again := generated.Decide(in); again.Err != nil || again.Write {
		t.Fatalf("second apply would change the live file: input %+v, outcome %+v", in, again)
	}
}
