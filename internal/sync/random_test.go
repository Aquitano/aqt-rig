package sync_test

import (
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

// TestRandomSync drives the real sync on three machines and one remote, with random edits, commits
// and pushes of the owner and random changes of apps between the runs. Every line anyone adds is a
// unique token. The rules:
//
//   - lost: a token stays in some checkout or home folder until the owner deletes its skill, and
//     neither the remote nor a machine drops a commit.
//   - preview: a dry run changes no file and says how the next run ends.
//   - again: a second run with nothing new does nothing.
//   - pushed: sync pushes only own skills and values sync() shares, and nothing with --no-push.
//   - settled: once every machine syncs with nothing left to do, all hold and link the same skills.
//   - error: no run ends as an error or with a failed push.
//
// A failure prints the shortest sequence of steps that still breaks the same rule.
//
//	AQT_RANDOM_SEEDS=500 go test ./internal/sync -run TestRandomSync -timeout 1h
//	AQT_RANDOM_SEED=1234 go test ./internal/sync -run TestRandomSync -v
func TestRandomSync(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("each seed starts git about 450 times, which is slow on Windows")
	}
	first, count := uint64(1), uint64(12)
	if seed, err := strconv.ParseUint(os.Getenv("AQT_RANDOM_SEED"), 10, 64); err == nil {
		first, count = seed, 1
	} else if n, err := strconv.ParseUint(os.Getenv("AQT_RANDOM_SEEDS"), 10, 64); err == nil {
		count = n
	}
	for seed := first; seed < first+count; seed++ {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			failure := replay(t, randomSteps(rand.New(rand.NewPCG(seed, 0))))
			if failure == nil {
				return
			}
			failure = shrink(t, failure)
			var list strings.Builder
			for i, s := range failure.steps {
				fmt.Fprintf(&list, "\n  %d. %s", i+1, s.text)
			}
			t.Fatalf("seed %d breaks a rule after these steps, then syncing until nothing is left to do:%s\n%s: %s", seed, list.String(), failure.rule, failure.what)
		})
	}
}

type step struct {
	text string
	do   func(z *random) *broken
}

// broken is a rule that did not hold after steps.
type broken struct {
	rule, what string
	steps      []step
}

// records is the folder of what aqt-rig remembers, where no one would look for what they wrote.
const records = "aqt-rig"

// random is one replay: a world, the tokens no one deleted, and the lines rig.ts puts in
// ~/gitconfig.
type random struct {
	*world
	alive map[string]bool
	lines string
}

