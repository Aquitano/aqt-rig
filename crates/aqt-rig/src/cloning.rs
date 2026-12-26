//! Clones a config repo in one step: the folder is there with all of it, or not at all.

use std::ffi::{OsStr, OsString};
use std::fs;
use std::io;
use std::path::Path;
use std::sync::{Arc, Mutex, PoisonError};

use rig_native::if_there;
use rig_native::process::{Failure as Ended, RunError, Running, Watch};
use rig_sync::{
    Attendance, cloned_commit, may_go_on_as_url, shown_url, start_clone, start_clone_files,
    start_clone_hook, without_logins,
};
use rig_tools::Writer;

use crate::outcome::Failure;
use crate::session::Session;

impl Session<'_> {
    /// Clones into a new folder beside this one and moves the finished clone there, so one that was cut
    /// off never stands in the way of the next. Only what this clone made is removed, so what a killed one
    /// left stays there. The hook runs last, so it sees the folder that stays, and a clone whose hook
    /// fails stays too.
    pub fn clone_repo(&self, url: &OsStr, folder: &Path) -> Result<(), Failure> {
        let failed =
            |error: io::Error| Failure::new(format!("clone into {}: {error}", folder.display()));
        let mut name = OsString::from(".");
        name.push(folder.file_name().unwrap_or_default());
        name.push(".aqt-rig-clone-");
        let parent = folder.parent().unwrap_or(folder);
        fs::create_dir_all(parent).map_err(failed)?;
        // Kept, since a filter of the owner's may leave something beside the clone.
        let beside = tempfile::Builder::new().prefix(&name).tempdir_in(parent);
        let beside = beside.map_err(failed)?.keep();
        let partial = beside.join("clone");
        let attendance = match self.is_at_terminal() {
            true => Attendance::Terminal,
            false => Attendance::Unattended,
        };
        let shown = Shown::new(url);
        let live =
            Live { to: self.machine.streams.err.clone(), shown: shown.clone(), rest: vec![] };
        let live = Arc::new(Mutex::new(live));
        let to = live.clone();
        let watch: Watch = Arc::new(move |_, text| {
            to.lock().unwrap_or_else(PoisonError::into_inner).show(text);
        });
        let ended = |started: Result<Running, RunError>| {
            let ran = started.and_then(|running| self.machine.interrupt.wait(running));
            live.lock().unwrap_or_else(PoisonError::into_inner).finish();
            match ran {
                Ok(_) => Ok(()),
                // git is done, and an ssh that stays for the next connection may hold its output.
                Err(error) if matches!(error.failure, Ended::OutputHeld) => Ok(()),
                Err(error) => {
                    self.go_on()?;
                    Err(shown.failure(&error))
                }
            }
        };
        let cloned = || {
            ended(start_clone(url, &partial, attendance, watch.clone()))?;
            let commit = cloned_commit(&partial).map_err(Failure::new)?;
            if commit.is_some() {
                ended(start_clone_files(&partial, attendance, watch.clone()))?;
            }
            Ok(commit)
        };
        let moved = cloned().and_then(|commit| {
            fs::rename(&partial, folder).map_err(failed)?;
            Ok(commit)
        });
        let removed =
            if moved.is_err() { if_there(fs::remove_dir_all(&partial)) } else { Ok(None) };
        // It stays with what a filter left there.
        let _ = fs::remove_dir(&beside);
        let commit = moved.map_err(|failure| match &removed {
            Ok(_) => failure,
            Err(error) => unremoved(failure, &partial, error),
        })?;
        // Git runs no hook for a clone without a commit.
        commit.map_or(Ok(()), |commit| {
            ended(start_clone_hook(folder, &commit, attendance, watch.clone()))
        })
    }
}

/// The failure of a clone that also could not be removed.
fn unremoved(failure: Failure, partial: &Path, error: &io::Error) -> Failure {
    let why = failure.message.unwrap_or_default();
    let message = format!("{why}\n{} is left of the clone: {error}", partial.display());
    Failure { message: Some(message), ..failure }
}

/// What git prints about a URL, without its login.
#[derive(Clone)]
struct Shown {
    url: String,
    as_shown: String,
}

impl Shown {
    fn new(url: &OsStr) -> Self {
        let url = url.to_string_lossy().into_owned();
        Self { as_shown: shown_url(&url), url }
    }

    fn text(&self, text: &[u8]) -> String {
        without_logins(&String::from_utf8_lossy(text).replace(&self.url, &self.as_shown))
    }

    fn failure(&self, error: &RunError) -> Failure {
        let why = self.text(&error.output.stderr.kept);
        let why = why.lines().filter(|line| !line.starts_with("Cloning into "));
        let why = why.collect::<Vec<_>>().join("\n");
        Failure::new(match why.trim() {
            "" => format!("git clone: {}", error.failure),
            why => format!("git clone: {why}"),
        })
    }
}

/// Passes on what git prints while it runs. It holds back a last word that may be the start of a URL,
/// and nothing else, since a hook may ask a question and wait.
struct Live {
    to: Writer,
    shown: Shown,
    rest: Vec<u8>,
}

impl Live {
    fn show(&mut self, text: &[u8]) {
        self.rest.extend_from_slice(text);
        let word = self.rest.iter().rposition(u8::is_ascii_whitespace).map_or(0, |at| at + 1);
        let tail = self.rest.get(word..).unwrap_or_default();
        let goes_on = match std::str::from_utf8(tail) {
            Ok(tail) => may_go_on_as_url(tail),
            // A letter can be cut in two.
            Err(error) => error.error_len().is_none(),
        };
        let end = if goes_on { word } else { self.rest.len() };
        let ready: Vec<_> = self.rest.drain(..end).collect();
        self.print(&ready);
    }

    fn finish(&mut self) {
        let rest = std::mem::take(&mut self.rest);
        self.print(&rest);
    }

    fn print(&self, text: &[u8]) {
        let mut to = self.to.lock().unwrap_or_else(PoisonError::into_inner);
        // A reader that is gone stops no clone.
        let _ = to.write_all(self.shown.text(text).as_bytes()).and_then(|()| to.flush());
    }
}
