//! Applies a checkout, and what every command that does so tells of it.

use std::path::{Path, PathBuf};

use rig_apply::{Attendance, Attended, Env, Extent, Gap, Item, Level, Options, Report, run};
use rig_config::{Config, Machine as Remembered, Os};
use rig_native::links::resolve;
use rig_state::{
    ApplyResult, Compiled, CompiledError, CompiledId, CompiledStore, Ended, Event, Journal,
    Remembered as Saved, Run, RunEnd, Start, Trust,
};
use rig_sync::{Basis, Git, list};
use rig_tools::Place;
use serde::Serialize;

use crate::checkout::read_config;
use crate::outcome::{Exit, Failure};
use crate::screen::Screen;
use crate::session::Session;

/// One apply. Whoever starts it holds the run lock, unless it is a dry run.
pub struct Applying<'a> {
    pub place: &'a Place,
    pub remembered: &'a Remembered,
    /// `None` lets the run choose.
    pub profile: Option<String>,
    pub source: &'a Git,
    /// What `rig.ts` gave, when it already ran for this checkout.
    pub config: Option<Config>,
    pub by: By,
    pub extent: Extent,
    pub dry_run: bool,
}

/// Who asked for an apply.
pub enum By {
    /// Sync, which asks nothing and replaces nothing in the way.
    Sync,
    /// Someone, who is asked when they are at a terminal.
    Hand { command: Event, replace_in_the_way: bool, overwrite: Vec<String> },
}

impl<'a> Applying<'a> {
    /// A whole apply that someone asked for, which replaces nothing in the way unasked.
    pub fn by_hand(
        command: Event,
        place: &'a Place,
        remembered: &'a Remembered,
        source: &'a Git,
    ) -> Self {
        let by = By::Hand { command, replace_in_the_way: false, overwrite: Vec::new() };
        let extent = Extent::Everything;
        Self { place, remembered, profile: None, source, config: None, by, extent, dry_run: false }
    }
}

