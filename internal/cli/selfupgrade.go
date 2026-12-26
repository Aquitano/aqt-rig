package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
	"github.com/Aquitano/aqt-rig/internal/sync"
	"github.com/Aquitano/aqt-rig/internal/upgrade"
)

// selfUpgradeResult is the release self-upgrade started from and the one it installed, or would
// install in a dry run. From is empty for a dev build.
type selfUpgradeResult struct {
	DryRun  bool   `json:"dry_run"`
	From    string `json:"from"`
	To      string `json:"to"`
	Changed bool   `json:"changed"`
}

func selfUpgradeCommand(sys *System, g *globals) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:     "self-upgrade [<version>]",
		Short:   "Install the latest aqt-rig release, or the one named, through mise, and move the timer to it",
		Example: "aqt-rig self-upgrade\naqt-rig self-upgrade 0.10.0",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			named := ""
			if len(args) == 1 {
				if named = args[0]; named == "" || config.ReleaseVersion(named) != named {
					return fail(ExitUsage, fmt.Errorf("%q is not one release, such as 0.10.0: no v, no range and no latest", named))
				}
			}
			m, _, err := g.repoAndOS(sys, "self-upgrade")
			if err != nil {
				return fail(ExitFailed, err)
			}
			return g.selfUpgrade(cmd.Context(), sys, m, named, dryRun)
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "say what would be installed and moved, and change nothing")
	return cmd
}

// selfUpgrade installs the release named, or the latest one, when the pin allows it and mise
// installed this one.
func (g *globals) selfUpgrade(ctx context.Context, sys *System, m machine, named string, dryRun bool) error {
	p := g.printer(sys)
	if sys.Runner == nil {
		return fail(ExitFailed, errNoRunner)
	}
	pin, err := pinToMeet(sys, m.repo)
	if err != nil {
		return fail(ExitFailed, err)
	}
	running := config.ReleaseVersion(sys.Version)
	if named != "" {
		if err := refuseRelease(p, pin, running, named); err != nil {
			return err
		}
	}
	self := selfInstall(sys)
	switch _, _, err := self.Binary(ctx, running); {
	case errors.Is(err, upgrade.ErrNotMise):
		installByHand(p, named)
		return fail(ExitAttention, errQuiet)
	case err != nil:
		return fail(ExitFailed, err)
	}
	wanted, err := releaseToInstall(ctx, sys, running, named)
	if err != nil {
		return fail(ExitFailed, err)
	}
	if err := refuseRelease(p, pin, running, wanted); err != nil {
		return err
	}
	if err := self.RefuseHeld(wanted); err != nil {
		return heldRelease(err)
	}
	// A job on another release than the one the pin names could never sync, so it moves back too.
	exact := string(pin) == wanted
	g.result = selfUpgradeResult{DryRun: dryRun, From: running, To: wanted}
	if wanted == running {
		p.line(apply.OK, "release", "this already is release "+running)
		moveJobTo(ctx, sys, p.line, m, sys.Executable, running, dryRun, exact)
		return nil
	}
	if dryRun {
		binary, _, err := self.Binary(ctx, wanted)
		if err != nil {
			return fail(ExitFailed, err)
		}
		p.line(apply.Info, "release", "would install "+wanted+" through mise in place of "+release(sys.Version))
		moveJobTo(ctx, sys, p.line, m, binary, wanted, true, exact)
		p.line(apply.OK, "done", "dry run, nothing changed")
		return nil
	}
	p.line(apply.Info, "release", "installing "+wanted+" through mise")
	binary, err := self.Install(ctx, wanted)
	switch {
	case errors.Is(err, state.ErrRollbackHold):
		// A rollback began since the check above.
		return heldRelease(err)
	case err != nil:
		return fail(ExitFailed, fmt.Errorf("could not install %s, and %s stays in use: %w", wanted, release(sys.Version), err))
	}
	g.result = selfUpgradeResult{From: running, To: wanted, Changed: true}
	p.line(apply.OK, "release", "installed "+wanted+" in place of "+release(sys.Version))
	moveJobTo(ctx, sys, p.line, m, binary, wanted, false, exact)
	p.line(apply.OK, "done", upgradeDoneMessage(sys.Home, wanted))
	return nil
}

func upgradeDoneMessage(home, wanted string) string {
	if state.Open(home).EnsureNoRollbackHold() != nil {
		return "the next aqt-rig command runs " + wanted + "; run resume with the Rust aqt-rig from the separate Rust archive at a release the repo pin allows"
	}
	return "the next aqt-rig command runs " + wanted + "; aqt-rig sync takes in and applies the config with it"
}