func randomSteps(rng *rand.Rand) []step {
	tokens := 0
	token := func() string { tokens++; return fmt.Sprintf("token-%d.", tokens) }
	pick := func(list ...string) string { return list[rng.IntN(len(list))] }
	by := func(who int, text string, do func(z *random, m *machine)) step {
		return step{[]string{"pc", "mac", "devbox"}[who] + ": " + text, func(z *random) *broken { do(z, z.all()[who]); return nil }}
	}
	// Only the pc edits rig.ts, since keeping both sides of a conflict there would not build.
	declare := func() step {
		line := token()
		return by(0, "rig.ts shares the theme and adds "+line+" to ~/gitconfig", func(z *random, m *machine) { z.declareTheme(m, line) })
	}
	byHand := func(who int) step {
		return by(who, "the owner commits, merges and pushes everything", func(_ *random, m *machine) { m.mergeByHand() })
	}
	edit := func(who int) step {
		line := token()
		switch n := rng.IntN(20); {
		case n < 11:
			path := pick(ownA, ownA, skills+"/own-a/notes.md", ownB, skills+"/fresh/SKILL.md", copied, "zshrc")
			return by(who, "the owner adds "+line+" to "+path, func(z *random, m *machine) {
				m.writeAged(path, m.read(path)+line+"\n", 0)
				z.alive[line] = true
			})
		case n < 13:
			theme := pick("dark", "light", "dim", "unknown")
			return by(who, "an app sets the theme to "+theme+", the model and "+line+" in ~/settings.json", func(z *random, m *machine) {
				own, _ := m.setting("app").(string)
				m.writeHome("settings.json", fmt.Sprintf(`{"model": "app", "theme": %q, "app": %q}`, theme, own+line))
				z.alive[line] = true
			})
		case n < 14:
			return by(who, "the owner adds "+line+" to ~/gitconfig", func(z *random, m *machine) {
				m.writeHome("gitconfig", m.readHome("gitconfig")+line+"\n")
				z.alive[line] = true
			})
		case n < 15:
			folder := skills + "/" + pick("own-a", "own-b", "fresh")
			return by(who, "the owner deletes "+folder, func(z *random, m *machine) {
				gone := fmt.Sprint(contents(z.t, filepath.Join(m.repo, folder), ".git"))
				maps.DeleteFunc(z.alive, func(token string, _ bool) bool { return strings.Contains(gone, token) })
				m.remove(folder)
			})
		case n < 16:
			return by(who, "the owner stages everything", func(_ *random, m *machine) { m.git("add", "-A") })
		case n < 18:
			return by(who, "the owner commits what git tracks", func(_ *random, m *machine) { _ = m.tryGit("commit", "-q", "-a", "-m", "by hand") })
		case n < 19:
			return byHand(who)
		}
		return declare()
	}
	var steps []step
	if rng.IntN(2) == 0 {
		steps = append(steps, declare(), byHand(0))
	}
	for range 4 + rng.IntN(5) {
		who := rng.IntN(3)
		for range 1 + rng.IntN(3) {
			steps = append(steps, edit(who))
		}
		how := slices.DeleteFunc([]string{"at once", "offline", "--no-push", "after a dry run", "twice"}, func(string) bool { return rng.IntN(3) > 0 })
		run := by(who, "sync "+strings.Join(how, ", "), nil)
		run.do = func(z *random) *broken { _, failure := z.syncs(z.all()[who], how...); return failure }
		steps = append(steps, run)
	}
	return steps
}

// shrink drops one step at a time while the same rule still breaks, until no step can go.
func shrink(t *testing.T, failure *broken) *broken {
	t.Helper()
	for changed := true; changed; {
		changed = false
		for i := len(failure.steps) - 1; i >= 0; i-- {
			if i >= len(failure.steps) {
				continue
			}
			if f := replay(t, slices.Delete(slices.Clone(failure.steps), i, i+1)); f != nil && f.rule == failure.rule {
				failure, changed = f, true
			}
		}
	}
	return failure
}

// replay runs the steps in a new world, in a subtest so that the world is removed at once.
func replay(t *testing.T, steps []step) (failure *broken) {
	t.Helper()
	t.Run("replay", func(t *testing.T) {
		z := &random{world: newWorld(t), alive: map[string]bool{}}
		for _, m := range z.all() {
			m.git("config", "commit.gpgSign", "false")
		}
		for i, s := range steps {
			if failure = s.do(z); failure != nil {
				failure.steps = steps[:i+1]
				return
			}
		}
		if failure = z.settle(); failure != nil {
			failure.steps = steps
		}
	})
	return failure
}

func (z *random) declareTheme(m *machine, line string) {
	z.lines += "  # " + line + "\n"
	z.alive[line] = true
	declared := worldConfig(z.t, settings, gitconfig+z.lines)
	declared.Modules[0].Files[0].JSON = map[string]any{"model": "opus", "theme": rigtest.Sync("dark", "dark", "light", "dim")}
	files, _, err := rigtest.Files(declared)
	if err != nil {
		z.t.Fatal(err)
	}
	m.writeAged(module, string(files[module]), 0)
}

