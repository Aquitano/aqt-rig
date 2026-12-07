package engine

import (
	"slices"
	"strings"
	"testing"
)

// Each scenario states what the rule promises and checks it. A scenario runs under a set of
// rules, so Test_e15_rules_can_fail can switch one off and see it fail.

type checker struct {
	rules  rules
	failed []string
}

func (c *checker) check(promise string, ok bool, detail ...string) {
	if !ok {
		c.failed = append(c.failed, promise+": "+strings.Join(detail, "; "))
	}
}

func (c *checker) run(m *machine, plan []decl, values map[string]string, o options) report {
	return m.apply(c.rules, resolve(plan, values), o)
}

func scenario(t *testing.T, s func(*checker)) {
	t.Helper()
	c := &checker{rules: safe}
	s(c)
	for _, f := range c.failed {
		t.Error(f)
	}
}

func d(store, address, value string) decl { return decl{store: store, address: address, value: value} }

const present = "present"

func e01(c *checker) {
	m := newMachine()
	plan := []decl{d(npmrc, "registry", "https://r"), d(zshrc, "", linkTo("repo/zshrc")), d(toml, "model", present)}
	first := c.run(m, plan, nil, options{})
	c.check("the first apply writes every declared address", len(first.of(Wrote)) == 3 && m.get(npmrc, "registry") == "https://r" && m.get(toml, "model") == present, first.render())
	each := true
	for _, s := range m.stores {
		each = each && s.writes == 1
	}
	c.check("each store is written once", each)
	before := m.snapshot()
	second := c.run(m, plan, nil, options{})
	c.check("a second apply writes nothing and reports nothing", len(second.events) == 0 && m.snapshot() == before, second.render())
}

func e02(c *checker) {
	m := newMachine()
	m.put(npmrc, "cache", "~/old-cache")
	plan := []decl{d(npmrc, "registry", "https://r"), d(npmrc, "cache", "~/new-cache")}
	c.run(m, plan, nil, options{attended: true, yes: true})
	c.check("both values are written", m.get(npmrc, "registry") == "https://r" && m.get(npmrc, "cache") == "~/new-cache")
	r := c.run(m, nil, nil, options{})
	c.check("a value written over nothing is removed", m.get(npmrc, "registry") == absent)
	c.check("a value written over an older one brings the older one back", m.get(npmrc, "cache") == "~/old-cache")
	c.check("both are reported as given back and the records are gone", len(r.of(GaveBack)) == 2 && len(m.records) == 0, r.render())
	c.check("the next run is quiet", len(c.run(m, nil, nil, options{}).events) == 0)
}

func e03(c *checker) {
	m := newMachine()
	m.put(npmrc, "save-exact", "true")
	plan := []decl{d(npmrc, "save-exact", "true")}
	r := c.run(m, plan, nil, options{})
	c.check("a value already as declared is recorded without a write", slices.Equal(r.of(FoundAsDeclared), []key{{npmrc, "save-exact"}}) && m.store(npmrc).writes == 0, r.render())
	r = c.run(m, nil, nil, options{})
	c.check("removing the line leaves it", m.get(npmrc, "save-exact") == "true" && slices.Equal(r.of(Released), []key{{npmrc, "save-exact"}}) && len(m.records) == 0, r.render())
	c.check("1 and true are different values", c.run(m, []decl{d(npmrc, "save-exact", "1")}, nil, options{}).outcome("save-exact") == InTheWay)
	m = newMachine()
	m.put(npmrc, "save-exact", "true")
	c.run(m, plan, nil, options{})
	c.run(m, []decl{d(npmrc, "save-exact", "false")}, nil, options{})
	c.run(m, nil, nil, options{})
	c.check("a value found as declared that the line then changed is given back as found", m.get(npmrc, "save-exact") == "true")
}

