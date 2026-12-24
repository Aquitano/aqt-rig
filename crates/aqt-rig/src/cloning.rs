//! Clones a config repo in one step: the folder is there with all of it, or not at all.

use std::ffi::{OsStr, OsString};
use std::fs;
use std::io::{self, ErrorKind};
use std::path::Path;
use std::sync::{Arc, Mutex, PoisonError};

use rig_native::process::{Failure as Ended, Watch};
use rig_sync::{Attendance, may_go_on_as_url, shown_url, start_clone, without_logins};
use rig_tools::Writer;

use crate::outcome::Failure;
use crate::session::Session;

impl Session<'_> {
    /// Clones beside the folder and moves the finished clone there, so one that was cut off never
    /// stands in the way of the next. The caller holds the run lock, so no other clone is at work.
    pub fn clone_repo(&self, url: &OsStr, folder: &Path) -> Result<(), Failure> {
        let failed =
            |error: io::Error| Failure::new(format!("clone into {}: {error}", folder.display()));
        let mut name = OsString::from(".");
        name.push(folder.file_name().unwrap_or_default());
        name.push(".aqt-rig-clone");
        let beside = folder.with_file_name(name);
        let partial = beside.join(CLONE);
        fs::create_dir_all(folder.parent().unwrap_or(folder)).map_err(failed)?;
        remove_cut_off(&beside)?;
        let move_in = || {
            fs::rename(&partial, folder).map_err(failed)?;
            // It stays when a hook left something there.
            let _ = fs::remove_dir(&beside);
            Ok(())
        };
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
        let ran = start_clone(url, &partial, attendance, watch)
            .and_then(|running| self.machine.interrupt.wait(running));
        live.lock().unwrap_or_else(PoisonError::into_inner).finish();
        let error = match ran {
            Ok(_) => return move_in(),
            // git is done, and an ssh that stays for the next connection may hold its output.
            Err(error) if matches!(error.failure, Ended::OutputHeld) => return move_in(),
            Err(error) => error,
        };
        // git writes the index once every file is there, and only a hook of the owner's runs after that.
        // So the clone is whole, and the next init goes on with it.
        if partial.join(".git").join("index").exists() {
            move_in()?;
        } else {
            remove_cut_off(&beside)?;
        }
        self.go_on()?;
        let why = shown.text(&error.output.stderr.kept);
        let why = why.lines().filter(|line| !line.starts_with("Cloning into "));
        let why = why.collect::<Vec<_>>().join("\n");
        Err(Failure::new(match why.trim() {
            "" => format!("git clone: {}", error.failure),
            why => format!("git clone: {why}"),
        }))
    }
}

/// The folder that git clones into. The one it is in holds nothing else.
const CLONE: &str = "clone";

/// Removes what a clone that was cut off left in `beside`. Anything but its folder is someone's own.
fn remove_cut_off(beside: &Path) -> Result<(), Failure> {
    let shown = beside.display();
    let failed = |error: io::Error| {
        Failure::new(format!("remove a clone that was cut off at {shown}: {error}"))
    };
    let entries = match fs::read_dir(beside) {
        Err(error) if error.kind() == ErrorKind::NotFound => return Ok(()),
        entries => entries.map_err(failed)?,
    };
    for entry in entries {
        let name = entry.map_err(failed)?.file_name();
        if name != CLONE {
            let name = name.to_string_lossy();
            return Err(Failure::new(format!(
                "aqt-rig clones in {shown} first, and {name} there is not from a clone of its own; move that folder away"
            )));
        }
    }
    fs::remove_dir_all(beside).map_err(failed)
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
