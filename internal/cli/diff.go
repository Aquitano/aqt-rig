package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/doc"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
	"github.com/Aquitano/aqt-rig/internal/values"
)

func diffCommand(sys *System, g *globals) *cobra.Command {
	var exitCode, showContent bool
	cmd := &cobra.Command{
		Use:     "diff [<file>]",
		Short:   "Show how generated files differ from what the profile wants",
		Example: "aqt-rig diff ~/.gitconfig",
		Args: func(cmd *cobra.Command, args []string) error {
			if showContent && len(args) == 0 {
				return errors.New("--show-content needs one file to inspect")
			}
			return cobra.MaximumNArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			found, remembered, err := g.readRepo(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			m, err := g.builtMachine(cmd.Context(), sys, found, remembered, false, true)
			switch {
			case errors.Is(err, errQuiet):
				return err
			case err != nil:
				return fail(ExitFailed, err)
			}
			plan, err := config.Load(m.repo, m.profile, m.os)
			if err != nil {
				return fail(ExitFailed, err)
			}
			files := generated.Files(plan)
			if len(args) == 1 {
				file, ok := generated.Find(files, args[0], sys.Home)
				if !ok {
					return fmt.Errorf("%s: %w", args[0], apply.ErrUnknownFile)
				}
				files = []generated.File{file}
			}
			tools := secrets.Tools{Home: sys.Home, Repo: m.repo, Getenv: sys.Getenv, Environ: sys.Environ, NotChosen: m.notChosen}
			machine, err := values.Load(cmd.Context(), tools, plan, values.Facts(sys.Home, values.User(sys.Getenv), plan.OS))
			if err != nil {
				return fail(ExitFailed, err)
			}
			before, err := state.Open(sys.Home).Load()
			if err != nil {
				return fail(ExitFailed, err)
			}
			p := g.printer(sys)
			printValueWarnings(cmd.Context(), p, m, machine.Problems)
			env := generated.Env{
				Repo: m.repo, Home: sys.Home, Store: state.Open(sys.Home), Profile: plan.Profile, Recorded: links.OwnPaths(before.Links), Known: machine.Known,
			}
			if len(args) == 0 {
				released, err := generated.Released(env, files)
				if err != nil {
					return fail(ExitFailed, err)
				}
				files = append(files, released...)
			}
			differ := printComparisons(p, generated.Compare(env, files, machine.Hidden()), showContent)
			g.result = struct {
				Files []diffFile `json:"files"`
			}{differ}
			if len(differ) > 0 && exitCode {
				return fail(ExitAttention, errQuiet)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&exitCode, "exit-code", false, "exit with 3 when a file differs")
	cmd.Flags().BoolVar(&showContent, "show-content", false, "show one file's diff even if Git or npm may have added credentials. Values marked sensitive stay hidden")
	return cmd
}

// printValueWarnings warns of the values problems, and of a values file git does not ignore in a
// repo the user chose, since only there does git run.
func printValueWarnings(ctx context.Context, p printer, m machine, problems []string) {
	if !m.notChosen {
		unguarded, err := values.FindUnguarded(ctx, m.repo)
		if err != nil {
			p.line(apply.Warn, "values", err.Error())
		}
		for _, u := range unguarded {
			p.line(apply.Warn, "values", u.Problem())
		}
	}
	for _, problem := range problems {
		p.line(apply.Warn, "values", problem)
	}
}

// diffFile is how a generated file differs, as diff says it to people and to --json.
type diffFile struct {
	Target     string            `json:"target"`
	Difference status.Difference `json:"difference"`
	Leaves     []diffLeaf        `json:"leaves,omitempty"`
	// Hidden says a whole-file diff was withheld.
	Hidden bool   `json:"hidden,omitempty"`
	Diff   string `json:"diff,omitempty"`
}

// diffLeaf is a leaf of a file written key by key. Want and Holds are nil where Hidden says
// either may be sensitive, and where apply gives back a value of the records. Reason is reset
// where apply puts the declared value back over an app's change.
type diffLeaf struct {
	Path            string           `json:"path"`
	Segments        []string         `json:"segments"`
	Want            *doc.Value       `json:"want"`
	Holds           *doc.Value       `json:"holds"`
	Hidden          bool             `json:"hidden"`
	Then            string           `json:"then"`
	ThenCode        apply.KeyOutcome `json:"then_code"`
	Reason          apply.Reason     `json:"reason,omitempty"`
	givesBack, kept bool
	// wants and holds are Want and Holds as the text shows them.
	wants, holds string
}

func printComparisons(p printer, comparisons []generated.Comparison, showContent bool) []diffFile {
	differ := []diffFile{}
	for _, c := range comparisons {
		if c.Difference == generated.Same {
			continue
		}
		file := diffFile{Target: c.Target, Difference: status.DifferenceOf(c.Difference)}
		switch c.Difference {
		case generated.Differs:
			file.printDifference(p, c, showContent)
		case generated.NotGenerated:
			p.line(apply.Warn, "file", c.Target+": not generated yet")
		case generated.WaitsForValues:
			p.line(apply.Warn, "file", c.Target+": waits for "+joinNames(c.Missing))
		case generated.CannotRender:
			p.line(apply.Fail, "file", fmt.Sprintf("%s: its parts cannot render: %v", c.Target, c.Err))
		case generated.CannotRead:
			p.line(apply.Fail, "file", fmt.Sprintf("%s: cannot be read: %v", c.Target, c.Err))
		case generated.Obstructed:
			p.line(apply.Warn, "file", fmt.Sprintf("%s: %s is in the way; apply in a terminal asks to replace it", c.Target, c.Found))
		case generated.Same:
		}
		differ = append(differ, file)
	}
	if len(differ) == 0 {
		p.line(apply.OK, "files", "all generated files hold what the profile wants")
	}
	return differ
}

func (file *diffFile) printDifference(p printer, c generated.Comparison, showContent bool) {
	message := c.Target + " differs from what the profile wants"
	switch {
	case len(c.Leaves) > 0:
		file.Leaves = leavesOf(c)
		p.line(apply.Warn, "file", message+":")
		printLeaves(p.w, *file)
	case c.Hidden:
		file.Hidden = true
		p.line(apply.Warn, "file", message+". It holds sensitive values, so the diff is hidden")
	case !showContent && mayHoldCredentials(c.File):
		file.Hidden = true
		p.line(apply.Warn, "file", message+". Git or npm may have added credentials. To inspect it privately, run aqt-rig diff --show-content "+command.ShellArg(c.Target))
	default:
		file.Diff = withFinalNewline(c.Diff)
		p.line(apply.Warn, "file", message+":")
		fmt.Fprint(p.w, file.Diff)
	}
}

func mayHoldCredentials(file generated.File) bool {
	target := strings.ToLower(file.Target)
	return file.Format == config.GitconfigFile || strings.HasSuffix(target, ".gitconfig") ||
		path.Base(target) == ".npmrc" || strings.HasSuffix(target, "/git/config") || strings.HasSuffix(target, "/.git/config")
}

// leavesOf is each leaf of c: what the profile wants, what the file holds, and what apply does
// about it. A value apply gives back is never shown, since it comes from the records.
func leavesOf(c generated.Comparison) []diffLeaf {
	leaves := make([]diffLeaf, len(c.Leaves))
	for i, leaf := range c.Leaves {
		l := diffLeaf{
			Path: leaf.Path.String(), Segments: leaf.Path, Hidden: leaf.Hidden, Then: "apply writes it", ThenCode: apply.KeyOutcomeOf(leaf.Outcome, leaf.Blocked),
			wants: shown(leaf.Want, leaf.Hidden), holds: shown(leaf.Holds, leaf.Hidden),
		}
		if !leaf.Hidden && leaf.Outcome != engine.GaveBack {
			l.Want, l.Holds = inJSON(leaf.Want), inJSON(leaf.Holds)
		}
		switch {
		case leaf.Outcome == engine.GaveBack:
			l.Then, l.givesBack = fmt.Sprintf("apply gives back what was there before aqt-rig, since %s", leaf.Why), true
		case leaf.Reset:
			l.Then, l.Reason = "apply puts back the declared value", apply.ReasonReset
		case leaf.Blocked:
			l.Then = "kept, the file's own keys are in the way; clear them by hand"
		case leaf.Outcome == engine.ChangedOutside:
			l.Then = "kept, an app changed what aqt-rig wrote"
		case leaf.Outcome == engine.Conflict:
			l.Then = "kept, changed outside aqt-rig and in the config"
		case leaf.Outcome == engine.InTheWay:
			l.Then = "kept, the file holds its own value; apply in a terminal asks to replace it, and removing the line later leaves the value in place"
		}
		l.kept = leaf.Outcome.Kept() && !leaf.Blocked
		leaves[i] = l
	}
	return leaves
}

func printLeaves(w io.Writer, file diffFile) {
	overwrite := false
	for _, leaf := range file.Leaves {
		name := cmp.Or(leaf.Path, "its content")
		if leaf.givesBack {
			fmt.Fprintf(w, "  %s: %s\n", name, leaf.Then)
			continue
		}
		fmt.Fprintf(w, "  %s: the profile wants %s, the file holds %s; %s\n", name, leaf.wants, leaf.holds, leaf.Then)
		overwrite = overwrite || leaf.kept
	}
	if overwrite {
		fmt.Fprintf(w, "  apply --overwrite %s takes the profile's value for the kept leaves\n", command.ShellArg(file.Target))
	}
}

// shown is a leaf's value as diff prints it.
// inJSON is v, or nil when JSON cannot hold it, such as a TOML inf: the document still goes out.
func inJSON(v *doc.Value) *doc.Value {
	if v == nil {
		return nil
	}
	if _, err := v.MarshalJSON(); err != nil {
		return nil
	}
	return v
}

func shown(v *doc.Value, hidden bool) string {
	switch {
	case v == nil:
		return "nothing"
	case hidden:
		return "a value not shown"
	}
	data, err := v.MarshalJSON()
	if err != nil {
		return "a value that cannot be shown"
	}
	return string(data)
}

func withFinalNewline(text string) string {
	if text == "" || strings.HasSuffix(text, "\n") {
		return text
	}
	return text + "\n"
}
