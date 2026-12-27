//! Follows the names of the files in a repo. TypeScript watches the files it is told about, and a file
//! that is new is not among them, so a change of names rewrites one that is.

use std::path::{Path, PathBuf};
use std::sync::mpsc::{self, Receiver, RecvTimeoutError, Sender};
use std::thread::{self, JoinHandle};
use std::time::Duration;

use notify::event::{EventKindMask, ModifyKind};
use notify::{Config, Event, EventKind, RecommendedWatcher, RecursiveMode, Watcher as _};
use rig_sync::SKILL_FILE;

use crate::editor::{SKIPPED, files, touch_index};

/// Changes that come this close together are looked at once.
const SETTLED: Duration = Duration::from_millis(100);

pub enum Heard {
    Changed(notify::Result<Event>),
    Closed,
}

/// Watches every folder of a repo that can hold a file of it.
pub struct Watcher {
    system: RecommendedWatcher,
    heard: Receiver<Heard>,
    tell: Sender<Heard>,
}

/// Ends when it is dropped.
pub struct Names {
    tell: Sender<Heard>,
    thread: Option<JoinHandle<()>>,
}

impl Names {
    /// Returns `None` where the system cannot watch the repo. TypeScript then watches its files alone.
    pub fn watcher(repo: &Path) -> Option<Watcher> {
        let (tell, heard) = mpsc::channel();
        let kinds = EventKindMask::CREATE | EventKindMask::REMOVE | EventKindMask::MODIFY_NAME;
        let changed = tell.clone();
        let handler = move |event| {
            let _ = changed.send(Heard::Changed(event));
        };
        let config = Config::default().with_event_kinds(kinds).with_follow_symlinks(false);
        let mut system = RecommendedWatcher::new(handler, config).ok()?;
        watch_below(&mut system, repo).ok()?;
        Some(Watcher { system, heard, tell })
    }

    pub fn follow(watcher: Watcher, repo: PathBuf, mapper: PathBuf, files: Vec<String>) -> Self {
        let tell = watcher.tell.clone();
        let thread = thread::spawn(move || follow(watcher, &repo, &mapper, files));
        Self { tell, thread: Some(thread) }
    }
}

impl Drop for Names {
    fn drop(&mut self) {
        let _ = self.tell.send(Heard::Closed);
        if let Some(thread) = self.thread.take() {
            let _ = thread.join();
        }
    }
}

fn watch_below(system: &mut RecommendedWatcher, folder: &Path) -> notify::Result<()> {
    system.watch(folder, RecursiveMode::NonRecursive)?;
    for entry in std::fs::read_dir(folder)? {
        let entry = entry?;
        if entry.file_type()?.is_dir() && !is_skipped(&entry.path()) {
            watch_below(system, &entry.path())?;
        }
    }
    Ok(())
}

fn is_skipped(path: &Path) -> bool {
    let name = path.file_name().unwrap_or_default();
    SKIPPED.iter().any(|skipped| name == *skipped)
}

fn follow(mut watcher: Watcher, repo: &Path, mapper: &Path, mut known: Vec<String>) {
    let (mut is_pending, mut is_certain) = (false, false);
    loop {
        let heard = if is_pending {
            watcher.heard.recv_timeout(SETTLED)
        } else {
            watcher.heard.recv().map_err(|_| RecvTimeoutError::Disconnected)
        };
        match heard {
            Ok(Heard::Changed(Ok(event))) if !event.need_rescan() => {
                let mut names = event.paths.iter().filter(|path| !is_skipped(path)).peekable();
                if !is_about_names(event.kind) || names.peek().is_none() {
                    continue;
                }
                for path in names {
                    if path.symlink_metadata().is_ok_and(|found| found.is_dir()) {
                        // A folder that went away again has nothing to follow.
                        let _ = watch_below(&mut watcher.system, path);
                    }
                    // Git still lists a skill file after a folder took its place.
                    is_certain |= path.file_name().is_some_and(|name| name == SKILL_FILE);
                }
                is_pending = true;
            }
            // Some changes were lost.
            Ok(Heard::Changed(_)) => (is_pending, is_certain) = (true, true),
            Err(RecvTimeoutError::Timeout) => {
                is_pending = false;
                let Ok(found) = files(repo) else { continue };
                if (is_certain || found != known) && touch_index(repo, mapper).is_ok() {
                    (known, is_certain) = (found, false);
                }
            }
            Ok(Heard::Closed) | Err(RecvTimeoutError::Disconnected) => return,
        }
    }
}

fn is_about_names(kind: EventKind) -> bool {
    match kind {
        EventKind::Any
        | EventKind::Create(_)
        | EventKind::Remove(_)
        | EventKind::Modify(ModifyKind::Any | ModifyKind::Name(_)) => true,
        EventKind::Access(_)
        | EventKind::Modify(ModifyKind::Data(_) | ModifyKind::Metadata(_) | ModifyKind::Other)
        | EventKind::Other => false,
    }
}
