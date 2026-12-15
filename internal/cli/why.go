package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/doc"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/values"
)

// whyReport is what aqt-rig why says about a path, and what --json prints.
type whyReport struct {
	Path     string    `json:"path"`
	Profile  string    `json:"profile"`
	Declared []whyCall `json:"declared"`
}

type whyCall struct {
	ID     string    `json:"id"`
	Kind   string    `json:"kind"`
	At     string    `json:"at"`
	Via    []string  `json:"via"`
	When   []string  `json:"when"`
	Source string    `json:"source,omitempty"`
	Leaves []whyLeaf `json:"leaves,omitempty"`
}

// whyLeaf is a leaf a part of a file sets, and where its value comes from.
type whyLeaf struct {
	Mode      config.SettingMode `json:"mode,omitempty"`
	Key       string             `json:"key"`
	Source    string             `json:"source"`
	Name      string             `json:"name,omitempty"`
	Value     json.RawMessage    `json:"value,omitempty"`
	Available bool               `json:"available"`
	// Held says, from the records, whether aqt-rig wrote the leaf, found it already as wanted, or
	// does not hold it yet. It never says what was there before.
	Held heldState `json:"held,omitempty"`
	// Fallback says Value comes from .or(), because the value is optional and unset here.
	Fallback bool `json:"fallback,omitempty"`
	// path is the leaf's path, which Key prints.
	path []string
}

type heldState string

const (
	heldWrote  heldState = "wrote"
	heldFound  heldState = "found"
	heldNotYet heldState = "not-yet"
)

func whyCommand(sys *System, g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "why <path>",
		Short:   "Say which line of rig.ts declared a path in the home folder",
		Example: "aqt-rig why ~/.gitconfig",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			found, remembered, err := g.readRepo(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			m, err := g.builtMachine(cmd.Context(), sys, found, remembered, false, false)
			if err != nil {
				return fail(ExitFailed, err)
			}
			plan, err := config.Load(m.repo, m.profile, m.os)
			if err != nil {
				return fail(ExitFailed, err)
			}
			path := homePath(sys, args[0])
			declared := declaring(plan, sys.Home, path)
			if len(declared) == 0 {
				return fail(ExitFailed, fmt.Errorf("%s: no call of profile %s declares it%s", path, plan.Profile, config.Suggest(path, targets(plan))))
			}
			known := config.Known{Facts: values.Facts(sys.Home, values.User(sys.Getenv), plan.OS)}
			if len(values.Names(config.Plan{Calls: declared})) > 0 {
				tools := secrets.Tools{Home: sys.Home, Repo: m.repo, Getenv: sys.Getenv, Environ: sys.Environ, NotChosen: m.notChosen}
				machine, err := values.Load(cmd.Context(), tools, config.Plan{Profile: plan.Profile, OS: plan.OS, Calls: declared}, known.Facts)
				if err != nil {
					return fail(ExitFailed, err)
				}
				known = machine.Known
			}
			report := whyReport{Path: path, Profile: plan.Profile, Declared: make([]whyCall, len(declared))}
			files := generated.Files(config.Plan{Calls: declared})
			for i, c := range declared {
				report.Declared[i] = describeCall(c, known)
				if c.Kind == config.FileCall {
					holds, _, _ := known.Decide(c.When)
					file := files[slices.IndexFunc(files, func(f generated.File) bool { return f.Target == c.Target })]
					markHeld(state.Open(sys.Home), c, holds == config.Holds && rendersAsWritten(state.Open(sys.Home), known, file), report.Declared[i].Leaves)
				}
			}
			if g.json {
				if err := g.document(report); err != nil {
					return fail(ExitFailed, err)
				}
				return nil
			}
			printWhy(sys.Stdout, report)
			return nil
		},
	}
	return cmd
}

// homePath is path as a target of rig.ts names it: under ~/ when it is in the home folder. A path
// that is not ~ or absolute is relative to the folder aqt-rig runs in.
func homePath(sys *System, path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		if !filepath.IsAbs(path) {
			path = filepath.Join(sys.Dir, path)
		}
		if rel, err := filepath.Rel(sys.Home, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			path = "~/" + filepath.ToSlash(rel)
		}
	}
	return strings.TrimSuffix(path, "/")
}