func e04(c *checker) {
	m := newMachine()
	m.put(npmrc, "registry", "https://mine")
	m.put(zshrc, "", "my own zshrc")
	plan := []decl{d(npmrc, "registry", "https://r"), d(zshrc, "", linkTo("repo/zshrc"))}
	r := c.run(m, plan, nil, options{})
	c.check("an unattended run keeps a different value and reports it", len(r.of(InTheWay)) == 2 && m.get(npmrc, "registry") == "https://mine" && len(m.records) == 0, r.render())
	r = c.run(m, plan, nil, options{attended: true})
	c.check("a no at the terminal keeps it too", len(r.of(InTheWay)) == 2 && m.get(zshrc, "") == "my own zshrc")
	r = c.run(m, plan, nil, options{yes: true})
	c.check("with a yes it is replaced", m.get(npmrc, "registry") == "https://r" && m.get(zshrc, "") == linkTo("repo/zshrc"), r.render())
	c.check("the record keeps what was there, the moved-aside file for a link", m.before(zshrc, "") == "my own zshrc")
	c.run(m, nil, nil, options{})
	c.check("removing the line brings it back", m.get(npmrc, "registry") == "https://mine" && m.get(zshrc, "") == "my own zshrc")

	m = newMachine()
	m.put(zshrc, "", dead)
	m.put("link:~/.vimrc", "", linkTo("repo/old-vimrc"))
	plan = []decl{d(zshrc, "", linkTo("repo/zshrc")), d("link:~/.vimrc", "", linkTo("repo/vimrc"))}
	r = c.run(m, plan, nil, options{})
	c.check("a dead link and a link into the repo are replaced unattended", len(r.of(Wrote)) == 2, r.render())
	c.run(m, nil, nil, options{})
	c.check("and removing the line removes the link", m.get(zshrc, "") == absent && m.get("link:~/.vimrc", "") == absent)

	m = newMachine()
	m.put(zshrc, "", linkTo("repo/zshrc"))
	c.run(m, []decl{d(zshrc, "", linkTo("repo/zshrc"))}, nil, options{})
	c.run(m, nil, nil, options{})
	c.check("a repo link already in place is not recorded as the app's", m.get(zshrc, "") == absent)
}

func e05(c *checker) {
	m := newMachine()
	m.put(npmrc, "registry", "https://first")
	r1, r2 := []decl{d(npmrc, "registry", "https://r1")}, []decl{d(npmrc, "registry", "https://r2")}
	c.run(m, r1, nil, options{yes: true})
	m.put(npmrc, "registry", "https://app")
	r := c.run(m, r1, nil, options{})
	c.check("an owned value the app changed is kept and reported", r.outcome("registry") == ChangedOutside && m.get(npmrc, "registry") == "https://app", r.render())
	r = c.run(m, r1, nil, options{yes: true})
	c.check("a yes does not take back a value only the app changed", r.outcome("registry") == ChangedOutside)
	r = c.run(m, r2, nil, options{})
	c.check("when the line changes too it is a conflict, kept", r.outcome("registry") == Conflict && m.get(npmrc, "registry") == "https://app", r.render())
	r = c.run(m, r2, nil, options{attended: true, yes: true})
	c.check("a yes does not write it either, since nothing would keep the app's value", r.outcome("registry") == Conflict && m.get(npmrc, "registry") == "https://app", r.render())
	r = c.run(m, r2, nil, options{overwrite: []string{zshrc}})
	c.check("nor does an overwrite that names another store", r.outcome("registry") == Conflict)
	r = c.run(m, r2, nil, options{overwrite: []string{npmrc}})
	c.check("an overwrite that names the store writes the line", m.get(npmrc, "registry") == "https://r2", r.render())
	c.check("before is still the first value", m.before(npmrc, "registry") == "https://first")
	m.put(npmrc, "registry", "https://app-again")
	c.run(m, r2, nil, options{overwrite: []string{npmrc}})
	c.check("an overwrite also takes back a value only the app changed", m.get(npmrc, "registry") == "https://r2" && m.before(npmrc, "registry") == "https://first")
	c.run(m, nil, nil, options{})
	c.check("and removing the line brings the first value back", m.get(npmrc, "registry") == "https://first")
}

func e06(c *checker) {
	m := newMachine()
	c.run(m, []decl{d(npmrc, "registry", "https://r")}, nil, options{})
	m.put(npmrc, "registry", "https://app")
	r := c.run(m, nil, nil, options{})
	c.check("the app's value stays", m.get(npmrc, "registry") == "https://app")
	c.check("the record is dropped and it is reported", len(m.records) == 0 && r.outcome("registry") == ChangedSince, r.render())
	m.put(npmrc, "registry", "https://r")
	c.check("afterwards the address is the app's", len(c.run(m, nil, nil, options{}).events) == 0 && m.get(npmrc, "registry") == "https://r")
}

