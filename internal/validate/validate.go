// Package validate reads the whole config repo and reports every problem it finds. Of other
// programs it starts only Varlock and git.
package validate

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/values"
)

// Problem is one thing wrong in the config. File is a slash path relative to the repo, and Line
// is 0 for a problem with the whole file.
type Problem struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Message string `json:"message"`
}

func (p Problem) String() string {
	if p.Line == 0 {
		return p.File + ": " + p.Message
	}
	return fmt.Sprintf("%s:%d: %s", p.File, p.Line, p.Message)
}

// Report is every problem, sorted by file and line, and what went unchecked and why.
type Report struct {
	Problems  []Problem
	Unchecked string
}

// Run checks the repo tools names. Its error is a file it could not read for a reason that is
// not the config's.
func Run(ctx context.Context, tools secrets.Tools) (Report, error) {
	plans, list := config.Check(tools.Repo)
	var report Report
	declared, err := report.checkValues(ctx, tools, plans)
	if err != nil {
		return Report{}, err
	}
	if declared != nil {
		list = append(list, undefined(tools.Repo, plans, declared).InRepo(tools.Repo)...)
	}
	report.add(list)
	if err := report.checkIgnored(ctx, tools.Repo, plans); err != nil {
		return Report{}, err
	}
	return report, nil
}

// checkIgnored adds each file at or under an input of a plan that is on disk, not in HEAD, and
// ignored by git, with the rule that ignores it. An unattended run holds back while such a file
// is there, and no commit takes it to another machine.
func (r *Report) checkIgnored(ctx context.Context, repo string, plans map[string]config.Plan) error {
	if !git.InWorkTree(ctx, repo) {
		return nil
	}
	inputs := []string{secrets.Schema, config.MachinesFile}
	for profile, plan := range plans {
		if committed, ok := secrets.CommittedValues(profile); ok {
			inputs = append(inputs, committed)
		}
		inputs = append(inputs, plan.Inputs...)
	}
	slices.Sort(inputs)
	departed, err := git.Repo{Dir: repo}.Departures(ctx, slices.Compact(inputs))
	if err != nil {
		return fmt.Errorf("compare the inputs with HEAD: %w", err)
	}
	var list config.Errors
	for _, d := range departed {
		if d.IgnoredBy == nil {
			continue
		}
		message := fmt.Sprintf("ignored by %s and not in HEAD, so no other machine gets it, and an unattended run here holds back until it is committed or removed", d.IgnoredBy)
		list = append(list, &config.Error{Path: d.File, Message: message})
	}
	// The profile "" checks .env.local alone, which needs no profile, so also a repo whose rig.ts
	// builds no profile.
	for _, profile := range append([]string{""}, slices.Sorted(maps.Keys(plans))...) {
		unguarded, err := values.FindUnguarded(ctx, repo, profile)
		if err != nil {
			return fmt.Errorf("ask git which values files it ignores: %w", err)
		}
		for _, u := range unguarded {
			list = append(list, &config.Error{Path: u.File, Message: u.Problem()})
		}
	}
	r.add(list)
	return nil
}

// Check is what Run reports without Varlock, so it needs no tool: every problem config.Check
// finds.
func Check(repo string) []Problem {
	_, list := config.Check(repo)
	var report Report
	report.add(list)
	return report.Problems
}

// CheckCommit is Check for a folder that holds only the build's inputs of a commit whose files
// are listed; see config.CheckCommit.
func CheckCommit(dir string, files []config.CommitFile) []Problem {
	var report Report
	report.add(config.CheckCommit(dir, files))
	return report.Problems
}

func (r *Report) add(list config.Errors) {
	for _, e := range list {
		problem := Problem{File: e.Path, Line: e.Line, Message: e.Message}
		if !slices.Contains(r.Problems, problem) {
			r.Problems = append(r.Problems, problem)
		}
	}
	slices.SortFunc(r.Problems, func(a, b Problem) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Message, b.Message))
	})
}

// checkValues runs Varlock once per profile, as apply runs it there, and adds each value that
// breaks its type. A value a machine has not set yet is no problem of the repo. It returns the
// names Varlock gives each profile, which are nil when they could not be read.
func (r *Report) checkValues(ctx context.Context, tools secrets.Tools, plans map[string]config.Plan) (map[string][]string, error) {
	profiles := slices.Sorted(maps.Keys(plans))
	if len(profiles) == 0 {
		profiles = []string{""}
	}
	declared := map[string][]string{}
	for _, profile := range profiles {
		tools.Profile = profile
		loaded, err := tools.Values(ctx, values.Names(plans[profile]))
		if err != nil {
			return nil, err
		}
		if loaded.NoSchema {
			return declared, nil
		}
		if r.unread(tools, loaded.Unread) {
			return nil, nil
		}
		var list config.Errors
		for _, name := range slices.Sorted(maps.Keys(loaded.Items)) {
			declared[profile] = append(declared[profile], name)
			item := loaded.Items[name]
			if item.Problem == "" || !item.Set {
				continue
			}
			message := name + ": " + item.Problem
			if item.Sensitive {
				message = name + ": the value is invalid"
			}
			list = append(list, valueError(tools.Repo, profile, name, message))
		}
		r.add(list.InRepo(tools.Repo))
	}
	return declared, nil
}

