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

// sendReport posts what status --json prints to the URL fleet.yaml names, collected as status
// collects it, so a config in any state reports. A problem in fleet.yaml sends nothing and is the
// report's failure. The caller has saved its result and released its locks. The outcome is saved in the state and a failure is one line; neither changes the
// command's exit code.
func (g *globals) sendReport(ctx context.Context, sys *System, event report.Event, source report.Source, say apply.Printer) {
	remembered, err := config.LoadMachine(sys.Home)
	if err != nil {
		return
	}
	if repo, ok := g.reportedCheckout(sys, remembered); ok {
		reportOn(ctx, sys, repo, remembered, event, source, say)
	}
}

// reportOn sends the report on the checkout repo, which the caller knows to be this machine's.
func reportOn(ctx context.Context, sys *System, repo string, remembered config.Machine, event report.Event, source report.Source, say apply.Printer) {
	fleet, err := config.LoadFleet(sys.Home)
	if err == nil && fleet.Report == nil {
		return
	}
	if err == nil {
		version, _, _ := strings.Cut(sys.Version, " ")
		// An interrupted run still reports how it ended; the report's own timeout bounds the wait.
		err = postStatus(context.WithoutCancel(ctx), sys, repo, remembered, report.Report{
			URL: fleet.Report.URL, Event: event, Source: source, Version: version,
		})
	}
	result := &state.ReportResult{At: sys.Now()}
	if err != nil {
		result.Error = strings.Join(strings.Fields(err.Error()), " ")
		say(apply.Fail, "report", "failed: "+result.Error)
	}
	if saveErr := state.Open(sys.Home).Update(func(st *state.State) { st.Report = result }); saveErr != nil {
		say(apply.Fail, "report", "could not save how it went: "+saveErr.Error())
	}
}

func postStatus(ctx context.Context, sys *System, repo string, remembered config.Machine, r report.Report) error {
	if sys.HTTP == nil {
		return errNoHTTP
	}
	env, err := statusEnv(sys, repo, remembered, false)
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

// reportedCheckout is the checkout a report describes: the one machine.yaml remembers, by the
// path the command named it when it did, so the report says what status --json would. ok is false
// when the command worked on another repo, whose result says nothing about this machine. A
// checkout that lost its rig.yaml still is that checkout.
func (g *globals) reportedCheckout(sys *System, remembered config.Machine) (repo string, ok bool) {
	checkout := filepath.Clean(config.RepoPath("", "", remembered, sys.Home))
	target := cmp.Or(g.repo, sys.Getenv("AQT_RIG_REPO"))
	if target == "" {
		found, err := config.FindRepo("", "", sys.Dir, remembered, sys.Home)
		if err != nil {
			return checkout, true
		}
		target = found.Path
	}
	target, err := filepath.Abs(config.ExpandHome(target, sys.Home))
	switch {
	case err != nil:
		return "", false
	case target == checkout:
		return checkout, true
	case config.SameFolder(target, checkout):
		return target, true
	}
	return "", false
}

func reportSource(scheduled bool) report.Source {
	if scheduled {
		return report.Scheduled
	}
	return report.Manual
}
