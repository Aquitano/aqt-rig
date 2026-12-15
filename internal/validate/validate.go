// Package validate reads the whole config repo and reports every problem it finds. Of other
// programs it starts only Varlock, git and tsc, and those only in a repo the user chose.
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
	"github.com/Aquitano/aqt-rig/internal/rigts"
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

// Report is every problem, sorted by file and line, and what went unchecked and why: the values,
// and the types.
type Report struct {
	Problems       []Problem
	Unchecked      string
	TypesUnchecked string
}

// Run checks the repo tools names, then its types. untyped is why .rig/aqt-rig.ts types every
// value as text, or nil. Its error is a file it could not read for a reason that is not the
// config's. In a repo the user did not choose it checks only what needs no program: neither
// Varlock, git nor tsc runs, since the repo's config can make each start other programs.
func Run(ctx context.Context, tools secrets.Tools, untyped error) (Report, error) {
	plans, list := config.Check(tools.Repo)
	leftover, err := profileValues(tools.Repo, plans)
	if err != nil {
		return Report{}, err
	}
	list = append(list, leftover.InRepo(tools.Repo)...)
	var report Report
	declared, err := report.checkValues(ctx, tools, plans)
	if err != nil {
		return Report{}, err
	}
	if declared != nil {
		list = append(list, undefined(tools.Repo, plans, declared).InRepo(tools.Repo)...)
		list = append(list, exposed(tools.Repo, plans, declared).InRepo(tools.Repo)...)
	}
	rig, rigErr := config.LoadRig(tools.Repo)
	list = append(list, rigts.CheckModules(tools.Repo, rig.Pin).InRepo(tools.Repo)...)
	extensions, err := rigts.CheckExtensions(tools.Repo)
	if err != nil {
		return Report{}, err
	}
	list = append(list, extensions.InRepo(tools.Repo)...)
	report.add(list)
	if tools.NotChosen {
		return report, nil
	}
	if err := report.checkIgnored(ctx, tools.Repo, plans); err != nil {
		return Report{}, err
	}
	report.noteUntyped(untyped)
	// Without a rig.yaml that loads, nothing wrote the helper tsc reads.
	if rigErr == nil {
		report.checkTypes(ctx, tools, untyped)
	}
	return report, nil
}