// unread notes why Varlock gave no values, and says whether it gave none.
func (r *Report) unread(tools secrets.Tools, why error) bool {
	switch {
	case why == nil:
		return false
	case errors.Is(why, command.ErrNotFound):
		r.Unchecked = "varlock is not on the tool path, so the values and the names rig.ts reads went unchecked"
		if hint := tools.MissingHint(secrets.Varlock); hint != "" {
			r.Unchecked += "; " + hint
		}
	case errors.Is(why, secrets.ErrNoMiseVersion):
		r.Unchecked = "mise has no version of varlock for this repo, so the values and the names rig.ts reads went unchecked; " + secrets.OrPin(tools.InstallHint(secrets.Varlock), "with mise use, globally with -g or in a mise file in the repo")
	default:
		file := secrets.Schema
		if unread, ok := errors.AsType[secrets.UnreadFileError](why); ok {
			file = unread.File
		}
		r.add(config.Errors{{Path: file, Message: why.Error()}})
	}
	return true
}

// valueError puts a value's problem on the line that sets it in the file Varlock takes it from
// for the profile, the one that wins first, else on the line of .env.schema that declares it.
func valueError(repo, profile, name, message string) *config.Error {
	declaring := `^\s*(?:export\s+)?` + regexp.QuoteMeta(name) + `\s*=`
	// An empty value sets nothing in Varlock, so a line that sets the value holds one.
	setting := regexp.MustCompile(declaring + `\s*[^\s#]`)
	files := []string{values.Local}
	if profile != "" {
		committed, local := secrets.ProfileFiles(profile)
		files = []string{local, committed, values.Local}
	}
	for _, file := range files {
		if line := lineOf(filepath.Join(repo, file), setting); line > 0 {
			return &config.Error{Path: filepath.Join(repo, file), Line: line, Message: message}
		}
	}
	schema := filepath.Join(repo, secrets.Schema)
	return &config.Error{Path: schema, Line: lineOf(schema, regexp.MustCompile(declaring)), Message: message}
}

// lineOf is the number of the first line of the file that pattern matches, or 0.
func lineOf(path string, pattern *regexp.Regexp) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	for i, line := range strings.Split(string(data), "\n") {
		if pattern.MatchString(line) {
			return i + 1
		}
	}
	return 0
}

// undefined finds each value a call reads as vars.NAME or secret.NAME that .env.schema does not
// declare for the profile, on the line of the call, with the profiles that make it.
func undefined(repo string, plans map[string]config.Plan, declared map[string][]string) config.Errors {
	type use struct {
		site config.Site
		name string
	}
	lacking := map[use][]string{}
	for _, profile := range slices.Sorted(maps.Keys(plans)) {
		for _, c := range plans[profile].Calls {
			for _, name := range schemaNames(c.Refs()) {
				u := use{c.At, name}
				if !slices.Contains(declared[profile], name) && !slices.Contains(lacking[u], profile) {
					lacking[u] = append(lacking[u], profile)
				}
			}
		}
	}
	var list config.Errors
	for u, profiles := range lacking {
		reads := "reads"
		if len(profiles) > 1 {
			reads = "read"
		}
		message := fmt.Sprintf("%s is not in %s; %s %s %s it%s",
			u.name, secrets.Schema, plural("profile", len(profiles)), strings.Join(profiles, ", "), reads, config.Suggest(u.name, declared[profiles[0]]))
		list = append(list, &config.Error{Path: filepath.Join(repo, filepath.FromSlash(u.site.File())), Line: u.site.Line(), Message: message})
	}
	return list
}

// schemaNames are the names of .env.schema that refs read.
func schemaNames(refs []config.Ref) []string {
	var names []string
	for _, ref := range refs {
		if ref.Kind == config.RefVar || ref.Kind == config.RefSecret {
			names = append(names, ref.Name)
		}
	}
	return names
}

func plural(word string, n int) string {
	if n == 1 {
		return word
	}
	return word + "s"
}