func e07(c *checker) {
	m := newMachine()
	m.put(npmrc, "color", "always")
	plan := []decl{d(npmrc, "registry", "https://r")}
	reports := []report{c.run(m, plan, nil, options{})}
	m.put(npmrc, "color", "never")
	reports = append(reports, c.run(m, plan, nil, options{}))
	reports = append(reports, c.run(m, []decl{d(npmrc, "registry", "https://r2")}, nil, options{between: func(m *machine) { m.put(npmrc, "color", "auto") }}))
	c.check("an app's change to another key of the same file does not stop the write", m.get(npmrc, "registry") == "https://r2" && m.get(npmrc, "color") == "auto")
	m.put(npmrc, "color", absent)
	reports = append(reports, c.run(m, plan, nil, options{}))
	reports = append(reports, c.run(m, nil, nil, options{between: func(m *machine) { m.put(npmrc, "color", "late") }}))
	c.check("an undeclared address is never written or removed", m.get(npmrc, "color") == "late")
	untouched := true
	for _, r := range reports {
		for _, e := range r.events {
			untouched = untouched && e.address != "color"
		}
	}
	_, recorded := m.records[key{npmrc, "color"}]
	c.check("nor reported, nor recorded", untouched && !recorded)
}

func e08(c *checker) {
	for _, point := range []Point{Claimed, Written, Based} {
		name := map[Point]string{Claimed: "claimed", Written: "written", Based: "based"}[point]
		m := newMachine()
		m.put(npmrc, "cache", "~/old-cache")
		plan := []decl{d(npmrc, "cache", "~/new-cache"), d(npmrc, "registry", "https://r")}
		cut := c.run(m, plan, nil, options{yes: true, crashAt: point})
		after := c.run(m, plan, nil, options{})
		noisy := false
		for _, e := range after.events {
			noisy = noisy || e.outcome != Wrote
		}
		c.check("cut after "+name+": the next unattended run converges", cut.cut && m.get(npmrc, "cache") == "~/new-cache" && m.get(npmrc, "registry") == "https://r" && !noisy, after.render())
		c.check("cut after "+name+": before is unchanged", m.before(npmrc, "cache") == "~/old-cache" && m.before(npmrc, "registry") == absent)
		c.run(m, nil, nil, options{})
		c.check("cut after "+name+": removing the lines still gives back", m.get(npmrc, "cache") == "~/old-cache" && m.get(npmrc, "registry") == absent)

		m = newMachine()
		m.put(npmrc, "cache", "~/old-cache")
		c.run(m, plan, nil, options{yes: true})
		cut = c.run(m, nil, nil, options{crashAt: point})
		after = c.run(m, nil, nil, options{})
		quiet := true
		for _, e := range after.events {
			quiet = quiet && (e.outcome == GaveBack || e.outcome == Released)
		}
		c.check("release cut after "+name+": the next run gives back, without a false report", cut.cut && m.get(npmrc, "cache") == "~/old-cache" && m.get(npmrc, "registry") == absent && len(m.records) == 0 && quiet, after.render())
	}

	plan := []decl{d(npmrc, "cache", "~/new-cache")}
	m := newMachine()
	m.put(npmrc, "cache", "~/old-cache")
	c.run(m, plan, nil, options{yes: true, crashAt: Claimed})
	m.put(npmrc, "cache", "~/app-cache")
	r := c.run(m, plan, nil, options{})
	c.check("a claim cut off before its write, then changed by the app, is in the way, not a conflict", r.outcome("cache") == InTheWay && m.get(npmrc, "cache") == "~/app-cache", r.render())
	c.run(m, plan, nil, options{yes: true})
	c.run(m, nil, nil, options{})
	c.check("a yes then keeps the app's value, and removing the line brings that one back", m.get(npmrc, "cache") == "~/app-cache")

	m = newMachine()
	m.put(npmrc, "cache", "~/old-cache")
	c.run(m, plan, nil, options{yes: true, crashAt: Claimed})
	m.put(npmrc, "cache", "~/app-cache")
	r = c.run(m, nil, nil, options{})
	c.check("removing the line of such a claim leaves the app's value without a report of a change", r.outcome("cache") == Released && m.get(npmrc, "cache") == "~/app-cache" && len(m.records) == 0, r.render())
}