// heldRelease is why a rollback hold keeps a release from being installed, with the way out for a branch
// that pins an older one.
func heldRelease(err error) error {
	return fail(ExitFailed, fmt.Errorf("%w. Until then self-upgrade only goes to a newer release, since an older one may not know of the rollback; if resume needs another release, let rig: in rig.yaml allow this one", err))
}

func selfInstall(sys *System) upgrade.Self {
	self := upgrade.Self{Run: sys.Runner(sys.Home), Executable: sys.Executable, Running: config.ReleaseVersion(sys.Version), Store: state.Open(sys.Home)}
	if !sys.Terminal {
		self.Limit = upgrade.SelfLimit
	}
	return self
}

// pinToMeet is the pin this machine has to meet: the one the last sync of the checkout held for
// while it holds, else the one the checkout has.
func pinToMeet(sys *System, repo string) (config.Pin, error) {
	pin, err := config.PinOf(repo)
	if err != nil {
		return "", err
	}
	st, err := state.Open(sys.Home).Load()
	return status.PinCheck(st.Sync, repo, config.Rig{Pin: pin}, sys.Version).Want, err
}

// refuseRelease refuses a release the pin does not allow, and one older than this one unless the pin
// names exactly it.
func refuseRelease(p printer, pin config.Pin, running, wanted string) error {
	if !pin.Allows(wanted) {
		text := "the repo pins " + string(pin) + ", which does not allow " + wanted
		if allowed := pin.Release(); allowed != "" && allowed != running {
			text += "; aqt-rig self-upgrade " + allowed + " installs a release it allows"
		}
		p.line(apply.Fail, "pin", text)
		return fail(ExitAttention, errPinned)
	}
	if running != "" && config.CompareReleases(wanted, running) < 0 && string(pin) != wanted {
		return fail(ExitAttention, fmt.Errorf("%s is older than this release, %s; self-upgrade goes back only to the one release rig: in rig.yaml names", wanted, running))
	}
	return nil
}

// releaseToInstall is the release named, once GitHub has it, or the latest one, or this one when it
// is newer than that.
func releaseToInstall(ctx context.Context, sys *System, running, named string) (string, error) {
	if named == "" {
		latest, err := upgrade.Latest(ctx, sys.HTTP)
		if err == nil && running != "" && config.CompareReleases(latest, running) < 0 {
			return running, nil
		}
		return latest, err
	}
	if named == running {
		return named, nil
	}
	if err := secrets.Found(ctx, sys.HTTP, config.Releases+"/download/v"+named+"/checksums.txt"); err != nil {
		return "", fmt.Errorf("aqt-rig %s has no release, so nothing is installed: %w", named, err)
	}
	return named, nil
}

func installByHand(p printer, named string) {
	page, version := config.Releases+"/latest", "latest"
	if named != "" {
		page, version = config.Releases+"/tag/v"+named, named
	}
	p.line(apply.Fail, "release", "mise did not install this aqt-rig, so nothing changed. Install the release the way you installed this one:")
	p.line(apply.Info, "", "Download and verify the archive for this machine from "+page)
	p.line(apply.Info, "", "To let mise install it: mise use -g --pin github:Aquitano/aqt-rig@"+version)
	p.line(apply.Info, "", "Then run aqt-rig sync, which can move the timer to it, and aqt-rig timer on if status still says the timer is outdated.")
}

// moveJobTo moves the job to binary, which is release wanted, by the rules of moveJob, also from a
// newer release with back, and says why a job it leaves alone stays as it is.
func moveJobTo(ctx context.Context, sys *System, say apply.Printer, m machine, binary, wanted string, dryRun, back bool) {
	if err := state.Open(sys.Home).EnsureNoRollbackHold(); err != nil {
		say(apply.Warn, "timer", "the job stays as it is: "+err.Error())
		return
	}
	next := *sys
	next.Executable = binary
	spec, _, err := jobSpec(&next, m)
	if err != nil {
		say(apply.Warn, "timer", "the job stays as it is: "+err.Error())
		return
	}
	s, err := scheduler(sys, m)
	if err != nil {
		say(apply.Warn, "timer", "the job stays as it is: "+err.Error())
		return
	}
	current, err := s.State(ctx, &spec)
	if err == nil && current != status.TimerOff {
		var overridden bool
		if overridden, err = s.Overridden(ctx, spec); overridden {
			say(apply.Warn, "timer", s.Job()+" stays as it is, since systemd runs it with another command than aqt-rig wrote, as from a drop-in; change that command to "+binary+" yourself")
			return
		}
	}
	if err == nil && moveJob(ctx, sys, s, spec, wanted, say, dryRun, back) {
		return
	}
	switch {
	case errors.Is(err, command.ErrNotFound):
		say(apply.Info, "timer", "this machine has no scheduler, so there is no job to move")
	case err != nil:
		say(apply.Warn, "timer", "the job stays as it is: "+err.Error())
	case current == status.TimerOff:
		say(apply.Info, "timer", "off, so there is no job to move")
	case current == status.TimerOn:
		say(apply.OK, "timer", s.Job()+" already runs "+wanted)
	default:
		say(apply.Warn, "timer", s.Job()+" stays as it is, since it runs no older release or differs from the job aqt-rig timer on schedules in more than its binary; aqt-rig timer on replaces it")
	}
}