impl Session<'_> {
    pub fn apply(&mut self, applying: Applying<'_>) -> Report {
        let Applying { place, remembered, profile, source, mut config, by, extent, dry_run } =
            applying;
        let is_kept = !dry_run && extent != Extent::Settings;
        let basis = match place.repo.is_chosen() {
            true if is_kept => source.basis(),
            true => Basis { head: source.head().ok().flatten(), is_exact: false },
            false => Basis::default(),
        };
        let (head, is_exact) = (basis.head.clone(), basis.is_exact);
        let entry = is_kept.then(|| self.begin_run(place, remembered, basis, &by)).flatten();
        let mut terminal = self.machine.terminal.take();
        let writers = self.writers();
        let errors = self.machine.streams.err.clone();
        let screen = &mut self.screen;
        let mut print = |level: Level, label: &'static str, text: &str| {
            screen.line(level, label, text);
        };
        let mut config = || {
            config.take().unwrap_or_else(|| {
                read_config(&errors, &place.repo.path, &place.home, &place.interrupt)
            })
        };
        let attendance = match by {
            By::Sync => Attendance::Unattended,
            By::Hand { replace_in_the_way, overwrite, .. } => Attendance::Attended(Attended {
                terminal: match &mut terminal {
                    Some(terminal) if !dry_run => Some(&mut **terminal),
                    Some(_) | None => None,
                },
                replace_in_the_way,
                overwrite,
            }),
        };
        let env = Env {
            place,
            http: self.machine.http(),
            os: Os::current(),
            machine: remembered,
            profile,
            writers,
            source,
            head,
            is_exact,
            config: &mut config,
            now: &*self.machine.now,
            print: &mut print,
            passed: &mut |_| {},
        };
        let report = run(env, Options { attendance, extent, dry_run });
        self.machine.terminal = terminal;
        if let Some(run) = entry {
            self.end_run(run, &report);
        }
        report
    }

    /// Writes down that a run starts. One that cannot be written down still runs, since nothing it
    /// does depends on that.
    fn begin_run(
        &mut self,
        place: &Place,
        remembered: &Remembered,
        basis: Basis,
        by: &By,
    ) -> Option<Run> {
        let (command, trust) = match by {
            By::Hand { command, .. } => (*command, Trust::Person),
            By::Sync if remembered.signers.is_some() => (Event::Sync, Trust::Signers),
            By::Sync => (Event::Sync, Trust::AnyWriter),
        };
        let start = Start {
            command,
            at: self.now(),
            aqt_rig: self.release_name().into(),
            repo: resolve(&place.repo.path).ok(),
            revision: basis.head,
            is_exact: basis.is_exact,
            trust,
        };
        let begun = Journal::of(&self.state()).begin(start);
        begun.map_err(|error| self.screen.warn("history", format!("not written: {error}"))).ok()
    }

    fn end_run(&mut self, mut run: Run, report: &Report) {
        // A held-back sync can look clean to Git without ever applying the plan.
        run.is_exact &= report.plan.is_some() && !report.has_drafts;
        let mut ended = Ended::of(&report.result);
        if report.stopped.is_some() {
            ended.end = RunEnd::Failed;
        }
        let compiled = self.save_compiled(&run, report).unwrap_or_else(|error| {
            self.screen.warn("history", format!("what the run applied is not written: {error}"));
            None
        });
        let profile = report.profile.clone();
        let ended = Journal::of(&self.state()).end(run, profile, compiled, ended);
        if let Err(error) = ended {
            self.screen.warn("history", format!("not written: {error}"));
        }
    }

    /// Keeps what the run applied, before the entry that names it.
    fn save_compiled(
        &self,
        run: &Run,
        report: &Report,
    ) -> Result<Option<CompiledId>, CompiledError> {
        let Some(plan) = &report.plan else { return Ok(None) };
        let Run { revision, is_exact, aqt_rig, .. } = run;
        let compiled = Compiled::new(plan, revision.clone(), *is_exact, aqt_rig.clone())?;
        CompiledStore::of(&self.state()).save(&compiled).map(Some)
    }

    /// Warns that a step reaches this machine also from another home folder.
    pub fn warn_of_other_home(&mut self) {
        if self.is_own_home() {
            return;
        }
        let but = match self.os() {
            Os::Windows => ", not USERPROFILE, which Windows tools read",
            Os::Linux | Os::Mac => "",
        };
        self.screen.warn("home", format!("install steps run their commands on this machine; --home only changes HOME for them{but}"));
    }
}

/// What an apply decided for each target, and whether it decided everything.
#[derive(Serialize)]
pub struct Decisions<'a> {
    dry_run: bool,
    profile: &'a str,
    complete: bool,
    incomplete: &'a [Gap],
    items: &'a [Item],
}

impl<'a> Decisions<'a> {
    pub fn of(report: &'a Report, dry_run: bool) -> Self {
        Self {
            dry_run,
            profile: report.profile.as_deref().unwrap_or_default(),
            complete: report.incomplete.is_empty(),
            incomplete: &report.incomplete,
            items: &report.items,
        }
    }

    /// A run that stopped before it decided anything.
    pub fn none(dry_run: bool) -> Self {
        Self { dry_run, profile: "", complete: false, incomplete: &[Gap::Stopped], items: &[] }
    }
}

/// An apply as `--json` gives it: its decisions, and how it ended when that was kept.
#[derive(Serialize)]
pub struct ApplyJson<'a> {
    #[serde(flatten)]
    decisions: Decisions<'a>,
    #[serde(flatten)]
    ended: Option<rig_status::Apply>,
    /// The files that wait for values.
    waiting: Option<Vec<String>>,
}

