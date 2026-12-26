//! What follows a run that changed the machine: the extensions of the repo, and then the report.

use std::path::{Path, PathBuf};
use std::sync::mpsc::{self, RecvTimeoutError};
use std::sync::{Arc, PoisonError};
use std::time::Duration;

use rig_config::{Machine as Remembered, NamedBy, Repo, Rig, report_token_file};
use rig_native::links::{clean, same_place};
use rig_native::lock::{Lock, LockError};
use rig_native::process::{Stream, Watch};
use rig_state::{Event, ReportResult, WriterError, load, lock_to_write, update};
use rig_status::{SCHEMA_VERSION, held_back};
use rig_system::{
    COLLECT_LIMIT, EVENT_VARIABLE, ExtensionError, ExtensionRun, NodeSearch, Report, Sender,
    Source, extensions_lock, install_extensions, read_token, report_body,
};
use rig_tools::{Interrupt, Tool, Tools, Writers};

use crate::commands::status::status_of;
use crate::editor;
use crate::session::Session;

impl Session<'_> {
    /// Runs the extensions once for each event, and then sends one report for the first, so the report
    /// says how they went. What goes wrong is said in lines and changes no exit code.
    pub fn after_run(&mut self, events: &[Event], source: Source) {
        let Ok(remembered) = Remembered::load(&self.home) else { return };
        let Some(repo) = self.reported_checkout(&remembered) else { return };
        // It is held until the report is sent, so no other run's extensions land in that.
        let _held = self.run_extensions(&repo, &remembered, events);
        if let (Some(url), Some(event)) = (&remembered.report_url, events.first()) {
            self.send_report(url, &repo, &remembered, *event, source);
        }
    }

    /// Reports on the checkout that init makes this machine's, also when init failed. `remembered` is
    /// what machine.yaml said before.
    pub fn after_init(&mut self, repo: &Repo, remembered: &Remembered) {
        if let Some(url) = &remembered.report_url {
            self.send_report(url, repo, remembered, Event::Init, Source::Manual);
        }
    }

    /// The checkout that machine.yaml remembers, by the path this command named it. `None` when the
    /// command worked on another one, which says nothing about this machine.
    pub(crate) fn reported_checkout(&self, remembered: &Remembered) -> Option<Repo> {
        let dotfiles = || self.home.join(".dotfiles");
        let checkout = clean(&remembered.repo.clone().unwrap_or_else(dotfiles));
        let (flag, environment) = self.named_repo();
        let target = match flag.or(environment) {
            Some(named) => clean(&self.absolute(&rig_config::expand_home(&named, &self.home))),
            None => match self.search(remembered, None, None) {
                Ok(found) => found.path,
                Err(_) => checkout.clone(),
            },
        };
        let path = (target == checkout || same_place(&target, &checkout)).then_some(target)?;
        Some(Repo { path, named_by: NamedBy::Machine, skipped: None })
    }

    pub(crate) fn absolute(&self, path: &Path) -> PathBuf {
        self.machine.folder.as_deref().unwrap_or(Path::new("")).join(path)
    }

    fn run_extensions(
        &mut self,
        repo: &Repo,
        remembered: &Remembered,
        events: &[Event],
    ) -> Option<Lock> {
        // An aqt-rig that an extension started runs none.
        if remembered.extensions_off || self.machine.variable(EVENT_VARIABLE).is_some() {
            return None;
        }
        let state = self.state();
        let held = match lock_to_write(&extensions_lock(&state), &state) {
            Ok(held) => held,
            Err(WriterError::Held { .. } | WriterError::Unreadable(_)) => {
                self.screen.info("extension", "none run while a rollback holds this machine");
                return None;
            }
            Err(WriterError::Lock(LockError::Held(_))) => {
                let text = "another aqt-rig run is running the extensions; this run skips them";
                self.screen.info("extension", text);
                return None;
            }
            Err(WriterError::Lock(error @ LockError::Io { .. })) => {
                self.screen.fail("extension", error.to_string());
                return None;
            }
        };
        if let Err(error) = self.install_and_run(repo, remembered, events) {
            self.screen.fail("extension", error);
        }
        Some(held)
    }

    /// Installs the extensions of the commit the repo is on, and runs what is installed, whatever state
    /// the working tree is in. It runs none that the commit cannot vouch for.
    fn install_and_run(
        &mut self,
        repo: &Repo,
        remembered: &Remembered,
        events: &[Event],
    ) -> Result<(), String> {
        let folder = self.state();
        let state = load(&folder).map_err(|error| error.to_string())?;
        let (rig, _) = Rig::load(&repo.path);
        if held_back(state.sync.as_ref(), &repo.path, rig.pin.as_ref(), &self.machine.version) {
            let text = "none run until this machine runs the release the repo pins";
            self.screen.info("extension", text);
            return Ok(());
        }
        let helper = |at: &Path| editor::helper_of(at).map_err(|error| error.to_string());
        if let Err(error) = install_extensions(&folder, &repo.path, &helper) {
            self.screen.fail("extension", error.to_string());
            if !matches!(error, ExtensionError::NotRemoved { .. }) {
                if state.extensions.is_some() {
                    let text = "none run until the extensions of the commit are installed";
                    self.screen.info("extension", text);
                }
                return Ok(());
            }
        }
        if load(&folder).map_err(|error| error.to_string())?.extensions.is_none() {
            return Ok(());
        }
        let status = self.status_json(repo, remembered)?;
        // At a terminal Ctrl-C stops them. Otherwise they observe how an interrupted run ended, and
        // their own limit bounds them.
        let interrupt = if self.is_at_terminal() {
            self.machine.interrupt.clone()
        } else {
            Interrupt::default()
        };
        let programs =
            self.programs(&interrupt).map_err(|failure| failure.message.unwrap_or_default())?;
        let place = self.place(repo.clone());
        let own = (self.machine.download)(Tool::Node).map(|_| Tools::new(&place).own(Tool::Node));
        let node = NodeSearch {
            programs: &*programs,
            folder: &folder,
            home: &self.home,
            repo: &repo.path,
            own: own.as_deref(),
        };
        let run = ExtensionRun {
            node,
            events,
            status: status.as_bytes(),
            now: &*self.machine.now,
            output: watch(self.writers()),
        };
        let failures = run.run().map_err(|error| error.to_string())?;
        for failure in failures {
            let text = format!(
                "{} failed after {}: {}",
                failure.name,
                failure.event.name(),
                failure.error
            );
            self.screen.fail("extension", text);
        }
        Ok(())
    }

    /// What `status --json` prints about a checkout, within a limit on the programs that are asked.
    fn status_json(&self, repo: &Repo, remembered: &Remembered) -> Result<String, String> {
        let until = Interrupt::default();
        let status = within(COLLECT_LIMIT, &until, || status_of(self, repo, remembered, &until));
        let status = status.map_err(|failure| failure.message.unwrap_or_default())?;
        rig_status::json(&status).map(|json| json + "\n").map_err(|error| error.to_string())
    }

    fn send_report(
        &mut self,
        url: &str,
        repo: &Repo,
        remembered: &Remembered,
        event: Event,
        source: Source,
    ) {
        let sent = self.post_status(url, repo, remembered, event, source);
        let error = sent.err().map(|error| error.split_whitespace().collect::<Vec<_>>().join(" "));
        if let Some(error) = &error {
            self.screen.fail("report", format!("failed: {error}"));
        }
        let report = Some(ReportResult { at: self.now(), error });
        self.save_result("report", &self.state().report_lock(), |state| state.report = report);
    }

    pub(crate) fn save_result(
        &mut self,
        label: &'static str,
        lock: &Path,
        change: impl FnOnce(&mut rig_state::State),
    ) {
        let state = self.state();
        let _held = match lock_to_write(lock, &state) {
            Ok(held) => held,
            Err(WriterError::Held { .. } | WriterError::Unreadable(_)) => return,
            Err(WriterError::Lock(error)) => {
                self.screen.fail(label, format!("could not save how it went: {error}"));
                return;
            }
        };
        if let Err(error) = update(&state, change) {
            self.screen.fail(label, format!("could not save how it went: {error}"));
        }
    }

    fn post_status(
        &self,
        url: &str,
        repo: &Repo,
        remembered: &Remembered,
        event: Event,
        source: Source,
    ) -> Result<(), String> {
        let sender = Sender {
            schema_version: SCHEMA_VERSION,
            id: remembered.id.as_deref().unwrap_or_default(),
            aqt_rig_version: &self.machine.version,
        };
        let status = Remembered::load(&self.home)
            .map_err(|error| error.to_string())
            .and_then(|now| self.status_json(repo, &now))
            .map(String::into_bytes);
        let body = report_body(status, sender).map_err(|error| error.to_string())?;
        let token =
            read_token(&report_token_file(&self.home)).map_err(|error| error.to_string())?;
        let version = self.release_name();
        let report = Report { url, token: token.as_ref(), event, source, version, body: &body };
        report.send(self.machine.http()).map_err(|error| error.to_string())
    }
}