// checkIgnored adds each file at or under an input of a plan that is on disk, not in HEAD, and
// ignored by git, with the rule that ignores it. An unattended run holds back while such a file
// is there, and no commit takes it to another machine. It adds .env.local when git does not ignore
// it, as values.FindUnguarded finds it.
func (r *Report) checkIgnored(ctx context.Context, repo string, plans map[string]config.Plan) error {
	if !git.InWorkTree(ctx, repo) {
		return nil
	}
	inputs := []string{secrets.Schema, config.MachinesFile}
	for _, plan := range plans {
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
	unguarded, err := values.FindUnguarded(ctx, repo)
	if err != nil {
		return err
	}
	for _, u := range unguarded {
		list = append(list, &config.Error{Path: u.File, Message: u.Problem()})
	}
	r.add(list)
	return nil
}

// currentEnv is the header line that had Varlock read .env.<profile> for the profile aqt-rig gave
// it as RIG_PROFILE, which it no longer gives.
var currentEnv = regexp.MustCompile(`^\s*#.*@currentEnv\s*=\s*\$RIG_PROFILE\b`)

// profileValues finds what is left of the values per profile that aqt-rig no longer supports: the
// @currentEnv=$RIG_PROFILE line of .env.schema, and the .env.<profile> and .env.<profile>.local of
// each profile, named as the disk spells them, each with where its values go instead.
func profileValues(repo string, plans map[string]config.Plan) (config.Errors, error) {
	var list config.Errors
	schema := filepath.Join(repo, secrets.Schema)
	if line, _ := lastLine(schema, currentEnv); line > 0 {
		list = append(list, &config.Error{Path: schema, Line: line, Message: "aqt-rig no longer gives Varlock RIG_PROFILE or supports .env.<profile> files; " +
			"move their values into module arguments in rig.ts, delete this line and the RIG_PROFILE item, and write @optional for a value that @required=forEnv() asked only of one profile"})
	}
	entries, err := os.ReadDir(repo)
	if err != nil {
		return nil, fmt.Errorf("list the values files of the repo: %w", err)
	}
	for _, entry := range entries {
		file := entry.Name()
		if strings.EqualFold(file, secrets.Schema) || strings.EqualFold(file, values.Local) {
			continue
		}
		for profile := range plans {
			var message string
			switch {
			case strings.EqualFold(file, ".env."+profile):
				message = "aqt-rig no longer supports .env.<profile> files; pass each value in it as an argument to a module that profile " + profile + " calls in rig.ts, then delete the file"
			case strings.EqualFold(file, ".env."+profile+".local"):
				message = "aqt-rig no longer supports .env.<profile>.local files; move each value in it into " + values.Local + ", which rig.ts reads as env.NAME, or into an argument of a module that profile " + profile + " calls in rig.ts, then delete the file"
			default:
				continue
			}
			list = append(list, &config.Error{Path: filepath.Join(repo, file), Message: message})
		}
	}
	return list, nil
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
func CheckCommit(dir string, files []config.CommitFile, skillNames bool) Report {
	var report Report
	report.add(config.CheckCommit(dir, files, skillNames))
	return report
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

// declared are the values Varlock gives, by name.
type declared map[string]secrets.Value

// checkValues runs Varlock once, as apply runs it, and adds each value that breaks its type. A
// value a machine has not set yet is no problem of the repo, and neither is one a function such as
// exec() or a plugin's gave none here, or one made of such a value. It returns the values Varlock
// gives, which are nil when they could not be read.
func (r *Report) checkValues(ctx context.Context, tools secrets.Tools, plans map[string]config.Plan) (declared, error) {
	var used []string
	for _, plan := range plans {
		used = append(used, values.Names(plan)...)
	}
	loaded, err := tools.Values(ctx, used)
	if err != nil {
		return nil, err
	}
	if r.unread(tools, loaded.Unread) {
		return nil, nil
	}
	var list config.Errors
	for _, name := range slices.Sorted(maps.Keys(loaded.Items)) {
		item := loaded.Items[name]
		if item.Problem == "" || item.Missing() {
			continue
		}
		message := name + ": " + item.Problem
		if item.Sensitive {
			message = name + ": the value is invalid"
		}
		path, line, text := takenFrom(tools.Repo, name)
		machineMade := callsFunction.MatchString(text) || dependencyFailed.MatchString(item.Problem)
		if !item.Set && machineMade && !misused.MatchString(item.Problem) {
			continue
		}
		list = append(list, &config.Error{Path: path, Line: line, Message: message})
	}
	r.add(list.InRepo(tools.Repo))
	return loaded.Items, nil
}

// unread notes why Varlock gave no values, and says whether it gave none.
func (r *Report) unread(tools secrets.Tools, why error) bool {
	switch {
	case why == nil:
		return false
	case errors.Is(why, secrets.ErrNotChosen):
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

// noteUntyped notes that .rig/aqt-rig.ts types every value as public text, and why, after anything
// else that went unchecked.
func (r *Report) noteUntyped(why error) {
	if why == nil {
		return
	}
	note := "the value types in .rig/aqt-rig.ts fell back to text"
	switch {
	case r.Unchecked == "":
		r.Unchecked = note + ", since " + why.Error()
	case errors.Is(why, command.ErrNotFound), errors.Is(why, secrets.ErrNoMiseVersion):
		r.Unchecked += ", and " + note
	default:
		r.Unchecked += "; " + note + ", since " + why.Error()
	}
}

var (
	// callsFunction matches a line whose value is a function call, such as exec(`pass show token`).
	callsFunction = regexp.MustCompile(`^[^=]*=\s*[A-Za-z_]\w*\(`)
	// dependencyFailed is Varlock's problem for a value made of another that has a problem of its
	// own, such as "Bearer ${TOKEN}". That one is reported where it is wrong.
	dependencyFailed = regexp.MustCompile(`^Dependency \S+ is invalid$`)
	// misused is Varlock's problem for a function called in a way that fails on every machine: a
	// reference to a name the schema does not have, the wrong number or kind of arguments, or an
	// argument that has to be written out or is out of range. An unknown function is not one,
	// since a plugin's function is unknown only where the plugin did not load.
	misused = regexp.MustCompile(`^(?:` + strings.Join([]string{
		`\w+\(\): expects (?:exactly|at least|at most) \d+ `,
		`\w+\(\): Resolver (?:does not support|expects only) key-value args`,
		`After switching to key-value function args`,
		`\w+\(\): (?:\w+\(\) )?[\w ]*(?:must be|expects) a (?:single )?static `,
		`(?:ref|regex|randomNum|randomHex|randomString)\(\): `,
		`generateOtp\(\): (?:digits|period|algorithm|encoding) `,
		`cache\(\): cannot cache `,
	}, "|") + `)`)
)

// takenFrom is the file, line number and text of the line Varlock takes the value of name from:
// the line of .env.local that sets it, else the line of .env.schema that declares it.
func takenFrom(repo, name string) (string, int, string) {
	declaring := regexp.MustCompile(`^\s*(?:export\s+)?` + regexp.QuoteMeta(name) + `\s*=`)
	// An empty value sets nothing in Varlock, so a last line for the name that is empty leaves the
	// value to the schema.
	empty := regexp.MustCompile(`^[^=]*=\s*(?:#.*)?$`)
	local := filepath.Join(repo, values.Local)
	if line, text := lastLine(local, declaring); line > 0 && !empty.MatchString(text) {
		return local, line, text
	}
	schema := filepath.Join(repo, secrets.Schema)
	line, text := lastLine(schema, declaring)
	return schema, line, text
}

// lastLine is the number and text of the last line of the file that pattern matches, or 0. Varlock
// takes the last line that sets a name.
func lastLine(path string, pattern *regexp.Regexp) (int, string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, ""
	}
	number, text := 0, ""
	for i, line := range strings.Split(string(data), "\n") {
		if pattern.MatchString(line) {
			number, text = i+1, line
		}
	}
	return number, text
}

// use is a name of .env.schema a call reads, at the place of the call.
type use struct {
	site config.Site
	name string
}

// uses finds each name of .env.schema that refs gives of a call and that holds, with the profiles
// that make the call, in order.
func uses(plans map[string]config.Plan, refs func(config.Call) []config.Ref, holds func(name string) bool) map[use][]string {
	found := map[use][]string{}
	for _, profile := range slices.Sorted(maps.Keys(plans)) {
		for _, c := range plans[profile].Calls {
			for _, ref := range refs(c) {
				u := use{c.At, ref.Name}
				if ref.Kind == config.RefEnv && holds(ref.Name) && !slices.Contains(found[u], profile) {
					found[u] = append(found[u], profile)
				}
			}
		}
	}
	return found
}

// at is a problem on the line of the call that made the use.
func (u use) at(repo, message string) *config.Error {
	return &config.Error{Path: filepath.Join(repo, filepath.FromSlash(u.site.File())), Line: u.site.Line(), Message: message}
}

// undefined finds each value a call reads that .env.schema does not declare, on the line of the
// call, with the profiles that make it.
func undefined(repo string, plans map[string]config.Plan, declarations declared) config.Errors {
	undeclared := func(name string) bool {
		_, ok := declarations[name]
		return !ok
	}
	lacking := uses(plans, config.Call.Refs, undeclared)
	// By name, since one declaration serves every use: a sensitive one would fail any public-only use.
	publicOnly := map[string]bool{}
	for u := range uses(plans, config.Call.OutsideContent, undeclared) {
		publicOnly[u.name] = true
	}
	names := slices.Sorted(maps.Keys(declarations))
	var list config.Errors
	for u, profiles := range lacking {
		message := fmt.Sprintf("%s is not in %s, so Varlock gives it no value; %s it", u.name, secrets.Schema, profilesThat(profiles, "reads", "read"))
		if suggestion := config.Suggest(u.name, names); suggestion != "" {
			message += suggestion + " "
		} else {
			message += "; "
		}
		list = append(list, u.at(repo, message+"help: "+values.DeclareHint(u.name, publicOnly[u.name])))
	}
	return list
}

// exposed finds each value a call puts outside a file's content that Varlock reports as
// sensitive, on the line of the call, with the profiles that make it. apply refuses such a call on
// a machine of those profiles.
func exposed(repo string, plans map[string]config.Plan, values declared) config.Errors {
	sensitive := uses(plans, config.Call.OutsideContent, func(name string) bool {
		return values[name].Sensitive
	})
	var list config.Errors
	for u, profiles := range sensitive {
		message := fmt.Sprintf("%v; %s it there", config.ExposedError{u.name}, profilesThat(profiles, "puts", "put"))
		list = append(list, u.at(repo, message))
	}
	return list
}

// profilesThat names the profiles before the verb, as "profile lin reads" or "profiles lin, mac
// read".
func profilesThat(profiles []string, one, many string) string {
	if len(profiles) == 1 {
		return "profile " + profiles[0] + " " + one
	}
	return "profiles " + strings.Join(profiles, ", ") + " " + many
}
