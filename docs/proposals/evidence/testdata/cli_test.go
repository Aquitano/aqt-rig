package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/worker"
)

const policyPath = "~/.config/argus/worker.json"

func TestRigDesignWorkerPolicy(t *testing.T) {
	sample, err := os.ReadFile("../../hub/rig/modules/argus.ts")
	if err != nil {
		t.Fatal(err)
	}
	const monitor = `argus(target, {url:"https://hub.example.org"})`
	const empty = `argus(target, {url:"https://hub.example.org", projects: {}})`
	const invalid = `argus(target, {url:"https://hub.example.org", slots: 65})`

	// A string is sufficient for these static public values. A real resource
	// must encode the document only after resolving machine references.
	const whole = `json(path, values) { m.text(path, JSON.stringify(values)) },`
	for _, mode := range []string{"keys", "whole", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t)
			if _, err := rigts.Add(t.Context(), f.repo, "argus", "0.10.0"); err != nil {
				t.Fatal(err)
			}
			f.write(f.repo, "modules/argus.ts", string(sample))
			f.write(f.home, ".config/aqt-rig/report.token", "synthetic\n")
			adapter := ""
			if mode == "whole" {
				adapter = whole
			}
			apply := func(body string) ([]byte, string) {
				t.Helper()
				system := f.config.Profiles["main"].OS
				f.write(f.repo, "rig.ts", fmt.Sprintf(`
                    import { profile, rig } from "aqt-rig";
                    import { worker } from "./modules/argus.ts";
                    import { argus } from "./lib/argus/index.ts";
                    export default rig({
                      profiles: { main: profile(%q, m => {
                        const target = { ...m, step() {}, %s };
                        %s;
                      }) }, default: { %s: "main" }
                    });`, system, adapter, body, system))
				decisions, out := f.decisions(0, "--repo", f.repo, "apply")
				if mode == "legacy" && adapter == whole {
					items := decisions.Result.Items
					if len(items) != 2 || items[0].Action != "none" || items[1].Action != "keep" || items[1].Reason != "own-value" {
						t.Fatalf("unexpected migration result: %s", out)
					}
					t.Log("changing kinds released the keys and kept the old document as an outside value")
				} else if !decisions.Result.Complete {
					t.Fatal(out)
				}
				item := decisions.file(t, policyPath)
				data, err := os.ReadFile(item.Path)
				if err != nil {
					t.Fatal(err)
				}
				check := worker.Check(item.Path, f.home)
				if body == invalid {
					if check == nil {
						t.Fatal("worker accepted 65 slots")
					}
				} else if check != nil {
					t.Fatal(check)
				}
				return data, item.Action
			}

			first, _ := apply("worker(target)")
			var cfg struct {
				Projects map[string]struct{ Jobs map[string]json.RawMessage }
			}
			if err := json.Unmarshal(first, &cfg); err != nil || len(cfg.Projects["aqt-rig"].Jobs) != 3 {
				t.Fatalf("expected the three sample jobs: %v", err)
			}
			if mode == "legacy" {
				adapter = whole
				data, _ := apply(monitor)
				f.write(os.Getenv("RIG_PROBE"), mode+".json", string(data))
				if !bytes.Equal(data, first) {
					t.Fatal("legacy behavior changed")
				}
				return
			}
			for _, next := range []string{monitor, empty} {
				data, action := apply(next)
				if next == monitor {
					f.write(os.Getenv("RIG_PROBE"), mode+".json", string(data))
				}
				var doc struct{ Projects map[string]any }
				if err := json.Unmarshal(data, &doc); err != nil {
					t.Fatal(err)
				}
				if mode == "keys" {
					if !bytes.Equal(data, first) || action != "none" {
						t.Fatal("revocation baseline changed")
					}
				} else if len(doc.Projects) != 0 {
					t.Fatal("whole policy retained jobs")
				}
				t.Logf("%s: complete, action=%s, projects=%d", next, action, len(doc.Projects))
				apply("worker(target)")
			}
			apply(invalid)
			t.Log("apply accepted 65 slots, the worker refused it")
			if mode == "keys" {
				root := os.Getenv("RIG_PROBE")
				for _, name := range []string{".rig/aqt-rig.ts", "lib/argus/index.ts", "lib/argus/release.ts"} {
					data, err := os.ReadFile(filepath.Join(f.repo, name))
					if err != nil {
						t.Fatal(err)
					}
					f.write(root, name, string(data))
				}
			}
		})
	}
}