// mergeByHand is the owner after a run that left something to them: they commit, merge with both
// sides of every conflict kept, and push.
func (m *machine) mergeByHand() {
	m.git("add", "-A")
	_ = m.tryGit("commit", "-q", "-m", "by hand") // there may be nothing to commit
	m.git("fetch", "-q")
	if m.tryGit("merge", "-q", "--no-edit", "origin/main") != nil {
		for _, path := range strings.Fields(m.git("diff", "--name-only", "--diff-filter=U")) {
			lines := slices.DeleteFunc(slices.Collect(strings.Lines(m.read(path))), func(line string) bool {
				return strings.HasPrefix(line, "<<<<<<<") || strings.HasPrefix(line, "=======") || strings.HasPrefix(line, ">>>>>>>")
			})
			m.writeAged(path, strings.Join(lines, ""), 0)
		}
		m.commitAll("merge by hand")
	}
	m.git("push", "-q", "origin", "main")
}

// syncs runs sync an hour later, or as how says, and checks the rules about one run.
func (z *random) syncs(m *machine, how ...string) (state.SyncResult, *broken) {
	is := func(name string) bool { return slices.Contains(how, name) }
	if !is("at once") {
		z.clock = z.clock.Add(time.Hour)
	}
	if is("offline") {
		m.git("remote", "set-url", "origin", filepath.Join(z.base, "nowhere.git"))
		defer m.git("remote", "set-url", "origin", z.remote)
	}
	opts := sync.Options{NoPush: is("--no-push")}
	var planned *state.SyncResult
	if is("after a dry run") {
		_ = m.tryGit("fetch", "-q")
		before := contents(z.t, z.base, "FETCH_HEAD")
		result, err := m.trySync(sync.Options{NoPush: opts.NoPush, DryRun: true})
		if err != nil {
			return result, &broken{rule: "error", what: "the dry run: " + err.Error()}
		}
		if diff := differing(before, contents(z.t, z.base, "FETCH_HEAD")); len(diff) > 0 {
			return result, &broken{rule: "preview", what: fmt.Sprintf("the dry run changed %v", diff)}
		}
		// A dry run tests the update without the commits it plans, so it mispredicts the two together.
		if len(result.Committed) == 0 || m.git("rev-list", "--count", "HEAD..origin/main") == "0" {
			planned = &result
		}
	}
	remote := func() string { return gitIn(z.t, z.remote, "rev-parse", "main") }
	sent, head := remote(), m.head()
	result, err := m.trySync(opts)
	fails := func(rule, what string) (state.SyncResult, *broken) {
		return result, &broken{rule: rule, what: what + "\n" + strings.Join(m.lines, "\n")}
	}
	if what := failed(result, err); what != "" {
		return fails("error", what)
	}
	if planned != nil && result.Apply != nil {
		planned.Shared = result.Shared // only a full apply finds these, and a dry run runs none
	}
	if planned != nil && outcome(*planned) != outcome(result) {
		return fails("preview", "the dry run said\n"+outcome(*planned)+"\nand the run did\n"+outcome(result))
	}
	if what := z.pushed(sent, remote(), opts.NoPush); what != "" {
		return fails("pushed", what)
	}
	_, err = tryGitIn(z.remote, "merge-base", "--is-ancestor", sent, "main")
	if err != nil || m.tryGit("merge-base", "--is-ancestor", head, "HEAD") != nil {
		return fails("lost", "the remote or the checkout dropped commits")
	}
	kept := fmt.Sprint(contents(z.t, z.base, ".git", records))
	for token := range z.alive {
		if !strings.Contains(kept, token) {
			return fails("lost", token)
		}
	}
	if is("twice") {
		// A run git refuses leaves the commit of its merge behind as an object that nothing refers to.
		skip := []string{"FETCH_HEAD", "objects", records}
		// The clock of the test runs ahead, so a folder the first run touched would look long quiet.
		if err := os.Chtimes(filepath.Join(m.repo, skills), z.clock, z.clock); err != nil && !os.IsNotExist(err) {
			z.t.Fatal(err)
		}
		before := contents(z.t, z.base, skip...)
		if what := failed(m.trySync(opts)); what != "" {
			return fails("error", "the second run: "+what)
		}
		if diff := differing(before, contents(z.t, z.base, skip...)); len(diff) > 0 {
			return fails("again", fmt.Sprintf("the second run changed %v", diff))
		}
	}
	return result, nil
}