// declaring are the calls of plan for path: the links and file parts with it as their target,
// and the steps whose check names it.
func declaring(plan config.Plan, home, path string) []config.Call {
	same := func(target string) bool {
		return target != "" && filepath.Clean(config.ExpandHome(target, home)) == filepath.Clean(config.ExpandHome(path, home))
	}
	var calls []config.Call
	for _, c := range plan.Calls {
		switch c.Kind {
		case config.LinkCall, config.FileCall:
			if same(c.Target) {
				calls = append(calls, c)
			}
		case config.StepCall:
			if (c.Check.Kind == config.IsLink || c.Check.Kind == config.Exists) && same(c.Check.Arg) {
				calls = append(calls, c)
			}
		case config.CleanCall:
		}
	}
	return calls
}

func targets(plan config.Plan) []string {
	var found []string
	for _, c := range plan.Calls {
		if c.Target != "" && !slices.Contains(found, c.Target) {
			found = append(found, c.Target)
		}
	}
	return found
}

func describeCall(c config.Call, known config.Known) whyCall {
	call := whyCall{ID: c.ID, Kind: string(c.Kind), At: string(c.At), Via: []string{}, When: []string{}}
	for _, site := range c.Via {
		call.Via = append(call.Via, string(site))
	}
	for _, condition := range c.When {
		call.When = append(call.When, condition.String())
	}
	switch c.Kind {
	case config.LinkCall:
		call.Source = c.Source
	case config.FileCall:
		for _, leaf := range c.Doc.Leaves() {
			items := describeLeaf(leaf, known)
			if _, keyWise := c.Format.KeyWise(); keyWise {
				for i := range items {
					items[i].Mode = leaf.Value.SettingMode()
					if leaf.Value.Preference != "" {
						items[i].Source = "preference"
						items[i].Name = leaf.Value.Preference
					}
				}
			}
			call.Leaves = append(call.Leaves, items...)
		}
	case config.StepCall, config.CleanCall:
	}
	return call
}

// describeLeaf says where a leaf's value comes from: one entry for a literal, and one for each
// value of the machine it reads, such as each part of fmt.
func describeLeaf(leaf config.Leaf, known config.Known) []whyLeaf {
	refs := machineValues(leaf.Value)
	if len(refs) == 0 {
		return []whyLeaf{{Key: leaf.Key(), path: leaf.Path, Source: "literal", Value: json.RawMessage(leaf.Value.JSON()), Available: true}}
	}
	described := make([]whyLeaf, 0, len(refs))
	for _, ref := range refs {
		item := whyLeaf{Key: leaf.Key(), path: leaf.Path, Name: ref.Name}
		switch ref.Kind {
		case config.RefFact:
			item.Source = "fact"
			value, ok := known.Facts[config.Fact(ref.Name)]
			item.Available = ok
			if ok {
				item.Value, _ = json.Marshal(value)
			}
		case config.RefEnv, config.RefFmt:
			describeEnv(ref, known, &item)
		}
		described = append(described, item)
	}
	return described
}

func describeEnv(ref config.Ref, known config.Known, item *whyLeaf) {
	item.Source = "env"
	value, ok := known.Values[ref.Name]
	item.Available = ok && !slices.Contains(known.Unavailable, ref.Name)
	switch {
	case item.Available:
		if !slices.Contains(known.Sensitive, ref.Name) {
			item.Value, _ = json.Marshal(value)
		}
	case ref.Or != nil && slices.Contains(known.Unset, ref.Name) && !slices.Contains(known.Unavailable, ref.Name):
		resolved := known.Resolve(config.Value{Kind: config.Reference, Ref: &ref})
		if len(resolved.Missing) == 0 {
			item.Fallback = true
			if len(resolved.Sensitive) == 0 {
				item.Value = json.RawMessage(resolved.Value.JSON())
			}
		}
	}
}

// machineValues are the values of the machine v reads, with fmt opened into its parts and a
// fallback left with the value it stands in for.
func machineValues(v config.Value) []config.Ref {
	switch v.Kind {
	case config.Reference:
		if v.Ref.Kind != config.RefFmt {
			return []config.Ref{*v.Ref}
		}
		var refs []config.Ref
		for _, part := range v.Ref.Parts {
			refs = append(refs, machineValues(part)...)
		}
		return refs
	case config.List:
		var refs []config.Ref
		for _, item := range v.Items {
			refs = append(refs, machineValues(item)...)
		}
		return refs
	case config.Object:
		var refs []config.Ref
		for _, m := range v.Members {
			refs = append(refs, machineValues(m.Value)...)
		}
		return refs
	case config.Literal:
	}
	return nil
}

