//! Installs releases of aqt-rig through mise, which checks each download.

use std::path::{Path, PathBuf};
use std::time::Duration;

use rig_config::{Pin, RELEASES, Release};
use rig_native::links::{resolve, within};
use rig_native::lock::Lock;
use rig_native::records::StateFolder;
use rig_state::{Hold, WriterError, lock_to_write};
use rig_tools::{Http, SendError};
use serde::Deserialize;

use crate::programs::{Call, CallError, Programs, Why};
use crate::upgrade::{cause, upgrade_lock};

/// How long each call of mise may take when nobody watches.
pub const SELF_LIMIT: Duration = Duration::from_mins(10);
/// How long the timer's sync leaves a release alone after its install failed.
pub const SELF_RETRY: Duration = Duration::from_hours(24);

/// aqt-rig as mise names it.
const TOOL: &str = "github:Aquitano/aqt-rig";
/// Longer than `--version` needs, since a virus scanner may read a new binary first.
const CONFIRM_LIMIT: Duration = Duration::from_mins(1);
const QUESTION_LIMIT: Duration = Duration::from_mins(1);

#[derive(Debug, thiserror::Error)]
pub enum SelfUpgradeError {
    #[error("mise did not install this aqt-rig")]
    NotMise,
    #[error(transparent)]
    Writer(#[from] WriterError),
    #[error("{0}")]
    Mise(String),
    #[error("read mise ls: {0}")]
    Unreadable(serde_json::Error),
    #[error("mise ls does not list aqt-rig {0} after its install")]
    NotListed(Release),
    #[error("{}: {source}", path.display())]
    Missing { path: PathBuf, source: std::io::Error },
    #[error("the installed aqt-rig {release} does not run: {source}")]
    DoesNotRun { release: Release, source: CallError },
    #[error("{} is release {:?}, not {want}", path.display(), found.as_ref().map(Release::to_string).unwrap_or_default())]
    OtherRelease { path: PathBuf, found: Option<Release>, want: Release },
    #[error("ask GitHub for the latest release: {0}")]
    Ask(#[from] SendError),
    #[error("GitHub names no latest release at {RELEASES}/latest: {0}")]
    NoLatest(String),
}

type Result<T, E = SelfUpgradeError> = std::result::Result<T, E>;

pub struct SelfUpgrade<'a> {
    pub programs: &'a dyn Programs,
    /// The running binary, with links resolved.
    pub executable: &'a Path,
    /// The running release, or `None` for a development build.
    pub running: Option<Release>,
    pub folder: &'a StateFolder,
    /// How long each call of mise may take.
    pub limit: Option<Duration>,
}

/// A release of aqt-rig and its binary.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Installed {
    pub release: Release,
    pub binary: PathBuf,
}

/// One entry of `mise ls`.
#[derive(Deserialize)]
#[serde(default)]
#[derive(Default)]
struct Listed {
    version: String,
    install_path: PathBuf,
    installed: bool,
    active: bool,
}

/// Where the binary of a release is.
enum Place {
    Installed(PathBuf),
    /// Where mise would put it.
    Absent(PathBuf),
}

