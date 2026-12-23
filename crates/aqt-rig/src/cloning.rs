//! Clones a config repo in one step: the folder is there with all of it, or not at all.

use std::ffi::OsStr;
use std::fs;
use std::path::Path;
use std::sync::{Arc, Mutex, PoisonError};

use rig_native::process::{Failure as Ended, Watch};
use rig_sync::{Attendance, start_clone};

use crate::outcome::Failure;
use crate::session::Session;

impl Session<'_> {
    /// Clones beside the folder and moves the finished clone there, so one that was cut off never
    /// stands in the way of the next.
    pub fn clone_repo(&self, url: &OsStr, folder: &Path) -> Result<(), Failure> {
        let failed = |error: std::io::Error| {
            Failure::new(format!("clone into {}: {error}", folder.display()))
        };
        let beside = folder.parent().unwrap_or(folder);
        fs::create_dir_all(beside).map_err(failed)?;
        let staging = tempfile::Builder::new().prefix(".aqt-rig-clone-").tempdir_in(beside);
        let staging = staging.map_err(failed)?;
        let clone = staging.path().join("clone");
        let attendance = match self.is_at_terminal() {
            true => Attendance::Terminal,
            false => Attendance::Unattended,
        };
        let [from, to] = [&clone, folder].map(|path| path.to_string_lossy().into_owned());
        let said = move |text: &[u8]| String::from_utf8_lossy(text).replace(&from, &to);
        let (errors, shown) = (self.machine.streams.err.clone(), said.clone());
        let show = move |text: &[u8]| {
            let mut errors = errors.lock().unwrap_or_else(PoisonError::into_inner);
            // A reader that is gone stops no clone.
            let _ = errors.write_all(shown(text).as_bytes());
        };
        // Whole lines, since a piece can end within the name of the folder.
        let unfinished = Arc::new(Mutex::new(Vec::new()));
        let (line, show_lines) = (unfinished.clone(), show.clone());
        let watch: Watch = Arc::new(move |_, text| {
            let mut line = line.lock().unwrap_or_else(PoisonError::into_inner);
            line.extend_from_slice(text);
            if let Some(end) = line.iter().rposition(|byte| matches!(byte, b'\n' | b'\r')) {
                show_lines(&line.drain(..=end).collect::<Vec<_>>());
            }
        });
        let ran = start_clone(url, &clone, attendance, watch)
            .and_then(|running| self.machine.interrupt.wait(running));
        show(&unfinished.lock().unwrap_or_else(PoisonError::into_inner));
        self.go_on()?;
        match ran {
            Ok(_) => {}
            // git is done, and an ssh that stays for the next connection may hold its output.
            Err(error) if matches!(error.failure, Ended::OutputHeld) => {}
            Err(error) => {
                let why = said(&error.output.stderr.kept);
                let why = why.lines().filter(|line| !line.starts_with("Cloning into "));
                let why = why.collect::<Vec<_>>().join("\n");
                return Err(Failure::new(match why.trim() {
                    "" => format!("git clone: {}", error.failure),
                    why => format!("git clone: {why}"),
                }));
            }
        }
        fs::rename(&clone, folder).map_err(failed)
    }
}
