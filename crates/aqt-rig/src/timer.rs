//! The job that runs sync, as this run would schedule it.

use std::path::{Path, PathBuf};
use std::time::Duration;

use rig_config::{Manager, Os, PinCheck, Release, Rig, shell_path, user};
use rig_state::{Hold, lock_to_write};
use rig_status::{Scheduler, SchedulerError, linger_hint};
use rig_system::{
    CallError, DEFAULT_TIMER_NAME, Host, Job, Programs, Timer, TimerError, TimerState, Why,
    release_of,
};
use rig_tools::Interrupt;

use crate::outcome::Failure;
use crate::session::Session;

/// How long the binary of a job may take to say its version.
const VERSION_LIMIT: Duration = Duration::from_secs(10);

/// The scheduler of the machine and the job of one repo.
pub struct Schedule {
    programs: Box<dyn Programs + Send + Sync>,
    name: String,
    host: Host,
    /// What `timer on` would schedule now, or `None` when nothing can be.
    pub wanted: Option<Job>,
}

impl Schedule {
    pub fn timer(&self) -> Result<Timer<'_>, TimerError> {
        Timer::new(&self.name, &self.host, &*self.programs)
    }

    /// Whether the scheduler runs the wanted job with another command than aqt-rig wrote.
    fn is_overridden(&self) -> Result<bool, SchedulerError> {
        let Some(wanted) = &self.wanted else { return Ok(false) };
        self.timer().and_then(|timer| timer.is_overridden(wanted)).map_err(unasked)
    }

    pub fn programs(&self) -> &(dyn Programs + Send + Sync) {
        &*self.programs
    }
}

impl Scheduler for Schedule {
    fn state(&self) -> Result<rig_status::TimerState, SchedulerError> {
        let state = self.timer().and_then(|timer| timer.state(self.wanted.as_ref()));
        match state {
            Ok(TimerState::Off) => Ok(rig_status::TimerState::Off),
            Ok(TimerState::Outdated) => Ok(rig_status::TimerState::Outdated),
            Ok(TimerState::On) => Ok(rig_status::TimerState::On),
            Err(error) => Err(unasked(error)),
        }
    }

    fn linger(&self) -> Option<bool> {
        self.timer().ok()?.lingers()
    }
}

fn unasked(error: TimerError) -> SchedulerError {
    if let TimerError::Ask(CallError { why: Why::NotFound(_), .. }) = error {
        return SchedulerError::Absent;
    }
    SchedulerError::Failed(error.to_string())
}

fn interval(every: Duration) -> String {
    let minutes = every.as_secs() / 60;
    if minutes.is_multiple_of(60) { format!("{}h", minutes / 60) } else { format!("{minutes}m") }
}

/// How often the timer syncs, and what its sync upgrades.
fn summary(rig: &Rig) -> String {
    let every = interval(rig.sync.every);
    let names = rig.upgrade.managers.iter().flatten().map(|manager| match manager {
        Manager::Mise => "mise",
        Manager::BrewFormulae => "Homebrew formulae",
    });
    let names = names.collect::<Vec<_>>().join(" and ");
    if names.is_empty() {
        format!("syncs every {every}, no scheduled upgrades; set upgrade: in rig.yaml to add them")
    } else {
        format!("syncs every {every} and upgrades {names} {}", rig.upgrade.every.name())
    }
}