func printWhy(w io.Writer, report whyReport) {
	for _, c := range report.Declared {
		_, _ = fmt.Fprintf(w, "%s %s\n", c.Kind, c.ID[strings.IndexByte(c.ID, ':')+1:])
		_, _ = fmt.Fprintf(w, "  at      %s\n", c.At)
		for _, site := range c.Via {
			_, _ = fmt.Fprintf(w, "  via     %s\n", site)
		}
		for _, condition := range c.When {
			_, _ = fmt.Fprintf(w, "  when    %s\n", condition)
		}
		if c.Source != "" {
			_, _ = fmt.Fprintf(w, "  source  %s\n", c.Source)
		}
		for _, leaf := range c.Leaves {
			key, mode := leaf.Key, ""
			if leaf.Mode != "" {
				mode = " [" + string(leaf.Mode) + "]"
				if leaf.Source == "preference" {
					mode += " from " + leaf.Name
				}
			}
			if key == "" {
				key = "its content"
			}
			_, _ = fmt.Fprintf(w, "  sets    %s: %s%s\n", key, leafText(leaf), heldText(leaf.Held)+mode)
		}
	}
}

// markHeld says for each leaf of a file part whether aqt-rig holds it, from the file's records. A
// file written whole holds the leaves of a part only while the part holds here and the file
// renders as aqt-rig last wrote it.
func markHeld(store state.Store, c config.Call, holds bool, leaves []whyLeaf) {
	stored, ok, _ := store.Records(c.Target)
	format, keyWise := c.Format.KeyWise()
	for j := range leaves {
		leaves[j].Held = heldNotYet
		if !ok || !keyWise && !holds {
			continue
		}
		path := leaves[j].path
		for _, r := range stored.Records {
			// A file written whole has one record, its content, which holds every leaf.
			whole := !keyWise && len(r.Address) == 0
			if whole || len(path) == len(r.Address) && (len(path) == 0 || doc.SameLeaf(format, path, r.Address)) {
				leaves[j].Held = heldWrote
				if bytes.Equal(r.Before, r.Base) {
					leaves[j].Held = heldFound
				}
			}
		}
	}
}

// rendersAsWritten says whether what a file written whole renders to now is what its record says
// aqt-rig last wrote or found there. A leaf added to rig.ts since, or an update apply kept back,
// makes the file one that aqt-rig does not hold yet.
func rendersAsWritten(store state.Store, known config.Known, file generated.File) bool {
	if _, keyWise := file.Format.KeyWise(); keyWise {
		return true
	}
	stored, ok, _ := store.Records(file.Target)
	if !ok || stored.Format != string(file.Format) || len(stored.Records) != 1 {
		return false
	}
	base, err := doc.UnmarshalTyped(stored.Records[0].Base)
	rendering := generated.Render(known, file)
	return err == nil && base != nil && len(rendering.Missing) == 0 && rendering.Err == nil && sameText(base.Text, rendering.Text)
}

func sameText(a, b string) bool {
	return newlines.Replace(a) == newlines.Replace(b)
}

var newlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func heldText(h heldState) string {
	switch h {
	case heldWrote:
		return "; aqt-rig wrote it"
	case heldFound:
		return "; aqt-rig found it already so"
	case heldNotYet:
		return "; aqt-rig does not hold it yet"
	}
	return ""
}

func leafText(leaf whyLeaf) string {
	name := map[string]string{"env": "env.", "fact": "m."}[leaf.Source] + leaf.Name
	switch {
	case leaf.Source == "literal" || leaf.Source == "preference":
		return string(leaf.Value)
	case leaf.Fallback && leaf.Value != nil:
		return name + ", not set here, falls back to " + string(leaf.Value)
	case leaf.Fallback:
		return name + ", not set here, uses fallback"
	case leaf.Value != nil:
		return name + ", here " + string(leaf.Value)
	case leaf.Available:
		return name + ", set here"
	}
	return name + ", not set here"
}