impl SelfUpgrade<'_> {
    /// Fails when mise did not install the running program.
    pub fn check(&self) -> Result<()> {
        self.own(&self.listed()?).map(drop)
    }

    /// Where mise keeps the binary of a release, whether or not it is installed.
    pub fn binary(&self, release: &Release) -> Result<PathBuf> {
        Ok(match self.place(&self.listed()?, release)? {
            Place::Installed(path) | Place::Absent(path) => path,
        })
    }

    /// Installs a release and makes it the global one in mise, once its binary says it is that
    /// release, so a failure leaves the running one in use.
    pub fn install(&self, release: &Release) -> Result<PathBuf> {
        self.install_unless(release, None).map(|installed| installed.binary)
    }

    /// Installs a release unless mise already runs it, or a newer one that `pin` allows, which the
    /// owner chose. mise then stays as it is, and that one is returned.
    pub fn follow(&self, release: &Release, pin: &Pin) -> Result<Installed> {
        self.install_unless(release, Some(pin))
    }

    /// Fails while a rollback holds this home, except for someone who moves to a newer release: the hold
    /// ends only on a release that the branch pins. An older one may not know of holds.
    pub fn refuse_held(&self, release: &Release) -> Result<(), WriterError> {
        if self.is_newer(release) { Ok(()) } else { Hold::refuse(self.folder) }
    }

    fn is_newer(&self, release: &Release) -> bool {
        self.running.as_ref().is_some_and(|running| running.is_older_than(release))
    }

    fn lock(&self, release: &Release, pin: Option<&Pin>) -> Result<Lock, WriterError> {
        let path = upgrade_lock(self.folder);
        if pin.is_none() && self.is_newer(release) {
            Ok(Lock::take(&path)?)
        } else {
            lock_to_write(&path, self.folder)
        }
    }

    fn install_unless(&self, release: &Release, pin: Option<&Pin>) -> Result<Installed> {
        let _held = self.lock(release, pin)?;
        let named = format!("{TOOL}@{release}");
        let mut listed = self.listed()?;
        let mut chosen = choose(&listed, release, pin);
        let binary = match self.place(&listed, &chosen)? {
            Place::Installed(path) => path,
            Place::Absent(_) => {
                self.mise(&["install", &named]).map_err(mise_failed)?;
                // The owner may have chosen another release during the download.
                listed = self.listed()?;
                chosen = choose(&listed, release, pin);
                match self.place(&listed, &chosen)? {
                    Place::Installed(path) => path,
                    Place::Absent(_) => return Err(SelfUpgradeError::NotListed(release.clone())),
                }
            }
        };
        self.confirm(&binary, &chosen)?;
        // A job on macOS comes here on every run, since it cannot move itself to the new binary.
        let is_in_use = pin.is_some() && selected(&listed).as_ref() == Some(release);
        if chosen == *release && !is_in_use {
            self.make_global(release, &named)?;
        }
        Ok(Installed { release: chosen, binary })
    }

    fn listed(&self) -> Result<Vec<Listed>> {
        let list = self.mise(&["ls", "--json", TOOL]).map_err(|error| match error.why {
            Why::NotFound(_) => SelfUpgradeError::NotMise,
            Why::Exit(_)
            | Why::Deadline(_)
            | Why::Interrupted
            | Why::NotStarted
            | Why::Other(_) => mise_failed(error),
        })?;
        let list: Option<Vec<Listed>> =
            serde_json::from_slice(&list).map_err(SelfUpgradeError::Unreadable)?;
        Ok(list.unwrap_or_default())
    }

    /// The folder of the running release and where its binary is below that.
    fn own(&self, listed: &[Listed]) -> Result<(PathBuf, PathBuf)> {
        let own = listed.iter().find_map(|one| {
            let root = resolve(&one.install_path).ok()?;
            within(self.executable, &root).then(|| {
                let below = self.executable.components().skip(root.components().count());
                (root, below.collect::<PathBuf>())
            })
        });
        own.ok_or(SelfUpgradeError::NotMise)
    }

    fn place(&self, listed: &[Listed], release: &Release) -> Result<Place> {
        let (root, below) = self.own(listed)?;
        let release = release.to_string();
        match listed.iter().find(|one| one.installed && one.version == release) {
            Some(one) => {
                let path = one.install_path.join(below);
                resolve(&path)
                    .map(Place::Installed)
                    .map_err(|source| SelfUpgradeError::Missing { path, source })
            }
            None => {
                let beside = root.parent().unwrap_or(&root);
                Ok(Place::Absent(beside.join(release).join(below)))
            }
        }
    }

    fn confirm(&self, binary: &Path, want: &Release) -> Result<()> {
        let found = release_of(self.programs, binary, Some(CONFIRM_LIMIT))
            .map_err(|source| SelfUpgradeError::DoesNotRun { release: want.clone(), source })?;
        if found.as_ref() == Some(want) {
            Ok(())
        } else {
            Err(SelfUpgradeError::OtherRelease { path: binary.into(), found, want: want.clone() })
        }
    }

    /// mise saves its choice before it rebuilds its shims, so a failure after that counts as done when
    /// mise then runs the release.
    fn make_global(&self, release: &Release, named: &str) -> Result<()> {
        let Err(error) = self.mise(&["use", "-g", "--pin", named]) else { return Ok(()) };
        match self.listed() {
            Ok(listed) if selected(&listed).as_ref() == Some(release) => Ok(()),
            Ok(_) | Err(_) => Err(mise_failed(error)),
        }
    }

    fn mise(&self, args: &[&str]) -> Result<Vec<u8>, CallError> {
        self.programs.run(&Call::new("mise", args).within(self.limit))
    }
}

fn mise_failed(error: CallError) -> SelfUpgradeError {
    SelfUpgradeError::Mise(cause(&error))
}

/// The newest release mise runs as aqt-rig now.
fn selected(listed: &[Listed]) -> Option<Release> {
    let active = listed.iter().filter(|one| one.installed && one.active);
    active
        .filter_map(|one| Release::new(&one.version))
        .reduce(|newest, one| if newest.is_older_than(&one) { one } else { newest })
}

/// `release`, or the newer one mise runs when `pin` allows it.
fn choose(listed: &[Listed], release: &Release, pin: Option<&Pin>) -> Release {
    let newer = selected(listed).filter(|current| {
        release.is_older_than(current) && pin.is_some_and(|pin| pin.allows(current))
    });
    newer.unwrap_or_else(|| release.clone())
}

/// Which release the aqt-rig at `binary` says it is. A build that is none gives `None`.
pub fn release_of(
    programs: &dyn Programs,
    binary: &Path,
    limit: Option<Duration>,
) -> Result<Option<Release>, CallError> {
    let line = programs.run(&Call::new(binary, ["--version"]).within(limit))?;
    let line = String::from_utf8_lossy(&line);
    let line = line.trim();
    Ok(Release::of_version_line(line.strip_prefix("aqt-rig version ").unwrap_or(line)))
}

/// The release GitHub calls the latest. mise is not asked, since it leaves out releases younger than
/// its minimum_release_age, a day by default.
pub fn latest_release(http: &Http) -> Result<Release> {
    let answer = http.head(&format!("{RELEASES}/latest"), QUESTION_LIMIT)?;
    let named = answer.location.as_deref().and_then(release_in);
    named.ok_or_else(|| SelfUpgradeError::NoLatest(answer.status.to_string()))
}

fn release_in(location: &str) -> Option<Release> {
    Release::new(location.strip_prefix(RELEASES)?.strip_prefix("/tag/v")?)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_an_address_of_a_release_names_the_latest_one() {
        let named = |location: &str| release_in(location).map(|release| release.to_string());
        assert_eq!(named(&format!("{RELEASES}/tag/v0.10.1")).as_deref(), Some("0.10.1"));
        for other in ["", "/tag/v0.10.1", "https://example.com/tag/v0.10.1"] {
            assert_eq!(named(other), None);
        }
        assert_eq!(named(&format!("{RELEASES}/tag/v0.10.1-rc.1")), None);
        assert_eq!(named(&format!("{RELEASES}/tag/argus-v0.1.0")), None);
    }
}