impl Session<'_> {
    /// An older scheduled sync would silently undo a rollback. A custom job must be stopped
    /// by its owner before creating the hold.
    pub fn rollback_timer_obstacle(&self, repo: &Path) -> Result<Option<String>, Failure> {
        let rig = Rig::load(repo).0;
        let schedule = self.schedule(repo, Some(&rig), &self.machine.interrupt)?;
        let check = |timer: Timer<'_>| match &schedule.wanted {
            Some(job) => timer.absent_or_matches(job),
            None => Ok(false),
        };
        let reason = match schedule.timer().and_then(check) {
            Ok(true) => return Ok(None),
            Ok(false) => "the saved sync job differs from the one this aqt-rig schedules".into(),
            Err(error) => format!("the saved sync job cannot be verified ({error})"),
        };
        Ok(Some(format!(
            "old-writer: {reason}. An older sync could undo the rollback. Run `aqt-rig timer off` or register this binary with `aqt-rig timer on` first"
        )))
    }

    /// Refuses a timer that systemd would never load, since it reads the units of a user only from
    /// their own home folder.
    pub fn check_timer(&self) -> Result<(), Failure> {
        if self.os() != Os::Linux || self.is_own_home() {
            return Ok(());
        }
        let home = self.home.display();
        Err(Failure::usage(format!(
            "systemd loads user timers only from your own home folder, so {home} cannot have one; pass --no-timer to init"
        )))
    }

    /// Use a separate lock because launchd can start sync during registration.
    pub fn turn_timer_on(&mut self, repo: &Path) -> Result<(), Failure> {
        let state = self.state();
        let _held = lock_to_write(&state.timer_lock(), &state)?;
        let (rig, problems) = Rig::load(repo);
        problems.or(())?;
        let interrupt = self.machine.interrupt.clone();
        let schedule = self.schedule(repo, None, &interrupt)?;
        let job = self.job(repo, self.machine.executable.as_deref(), &rig)?;
        let mut timer = schedule.timer().map_err(Failure::new)?;
        timer.turn_on(&job).map_err(Failure::new)?;
        let name = timer.name().unwrap_or_default();
        let every = interval(rig.sync.every);
        self.screen.ok("timer", format!("{name} scheduled, every {every}"));
        self.screen.info("timer", summary(&rig));
        if self.os() == Os::Mac && !self.is_own_home() {
            self.screen.warn(
                "timer",
                "launchd loads it only until you log out, since its agent is not in your own home",
            );
        }
        if timer.lingers() == Some(false) {
            let user = user(|name| self.machine.variable(name)).unwrap_or_default();
            self.screen.warn("timer", linger_hint(&user));
        }
        Ok(())
    }

    /// The job that runs sync for a repo with the program at `binary`.
    fn job(&self, repo: &Path, binary: Option<&Path>, rig: &Rig) -> Result<Job, Failure> {
        let binary = binary.ok_or_else(|| {
            Failure::new("cannot tell where this binary is, so the job could not run it")
        })?;
        Job::new(binary, &self.home, repo, rig.sync.every).map_err(Failure::new)
    }

    /// Moves the job to `binary`, which is release `wanted`, as [`Self::move_job`] does, and says why
    /// one that it leaves alone stays as it is.
    pub fn move_job_to(
        &mut self,
        repo: &Path,
        binary: &Path,
        wanted: &Release,
        dry_run: bool,
        back: bool,
    ) {
        if let Err(held) = Hold::refuse(&self.state()) {
            self.screen.warn("timer", format!("the job stays as it is: {held}"));
            return;
        }
        let interrupt = self.machine.interrupt.clone();
        let (rig, problems) = Rig::load(repo);
        let job = problems.or(()).map_err(Failure::from);
        let job = job.and_then(|()| self.job(repo, Some(binary), &rig));
        let prepared = job.and_then(|job| Ok((self.schedule(repo, None, &interrupt)?, job)));
        let (mut schedule, job) = match prepared {
            Ok(prepared) => prepared,
            Err(failure) => {
                let why = failure.message.unwrap_or_default();
                self.screen.warn("timer", format!("the job stays as it is: {why}"));
                return;
            }
        };
        schedule.wanted = Some(job.clone());
        let state = schedule.state().and_then(|state| match state {
            rig_status::TimerState::Off => Ok((state, false)),
            rig_status::TimerState::On
            | rig_status::TimerState::Outdated
            | rig_status::TimerState::Unknown => Ok((state, schedule.is_overridden()?)),
        });
        let name = schedule.timer().ok().and_then(|timer| timer.name().map(str::to_owned));
        let name = name.unwrap_or_default();
        match state {
            Err(SchedulerError::Absent) => {
                let text = "this machine has no scheduler, so there is no job to move";
                self.screen.info("timer", text);
            }
            Err(SchedulerError::Failed(why)) => {
                self.screen.warn("timer", format!("the job stays as it is: {why}"));
            }
            Ok((_, true)) => self.screen.warn("timer", format!("{name} stays as it is, since systemd runs it with another command than aqt-rig wrote, as from a drop-in; change that command to {} yourself", binary.display())),
            Ok((rig_status::TimerState::Off, _)) => {
                self.screen.info("timer", "off, so there is no job to move");
            }
            Ok((rig_status::TimerState::On, _)) => {
                self.screen.ok("timer", format!("{name} already runs {wanted}"));
            }
            Ok((rig_status::TimerState::Outdated | rig_status::TimerState::Unknown, _)) => {
                if !self.move_job(&schedule, &job, wanted, dry_run, back) {
                    self.screen.warn("timer", format!("{name} stays as it is, since it runs no older release or differs from the job aqt-rig timer on schedules in more than its binary; aqt-rig timer on replaces it"));
                }
            }
        }
    }

    /// The scheduler with the job of a repo. An interrupt ends the programs it asks.
    pub fn schedule(
        &self,
        repo: &Path,
        rig: Option<&Rig>,
        until: &Interrupt,
    ) -> Result<Schedule, Failure> {
        let variable = |name: &str| self.machine.variable(name);
        let host = Host {
            os: self.os(),
            home: self.home.clone(),
            uid: self.machine.uid,
            system_root: variable("SystemRoot").unwrap_or_else(|| r"C:\Windows".into()),
            state: self.state().path().into(),
            linger: self.machine.linger.clone(),
            user: user(variable),
            other_home: !self.is_own_home(),
        };
        let binary = self.machine.executable.as_ref();
        let wanted = binary
            .zip(rig)
            .and_then(|(binary, rig)| Job::new(binary, &self.home, repo, rig.sync.every).ok());
        let name = variable("AQT_RIG_TIMER_NAME").unwrap_or_else(|| DEFAULT_TIMER_NAME.into());
        Ok(Schedule { programs: self.programs(until)?, name, host, wanted })
    }

    /// What to do about a job that is off or outdated.
    pub fn timer_advice(&self, repo: &Path) -> String {
        let home = self.home_flag();
        let breaks = |path: &Path| path.to_string_lossy().contains(['\r', '\n']);
        if self.os() == Os::Linux && !self.is_own_home() {
            "systemd runs no timer for a home that is not your own".into()
        } else if breaks(repo) || breaks(&self.home) {
            let and_home = if home.is_empty() { "" } else { " and --home" };
            format!(
                "aqt-rig timer on, typed by hand with --repo{and_home}, since a path holds a line break"
            )
        } else {
            format!("aqt-rig timer on --repo {}{home}", shell_path(&repo.to_string_lossy()))
        }
    }

    /// Moves the job to this program after someone started a run by hand, when the job still runs an
    /// older release and the repo allows this one.
    pub fn follow_release(&mut self, repo: &Path, dry_run: bool) {
        let Some(running) = self.release() else { return };
        let (rig, problems) = Rig::load(repo);
        let waits = PinCheck::new(rig.pin.clone(), Some(running.clone())).holds();
        if !problems.is_empty() || waits || Hold::refuse(&self.state()).is_err() {
            return;
        }
        let interrupt = self.machine.interrupt.clone();
        let Ok(schedule) = self.schedule(repo, Some(&rig), &interrupt) else { return };
        if let Some(job) = &schedule.wanted {
            self.move_job(&schedule, job, &running, dry_run, false);
        }
    }

    /// Moves the job to the binary of `job`, which is release `running`, when it runs an older release
    /// or a binary that is gone and nothing else in it differs. With `back` a newer one moves too. A
    /// dry run only says what it would move. It gives whether the job moves.
    pub fn move_job(
        &mut self,
        schedule: &Schedule,
        job: &Job,
        running: &Release,
        dry_run: bool,
        back: bool,
    ) -> bool {
        let Ok(mut timer) = schedule.timer() else { return false };
        let Ok(Some(old)) = timer.other_binary(job) else { return false };
        let from = if old.try_exists().is_ok_and(|exists| !exists) {
            format!("{}, which is gone, to release", old.display())
        } else {
            let release = release_of(schedule.programs(), &old, Some(VERSION_LIMIT));
            let Ok(Some(release)) = release else { return false };
            if release == *running || !back && running.is_older_than(&release) {
                return false;
            }
            format!("release {release} to")
        };
        let moved = format!("{} from {from} {running}", timer.name().unwrap_or_default());
        if dry_run {
            self.screen.info("timer", format!("would move {moved}"));
            return true;
        }
        let state = self.state();
        let _held = match lock_to_write(&state.timer_lock(), &state) {
            Ok(held) => held,
            Err(error) => {
                self.screen.warn("timer", format!("the job stays as it is: {error}"));
                return true;
            }
        };
        // Asked again, since the owner may have turned the job off or changed it meanwhile.
        let is_same = |now: Option<PathBuf>| now.as_ref() == Some(&old);
        if !timer.other_binary(job).is_ok_and(is_same) {
            return false;
        }
        match timer.turn_on(job) {
            Ok(()) => self.screen.ok("timer", format!("moved {moved}")),
            Err(error) => self.screen.warn("timer", format!("could not move {moved}: {error}")),
        }
        true
    }
}
