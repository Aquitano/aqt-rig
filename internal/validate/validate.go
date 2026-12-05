// Package validate reads the whole config repo and reports every problem it finds. Of other
// programs it starts only Varlock.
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
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/template"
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
		list = append(list, undefined(plans, declared)...)
	}
	report.add(tools.Repo, list)
	return report, nil
}

// Check is what Run reports without Varlock, so it needs no tool: every problem config.Check
// finds.
func Check(repo string) []Problem {
	_, list := config.Check(repo)
	var report Report
	report.add(repo, list)
	return report.Problems
}

// CheckCommit is Check for a folder that holds only the build's inputs of a commit whose files
// are listed; see config.CheckCommit.
func CheckCommit(dir string, files []config.CommitFile) []Problem {
	var report Report
	report.add(dir, config.CheckCommit(dir, files))
	return report.Problems
}

func (r *Report) add(repo string, list config.Errors) {
	for _, e := range list {
		file := e.Path
		if rel, err := filepath.Rel(repo, e.Path); err == nil {
			file = filepath.ToSlash(rel)
		}
		problem := Problem{File: file, Line: e.Line, Message: e.Message}
		if !slices.Contains(r.Problems, problem) {
			r.Problems = append(r.Problems, problem)
		}
	}
	slices.SortFunc(r.Problems, func(a, b Problem) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Message, b.Message))
	})
}

// checkValues runs Varlock once, without a profile's vars, and adds each value that breaks its
// type. It returns the declared names, which are nil when they could not be read.
func (r *Report) checkValues(ctx context.Context, tools secrets.Tools, plans map[string]config.Plan) ([]string, error) {
	var used []string
	for _, plan := range plans {
		used = append(used, generated.Names(generated.Files(plan))...)
	}
	loaded, err := tools.Values(ctx, nil, used)
	if err != nil {
		return nil, err
	}
	if loaded.NoSchema {
		return []string{}, nil
	}
	if r.unread(tools, loaded.Unread) {
		return nil, nil
	}
	var list config.Errors
	for _, name := range slices.Sorted(maps.Keys(loaded.Items)) {
		item := loaded.Items[name]
		if item.Problem == "" || !item.Set {
			continue
		}
		message := name + ": " + item.Problem
		if item.Sensitive {
			message = name + ": the value is invalid"
		}
		list = append(list, valueError(tools.Repo, name, message))
	}
	r.add(tools.Repo, list)
	return slices.Collect(maps.Keys(loaded.Items)), nil
}

// unread notes why Varlock gave no values, and says whether it gave none.
func (r *Report) unread(tools secrets.Tools, why error) bool {
	switch {
	case why == nil:
		return false
	case errors.Is(why, command.ErrNotFound):
		r.Unchecked = "varlock is not on the tool path, so the values and the variables templates use went unchecked"
		if hint := tools.MissingHint(secrets.Varlock); hint != "" {
			r.Unchecked += "; " + hint
		}
	case errors.Is(why, secrets.ErrNoMiseVersion):
		r.Unchecked = "mise has no version of varlock for this repo, so the values and the variables templates use went unchecked; " + secrets.OrPin(tools.InstallHint(secrets.Varlock), "with mise use, globally with -g or in a mise file in the repo")
	default:
		file := secrets.Schema
		if unread, ok := errors.AsType[secrets.UnreadFileError](why); ok {
			file = unread.File
		}
		r.add(tools.Repo, config.Errors{{Path: filepath.Join(tools.Repo, file), Message: why.Error()}})
	}
	return true
}

// valueError puts a value's problem on the line of .env.local that sets it, else on the line
// of .env.schema that declares it.
func valueError(repo, name, message string) *config.Error {
	setting := regexp.MustCompile(`^\s*(?:export\s+)?` + regexp.QuoteMeta(name) + `\s*=`)
	for _, file := range []string{values.Local, secrets.Schema} {
		path := filepath.Join(repo, file)
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for i, line := range strings.Split(string(data), "\n") {
			if setting.MatchString(line) {
				return &config.Error{Path: path, Line: i + 1, Message: message}
			}
		}
	}
	return &config.Error{Path: filepath.Join(repo, secrets.Schema), Message: message}
}

// undefined finds the variables a template needs in a profile's OS branch, without a default,
// that are neither built-ins, nor the profile's vars, nor declared. Each is on the template's
// first line that uses it, with the profiles that lack it.
func undefined(plans map[string]config.Plan, declared []string) config.Errors {
	type use struct{ path, name string }
	lacking := map[use][]string{}
	var list config.Errors
	for _, profile := range slices.Sorted(maps.Keys(plans)) {
		plan := plans[profile]
		defined := map[string]string{"os": string(plan.OS), "user": ""}
		for _, name := range slices.Concat(declared, slices.Collect(maps.Keys(plan.Vars))) {
			defined[name] = ""
		}
		for _, t := range plan.Templates {
			text, err := template.ReadFile(t.Path)
			if err != nil {
				continue
			}
			_, missing, err := template.Render(text, defined, nil)
			if err != nil {
				continue
			}
			for _, name := range missing {
				lacking[use{t.Path, name}] = append(lacking[use{t.Path, name}], profile)
			}
		}
	}
	known := slices.Concat([]string{"os", "user"}, declared)
	for _, plan := range plans {
		known = slices.AppendSeq(known, maps.Keys(plan.Vars))
	}
	for u, profiles := range lacking {
		text, _ := template.ReadFile(u.path)
		message := fmt.Sprintf("%s is not in %s, the built-ins or the vars of %s %s%s",
			u.name, secrets.Schema, plural("profile", len(profiles)), strings.Join(profiles, ", "), config.Suggest(u.name, known))
		list = append(list, &config.Error{Path: u.path, Line: template.Line(text, u.name), Message: message})
	}
	return list
}

func plural(word string, n int) string {
	if n == 1 {
		return word
	}
	return word + "s"
}
