package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/report"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
)

var errNoHTTP = errors.New("this build cannot send reports")

// statusJSON is exactly what status --json prints.
func statusJSON(s status.Status) ([]byte, error) {
	data, err := json.MarshalIndent(s, "", "  ")
	return append(data, '\n'), err
}

// sendReport posts what status --json prints to the URL machine.yaml names, collected as status
// collects it, so a config in any state reports. The caller has saved its result and released
// its locks. The outcome is saved in the state and a failure is one line; neither changes the
// command's exit code.
func (g *globals) sendReport(ctx context.Context, sys *System, event report.Event, source report.Source, say apply.Printer) {
	remembered, err := config.LoadMachine(sys.Home)
	if err != nil || remembered.Report == nil || !g.onRememberedCheckout(sys, remembered) {
		return
	}
	version, _, _ := strings.Cut(sys.Version, " ")
	// An interrupted run still reports how it ended; the report's own timeout bounds the wait.
	err = g.postStatus(context.WithoutCancel(ctx), sys, remembered, report.Report{
		URL: remembered.Report.URL, Event: event, Source: source, Version: version,
	})
	result := &state.ReportResult{At: sys.Now()}
	if err != nil {
		result.Error = strings.Join(strings.Fields(err.Error()), " ")
		say(apply.Fail, "report", "failed: "+result.Error)
	}
	if saveErr := state.Open(sys.Home).Update(func(st *state.State) { st.Report = result }); saveErr != nil {
		say(apply.Fail, "report", "could not save how it went: "+saveErr.Error())
	}
}

func (g *globals) postStatus(ctx context.Context, sys *System, remembered config.Machine, r report.Report) error {
	if sys.HTTP == nil {
		return errNoHTTP
	}
	env, err := statusEnv(sys, config.RepoPath("", "", remembered, sys.Home), remembered, false)
	if err != nil {
		return err
	}
	s, err := status.Collect(ctx, env)
	if err != nil {
		return err
	}
	if r.Body, err = statusJSON(s); err != nil {
		return err
	}
	if r.Token, err = report.ReadToken(config.ReportTokenFile(sys.Home)); err != nil {
		return err
	}
	return report.Send(ctx, sys.HTTP, r)
}

// onRememberedCheckout says whether the command worked on the checkout machine.yaml remembers,
// the only one a report describes. A checkout that lost its rig.yaml still is that checkout.
func (g *globals) onRememberedCheckout(sys *System, remembered config.Machine) bool {
	checkout := config.RepoPath("", "", remembered, sys.Home)
	target := cmp.Or(g.repo, sys.Getenv("AQT_RIG_REPO"))
	if target == "" {
		found, err := config.FindRepo("", "", sys.Dir, remembered, sys.Home)
		if err != nil {
			return true
		}
		target = found.Path
	}
	target, err := filepath.Abs(config.ExpandHome(target, sys.Home))
	return err == nil && (target == filepath.Clean(checkout) || config.SameFolder(target, checkout))
}

func reportSource(scheduled bool) report.Source {
	if scheduled {
		return report.Scheduled
	}
	return report.Manual
}