// failed says why a run ended as an error or with a failed push, or "" when it did not.
func failed(r state.SyncResult, err error) string {
	switch {
	case err != nil:
		return err.Error()
	case r.State == state.SyncError || r.State == state.SyncPushFailed:
		return reason(r)
	}
	return ""
}

// outcome is how a run ends, and what it commits, takes in, pushes, holds and shares.
func outcome(r state.SyncResult) string {
	var code state.ReasonCode
	if r.Reason != nil {
		code = r.Reason.Code
	}
	return fmt.Sprintf("  %s %s, committed %v, waiting %v, update %q of %d, pushed %d, held %d %v, shared %v",
		r.State, code, skillNames(r.Committed), r.Waiting, r.Update, r.Incoming, r.Pushed, r.Held, r.HeldBy, r.Shared)
}

// pushed says what sync should not have pushed when it moved the remote from was to is.
func (z *random) pushed(was, is string, noPush bool) string {
	if was == is {
		return ""
	}
	if noPush {
		return "--no-push pushed"
	}
	paths := gitIn(z.t, z.remote, "log", "--no-merges", "--format=", "--name-only", is, "^"+was) + "\n" + gitIn(z.t, z.remote, "diff", "--name-only", was, is)
	for _, path := range strings.Fields(paths) {
		if path == copied || !strings.HasPrefix(path, skills+"/") && !strings.HasPrefix(path, "preferences/") {
			return "sync pushed a change to " + path
		}
	}
	return ""
}

// settle syncs every machine until a whole round finds nothing to do, while the owner does by hand
// what sync leaves to them.
func (z *random) settle() *broken {
	for range 8 {
		calm := true
		for _, m := range z.all() {
			result, failure := z.syncs(m)
			if failure != nil {
				return failure
			}
			left := slices.ContainsFunc(result.Waiting, func(w state.Waiting) bool { return w.Why != state.WaitQuiet })
			if left || result.State != state.SyncOK || result.Held > 0 {
				m.mergeByHand()
				calm = false
			}
			calm = calm && len(result.Committed)+result.Pushed+result.Incoming == 0
		}
		if !calm {
			continue
		}
		for _, m := range []*machine{z.mac, z.devbox} {
			for _, folder := range []string{"repo/" + skills, "home/.agents/skills"} {
				if diff := differing(contents(z.t, filepath.Join(z.base, "pc", folder)), contents(z.t, filepath.Join(z.base, m.name, folder))); len(diff) > 0 {
					return &broken{rule: "settled", what: fmt.Sprintf("pc and %s differ in %v in %s", m.name, diff, folder)}
				}
			}
		}
		return nil
	}
	return &broken{rule: "settled", what: "the machines still have something to do after 8 rounds"}
}

// contents is every file under root by its path, as its text or where it links to, leaving out the
// files and folders named in skip.
func contents(t *testing.T, root string, skip ...string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && slices.Contains(skip, d.Name()):
			return fs.SkipDir
		case d.IsDir() || slices.Contains(skip, d.Name()):
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			found[p[len(root):]], err = os.Readlink(p)
			return err
		}
		data, err := os.ReadFile(p)
		found[p[len(root):]] = string(data)
		return err
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return found
}

func differing(a, b map[string]string) []string {
	paths := maps.Clone(a)
	maps.Copy(paths, b)
	maps.DeleteFunc(paths, func(path, _ string) bool {
		inA, okA := a[path]
		inB, okB := b[path]
		return okA == okB && inA == inB
	})
	return slices.Sorted(maps.Keys(paths))
}