impl<'a> ApplyJson<'a> {
    /// `repo` is the checkout the paths of the result are in.
    pub fn new(
        decisions: Decisions<'a>,
        ended: Option<&ApplyResult>,
        waiting: &[String],
        repo: &Path,
        home: &Path,
    ) -> Self {
        let ended = ended
            .map(|result| rig_status::Apply::new(Some(&Saved::Read(result.clone())), repo, home));
        let waiting = (!waiting.is_empty()).then(|| waiting.to_vec());
        Self { decisions, ended, waiting }
    }
}

/// An apply that ran, to its end or not.
pub struct Applied {
    pub report: Report,
    pub dry_run: bool,
    /// Whether the user chose the repo. In another one a dry run leaves out what the repo names.
    pub is_chosen: bool,
    pub repo: PathBuf,
    pub home: PathBuf,
    /// What is in the way, as people name it.
    in_the_way: Vec<String>,
}

impl Applied {
    pub fn new(session: &Session<'_>, place: &Place, report: Report, dry_run: bool) -> Self {
        let in_the_way = report.result.in_the_way.iter().map(|path| session.shown(path)).collect();
        Self {
            report,
            dry_run,
            is_chosen: place.repo.is_chosen(),
            repo: place.repo.path.clone(),
            home: place.home.clone(),
            in_the_way,
        }
    }

    pub fn json(&self) -> ApplyJson<'_> {
        let Report { result, saved, .. } = &self.report;
        let decisions = Decisions::of(&self.report, self.dry_run);
        let ended = saved.then_some(result);
        ApplyJson::new(decisions, ended, &result.waiting, &self.repo, &self.home)
    }

    /// Says how the apply ended, unless what stopped it says that.
    pub fn tell_end(&self, screen: &mut Screen) {
        self.tell_match(screen, "the checkout", None);
    }

    /// Says how the apply ended, against `what` it applied and with one more exception.
    pub fn tell_match(&self, screen: &mut Screen, what: &str, but: Option<String>) {
        let failed = &self.report.result.failed;
        if self.report.stopped.is_some() {
            return;
        }
        if !failed.is_empty() {
            screen.fail("failed", failed.join(", "));
        } else if self.dry_run && !self.is_chosen {
            screen.warn("done", "dry run, nothing changed, and without Varlock or a step check, which a repo you chose gets");
        } else if self.dry_run {
            screen.ok("done", "dry run, nothing changed");
        } else {
            let but: Vec<_> = but.into_iter().chain(self.exceptions()).collect();
            let matches = format!("this machine matches {what}");
            if but.is_empty() {
                screen.ok("done", matches);
            } else {
                screen.warn("done", format!("{matches}, except {}", but.join("; and ")));
            }
        }
    }

    pub fn end(&self) -> Result<Exit, Failure> {
        match &self.report.stopped {
            Some(stopped) => Err(stopped.into()),
            None if !self.report.result.failed.is_empty() => Ok(Exit::Failed),
            None => Ok(Exit::Done),
        }
    }

    /// Whether a file or step waits for values, or Varlock gave none.
    pub fn lacks_values(&self) -> bool {
        !self.report.result.waiting.is_empty()
            || self.report.incomplete.contains(&Gap::ValuesUnread)
    }

    /// What keeps the machine from matching the checkout, though nothing failed.
    pub fn exceptions(&self) -> Option<String> {
        let mut parts = Vec::new();
        if !self.in_the_way.is_empty() {
            parts.push(format!("what is in the way: {}", list(&self.in_the_way)));
        }
        let waiting = &self.report.result.waiting;
        if !waiting.is_empty() {
            parts.push(format!("what waits for values: {}", waiting.join(", ")));
        }
        match &self.report.kept[..] {
            [] => {}
            [only] => parts.push(format!("1 file that keeps values of its own: {only}")),
            kept => {
                let n = kept.len();
                parts.push(format!("{n} files that keep values of their own: {}", list(kept)));
            }
        }
        (!parts.is_empty()).then(|| parts.join("; and "))
    }
}