func e09(c *checker) {
	m := newMachine()
	plan := []decl{{store: npmrc, address: "sign", value: "ssh", when: map[string]string{"SIGNING": "ssh"}}, {store: npmrc, address: "email", ref: "EMAIL"}}
	c.run(m, plan, map[string]string{"SIGNING": "ssh", "EMAIL": "a@x"}, options{})
	c.check("a condition that holds is applied", m.get(npmrc, "sign") == "ssh" && m.get(npmrc, "email") == "a@x")
	r := c.run(m, plan, map[string]string{"SIGNING": "gpg", "EMAIL": "a@x"}, options{})
	_, recorded := m.records[key{npmrc, "sign"}]
	c.check("a condition that turns false releases like a removed line", m.get(npmrc, "sign") == absent && !recorded, r.render())
	c.run(m, plan, map[string]string{"SIGNING": "ssh", "EMAIL": "a@x"}, options{})
	m.put(npmrc, "sign", "ssh-by-app")
	before := m.snapshot()
	r = c.run(m, plan, map[string]string{"EMAIL": "a@x"}, options{})
	c.check("an undecidable condition leaves an applied address and its record as they are", m.snapshot() == before && r.outcome("sign") == Waiting, r.render())
	r = c.run(m, plan, map[string]string{"SIGNING": invalid, "EMAIL": invalid}, options{})
	c.check("an invalid value waits too, for the condition and for the value", m.snapshot() == before && len(r.of(Waiting)) == 2, r.render())
	m = newMachine()
	c.run(m, plan, map[string]string{"SIGNING": "gpg", "EMAIL": "a@x"}, options{})
	before = m.snapshot()
	c.run(m, plan, map[string]string{"EMAIL": "a@x"}, options{})
	c.check("an undecidable condition does not write an address that was not applied", m.snapshot() == before && m.get(npmrc, "sign") == absent)
}

func e10(c *checker) {
	m := newMachine()
	m.put(npmrc, "cache", "~/old-cache")
	work := []decl{d(npmrc, "registry", "https://work"), d(npmrc, "cache", "~/c"), d(zshrc, "", linkTo("repo/zshrc-work"))}
	home := []decl{d(npmrc, "cache", "~/c"), d(npmrc, "color", "always")}
	c.run(m, work, nil, options{yes: true})
	writes := m.store(npmrc).writes
	r := c.run(m, home, nil, options{})
	c.check("what only the old profile declared is given back", m.get(npmrc, "registry") == absent && m.get(zshrc, "") == absent, r.render())
	c.check("what both declare stays, with its first before", m.get(npmrc, "cache") == "~/c" && m.before(npmrc, "cache") == "~/old-cache")
	c.check("the new profile's value is written, in one write of the file", m.get(npmrc, "color") == "always" && m.store(npmrc).writes == writes+1)
}

func e12(c *checker) {
	m := newMachine()
	plan := []decl{d(npmrc, "registry", "https://r"), d(zshrc, "", linkTo("repo/zshrc"))}
	r := c.run(m, plan, nil, options{fail: []string{npmrc}})
	c.check("the other stores are applied", m.get(zshrc, "") == linkTo("repo/zshrc"))
	_, recorded := m.records[key{npmrc, "registry"}]
	c.check("the failed store changes nothing and keeps no record", m.get(npmrc, "registry") == absent && !recorded && r.outcome("registry") == Failed, r.render())
	c.run(m, plan, nil, options{})
	c.check("the next run applies it", m.get(npmrc, "registry") == "https://r")

	m = newMachine()
	m.put(npmrc, "save-exact", "true")
	c.run(m, []decl{d(npmrc, "save-exact", "true")}, nil, options{})
	m.put(npmrc, "save-exact", "app")
	held := m.snapshot()
	c.run(m, []decl{d(npmrc, "save-exact", "true")}, nil, options{overwrite: []string{npmrc}, fail: []string{npmrc}})
	c.check("a failed write leaves the record it had", m.snapshot() == held && m.get(npmrc, "save-exact") == "app")
}

func e13(c *checker) {
	m := newMachine()
	plan := []decl{d(npmrc, "registry", "https://r"), d(npmrc, "cache", "~/c")}
	r := c.run(m, plan, nil, options{between: func(m *machine) { m.put(npmrc, "registry", "https://app") }})
	c.check("nothing of that store is written", m.get(npmrc, "registry") == "https://app" && m.get(npmrc, "cache") == absent && m.store(npmrc).writes == 0, r.render())
	c.check("no record is left from the run", len(m.records) == 0 && r.outcome("cache") == Raced)
	r = c.run(m, plan, nil, options{})
	c.check("the next run decides it again", r.outcome("registry") == InTheWay && m.get(npmrc, "cache") == "~/c", r.render())
}

