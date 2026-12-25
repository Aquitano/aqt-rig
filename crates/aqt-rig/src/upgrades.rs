//! Upgrades of the tools of this machine, and how they are told.

use rig_config::{Manager, Period, Rig};
use rig_native::lock::LockError;
use rig_state::{Remembered, SyncRecord, WriterError, load};
use rig_status::held_back;
use rig_system::{UNATTENDED_LIMIT, Upgrade, UpgradeError, UpgradeNote, is_due};

use crate::screen::{Screen, level_of};
use crate::session::Session;

/// Says one step of an upgrade under the name of its package manager.
pub fn tell(screen: &mut Screen, note: &UpgradeNote) {
    screen.line(level_of(note.step.level()), note.manager.name(), note.step.to_string());
}

impl Session<'_> {
    /// Runs the upgrade that the timer's sync owes, and gives whether one ran. What goes wrong is said
    /// in lines. A dry run says whether it is due.
    pub fn upgrade_when_due(
        &mut self,
        repo: &std::path::Path,
        sync: &SyncRecord,
        dry_run: bool,
    ) -> bool {
        if self.machine.interrupt.is_raised() {
            return false;
        }
        let (rig, problems) = Rig::load(repo);
        let managers = rig.upgrade.managers.clone().unwrap_or_default();
        if problems.is_empty() && managers.is_empty() {
            return false;
        }
        if held_back(Some(sync), repo, rig.pin.as_ref(), &self.machine.version) {
            let text = "waits until this machine runs the release the repo pins";
            self.screen.info("upgrade", text);
            return false;
        }
        if !problems.is_empty() {
            self.screen.fail("upgrade", format!("failed: {problems}"));
            return false;
        }
        match self.upgrade_now(&managers, rig.upgrade.every, rig.sync.every, dry_run) {
            Ok(ran) => ran,
            Err(Ended::Before(error)) => {
                self.screen.fail("upgrade", format!("failed: {error}"));
                false
            }
            Err(Ended::After(error)) => {
                self.screen.fail("upgrade", format!("failed: {error}"));
                true
            }
        }
    }

    fn upgrade_now(
        &mut self,
        managers: &[Manager],
        every: Period,
        sync_every: std::time::Duration,
        dry_run: bool,
    ) -> Result<bool, Ended> {
        let folder = self.state();
        let state = load(&folder).map_err(|error| Ended::Before(error.to_string()))?;
        let last = state.upgrade.as_ref().and_then(Remembered::read);
        let due = is_due(last, every, sync_every, self.now());
        if dry_run {
            let text = if due { "due, the timer's next sync runs it" } else { "not due" };
            self.screen.info("upgrade", text);
        }
        if dry_run || !due {
            return Ok(false);
        }
        let programs = self
            .programs(&self.machine.interrupt)
            .map_err(|failure| Ended::Before(failure.message.unwrap_or_default()))?;
        let limit = (!self.is_at_terminal()).then_some(UNATTENDED_LIMIT);
        let upgrade = Upgrade { programs: &*programs, managers, limit };
        let at = self.now();
        match upgrade.run(&folder, at, &mut |note| tell(&mut self.screen, &note)) {
            Ok(_) => Ok(true),
            // Another upgrade at work is no failure.
            Err(UpgradeError::Writer(WriterError::Lock(LockError::Held(_)))) => Ok(false),
            // A rollback began after the sync.
            Err(UpgradeError::Writer(
                error @ (WriterError::Held { .. } | WriterError::Unreadable(_)),
            )) => {
                self.screen.info("upgrade", format!("waits: {error}"));
                Ok(false)
            }
            Err(error) => Err(Ended::After(error.to_string())),
        }
    }
}

/// Why no upgrade ended well: it did not start, or it ran.
enum Ended {
    Before(String),
    After(String),
}