// pinnedBinary is the binary of the newer release a sync held for, which the timer's sync installs
// on a machine whose machine.yaml says self_upgrade: on, or "" when the sync ends here. A dry run
// only says what the timer's sync would install.
func pinnedBinary(ctx context.Context, sys *System, say apply.Printer, m machine, remembered config.Machine, result sync.Result, opts sync.Options) string {
	switch {
	case !remembered.SelfUpgrade || result.NewerRelease == "":
	case opts.DryRun:
		say(apply.Info, "release", "the timer's sync would install "+result.NewerRelease+" through mise and go on with it")
	case opts.Scheduled:
		return installPinned(ctx, sys, say, m, result.NewerRelease, config.Pin(result.WantedRelease))
	}
	return ""
}

// installPinned installs wanted, the oldest release pin allows, unless the owner chose a newer one it
// allows, and moves the job to it. It returns the binary to go on with, or "" when it could not
// install it, which status then says, or tried within the last day.
func installPinned(ctx context.Context, sys *System, say apply.Printer, m machine, wanted string, pin config.Pin) string {
	store := state.Open(sys.Home)
	st, err := store.Load()
	if err != nil {
		say(apply.Fail, "release", err.Error())
		return ""
	}
	if last := st.SelfUpgrade; last != nil && last.Release == wanted && sys.Now().Sub(last.At) < upgrade.SelfRetry {
		say(apply.Info, "release", "could not install "+wanted+" within the last day, so this sync does not try again; aqt-rig self-upgrade "+wanted+" does")
		return ""
	}
	save := func(failure *state.SelfUpgradeFailure) {
		if err := saveResult(store, upgrade.LockFile(store), func(st *state.State) { st.SelfUpgrade = failure }); err != nil {
			say(apply.Fail, "release", "could not save how it went: "+err.Error())
		}
	}
	failed := func(err error) {
		save(&state.SelfUpgradeFailure{Release: wanted, At: sys.Now(), Error: err.Error()})
		say(apply.Fail, "release", "could not install "+wanted+", and "+release(sys.Version)+" stays in use: "+err.Error())
	}
	if sys.Runner == nil || sys.HandOver == nil {
		failed(errNoRunner)
		return ""
	}
	say(apply.Info, "release", "installing "+wanted+" through mise, as machine.yaml says self_upgrade: on")
	binary, chosen, err := selfInstall(sys).Follow(ctx, wanted, pin)
	switch {
	case ctx.Err() != nil:
		return ""
	case errors.Is(err, upgrade.ErrBusy):
		say(apply.Info, "release", "another upgrade is running; the next sync tries again")
		return ""
	case errors.Is(err, state.ErrRollbackHold):
		// A rollback began after the sync, which is no failure of the release.
		say(apply.Info, "release", "nothing is installed: "+err.Error())
		return ""
	case err != nil:
		failed(err)
		return ""
	}
	if st.SelfUpgrade != nil {
		save(nil)
	}
	say(apply.OK, "release", chosen+" is installed and runs this sync again")
	if m.os == config.Mac {
		// Reloading a launchd job stops the job's own process before it can load the new definition.
		say(apply.Info, "timer", "the job keeps its binary and hands over to "+chosen+" on each run, since launchd would stop this run to change it; an aqt-rig sync started by hand moves it")
	} else {
		moveJobTo(ctx, sys, say, m, binary, chosen, false, false)
	}
	return binary
}

// handOver lets the release at binary run this sync again, and ends as it does. handed is false when
// it did not start.
func (g *globals) handOver(ctx context.Context, sys *System, binary string) (handed bool, err error) {
	code, err := sys.HandOver(ctx, binary, g.args)
	if err != nil {
		return false, fail(ExitFailed, fmt.Errorf("start %s: %w", binary, err))
	}
	g.printed = true
	if code != ExitOK {
		return true, fail(code, errQuiet)
	}
	return true, nil
}

// runRelease runs another release of aqt-rig with the arguments, the streams and the whole environment
// of this process, the 1Password token of the scheduled job included, which a command.Runner leaves
// out. An interrupt reaches it as it reaches this process, so ctx does not stop it.
func runRelease(ctx context.Context, binary string, args []string) (int, error) {
	cmd := exec.CommandContext(context.WithoutCancel(ctx), binary, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return max(exit.ExitCode(), ExitFailed), nil
	}
	return ExitOK, err
}