// e14: events carry no value, so the redaction of the model holds by construction here.
func e14(c *checker) {
	const marker = "s3cr3t-MARKER-91"
	m := newMachine()
	m.put(npmrc, "_authToken", "old-"+marker)
	plan := []decl{{store: npmrc, address: "_authToken", ref: "NPM_TOKEN"}}
	var shown []string
	for _, o := range []options{{}, {yes: true}} {
		values := map[string]string{"NPM_TOKEN": marker}
		r := c.run(m, plan, values, o)
		shown = append(shown, r.render(), m.status())
	}
	m.put(npmrc, "_authToken", "app-"+marker)
	for _, values := range []map[string]string{{"NPM_TOKEN": "new-" + marker}, {}} {
		shown = append(shown, c.run(m, plan, values, options{}).render())
	}
	c.check("the record holds the secret", strings.Contains(m.snapshot(), marker))
	leaked := slices.ContainsFunc(shown, func(s string) bool { return strings.Contains(s, marker) })
	c.check("nothing printed or reported holds it", !leaked)
}

func e16(c *checker) {
	plan := []decl{d(npmrc, "cache", "~/new-cache"), d(npmrc, "registry", "https://r")}
	m := newMachine()
	m.put(npmrc, "cache", "~/old-cache")
	c.run(m, plan, nil, options{yes: true, crashAt: Written})
	r := c.run(m, nil, nil, options{})
	c.check("a write cut off before its base, then the line removed, gives back what was there before", m.get(npmrc, "cache") == "~/old-cache" && m.get(npmrc, "registry") == absent && len(m.records) == 0, r.render())

	m = newMachine()
	m.put(npmrc, "cache", "~/old-cache")
	c.run(m, plan, nil, options{yes: true, crashAt: Written})
	c.run(m, []decl{d(npmrc, "cache", "~/newer-cache")}, nil, options{})
	c.run(m, nil, nil, options{})
	c.check("a write cut off before its base, then a new value, keeps before", m.get(npmrc, "cache") == "~/old-cache")

	m = newMachine()
	m.put(npmrc, "cache", "~/old-cache")
	c.run(m, plan[:1], nil, options{yes: true, crashAt: Claimed})
	m.put(npmrc, "cache", "~/app-cache")
	c.run(m, plan[:1], nil, options{})
	m.put(npmrc, "cache", "~/new-cache")
	c.run(m, nil, nil, options{})
	c.check("a pending value lasts one run, so the owner's later value equal to it stays", m.get(npmrc, "cache") == "~/new-cache")
}

func Test_e01_first_apply_then_quiet(t *testing.T)            { scenario(t, e01) }
func Test_e02_removed_line_gives_back(t *testing.T)           { scenario(t, e02) }
func Test_e03_found_value_is_left(t *testing.T)               { scenario(t, e03) }
func Test_e04_in_the_way(t *testing.T)                        { scenario(t, e04) }
func Test_e05_changed_outside_then_conflict(t *testing.T)     { scenario(t, e05) }
func Test_e06_changed_then_removed(t *testing.T)              { scenario(t, e06) }
func Test_e07_never_touched(t *testing.T)                     { scenario(t, e07) }
func Test_e08_cut_off_runs(t *testing.T)                      { scenario(t, e08) }
func Test_e09_when(t *testing.T)                              { scenario(t, e09) }
func Test_e10_profile_switch(t *testing.T)                    { scenario(t, e10) }
func Test_e12_store_fails(t *testing.T)                       { scenario(t, e12) }
func Test_e13_store_changes_during_run(t *testing.T)          { scenario(t, e13) }
func Test_e14_secret(t *testing.T)                            { scenario(t, e14) }
func Test_e16_cut_after_write_then_line_removed(t *testing.T) { scenario(t, e16) }

// Test_e15_rules_can_fail switches each safety rule off in turn and shows a scenario then fails.
// The model's redact and local_failure have no switch here: an outcome carries no value, and each
// store runs on its own. compare lives in each store's Write, and the file store's test of a
// file that changes during the run fails without it.
func Test_e15_rules_can_fail(t *testing.T) {
	for _, tc := range []struct {
		rule     string
		off      func(*rules)
		scenario func(*checker)
	}{
		{"before_first", func(r *rules) { r.beforeFirst = false }, e08},
		{"keep_changed", func(r *rules) { r.keepChanged = false }, e06},
		{"reclaim", func(r *rules) { r.reclaim = false }, e08},
		{"pending", func(r *rules) { r.pending = false }, e16},
	} {
		c := &checker{rules: safe}
		tc.off(&c.rules)
		tc.scenario(c)
		if len(c.failed) == 0 {
			t.Errorf("without %s, the scenario still passes", tc.rule)
		}
	}
}