/// Hands what a program prints to the streams of a command.
fn watch(writers: Writers) -> Watch {
    Arc::new(move |stream, bytes| {
        use std::io::Write;
        // A reader that is gone stops no program.
        let _ = match (&writers, stream) {
            (Writers::Own, Stream::Stdout) => std::io::stdout().write_all(bytes),
            (Writers::Own, Stream::Stderr) | (Writers::OwnStderr, _) => {
                std::io::stderr().write_all(bytes)
            }
            (Writers::To { out, .. }, Stream::Stdout) => {
                out.lock().unwrap_or_else(PoisonError::into_inner).write_all(bytes)
            }
            (Writers::To { err, .. }, Stream::Stderr) => {
                err.lock().unwrap_or_else(PoisonError::into_inner).write_all(bytes)
            }
        };
    })
}

/// Raises the interrupt when `work` takes longer than the limit, which ends the programs it waits for.
fn within<T>(limit: Duration, interrupt: &Interrupt, work: impl FnOnce() -> T) -> T {
    let (done, ended) = mpsc::channel::<()>();
    std::thread::scope(|threads| {
        threads.spawn(move || {
            if ended.recv_timeout(limit) == Err(RecvTimeoutError::Timeout) {
                interrupt.raise();
            }
        });
        let result = work();
        drop(done);
        result
    })
}
