//! The folder a job runs in: a clone that borrows the objects of the project's repository, so the
//! config, refs, index and hooks the job writes stay in the folder.

use std::ffi::{OsStr, OsString};
use std::fs;
use std::io;
use std::path::{Path, PathBuf};

use rig_native::atomic::{make_private_folder, private_draft, write_private};
use rig_native::if_there;
use rig_native::links::resolve;
use rig_sync::shown_url;
use rig_worker::Project;
use rig_worker::protocol::Assignment;

use crate::host::{Allowed, GitError, Host};

#[derive(Debug, thiserror::Error)]
pub enum CheckoutError {
    #[error("commit {commit} unavailable and fetch disabled: {source}")]
    Unavailable { commit: String, source: GitError },
    #[error("{what}: {source}")]
    Git { what: &'static str, source: GitError },
    #[error("{what}: {source}")]
    Disk { what: &'static str, source: io::Error },
}

impl CheckoutError {
    /// Why git stopped, when it was git.
    pub fn git(&self) -> Option<&GitError> {
        match self {
            Self::Unavailable { source, .. } | Self::Git { source, .. } => Some(source),
            Self::Disk { .. } => None,
        }
    }
}

fn git(what: &'static str) -> impl Fn(GitError) -> CheckoutError {
    move |source| CheckoutError::Git { what, source }
}

fn disk(what: &'static str) -> impl Fn(io::Error) -> CheckoutError {
    move |source| CheckoutError::Disk { what, source }
}

/// A job keeps its folder until the worker confirms it has finished with [`JobFolder::remove`].
#[must_use]
pub struct JobFolder(PathBuf);

/// A folder with this marker may still belong to a job whose worker was interrupted. It is never
/// removed by a later worker without an explicit completion marker.
pub(crate) const ACTIVE_MARKER: &str = ".aqt-rig-active";
const DONE_MARKER: &str = ".aqt-rig-done";

impl JobFolder {
    pub fn new(folders: &Path) -> Result<Self, CheckoutError> {
        make_private_folder(folders).map_err(disk("create the folder of job folders"))?;
        let folder = private_draft("job-", folders);
        let folder = folder.map_err(disk("create the job folder"))?.keep();
        if let Err(error) = write_private(&folder.join(ACTIVE_MARKER), &[]) {
            let _ = remove(&folder);
            return Err(disk("mark the job folder active")(error));
        }
        Ok(Self(folder))
    }

    pub fn remove(self) -> io::Result<()> {
        let active = self.0.join(ACTIVE_MARKER);
        let done = self.0.join(DONE_MARKER);
        if if_there(fs::symlink_metadata(&active))?.is_some() {
            fs::rename(active, done)?;
        }
        remove(&self.0)
    }

    pub(crate) fn is_active(folder: &Path) -> bool {
        // Only a missing marker confirms that a previous job is no longer using its folder.
        !fs::symlink_metadata(folder.join(ACTIVE_MARKER))
            .is_err_and(|error| rig_native::is_missing(&error))
    }

    /// Makes the clone of `job` in this folder and gives its path.
    pub fn check_out(
        &self,
        host: &Host,
        project: &Project,
        job: &Assignment,
        allowed: &Allowed,
    ) -> Result<PathBuf, CheckoutError> {
        let repo = project.repo.as_path();
        let run = |folder: &Path, args: &[&OsStr]| host.git(folder, args, Vec::new(), allowed);
        let commit = format!("{}^{{commit}}", job.commit());
        if let Err(source) = run(repo, &["cat-file".as_ref(), "-e".as_ref(), commit.as_ref()]) {
            if !project.fetch {
                return Err(CheckoutError::Unavailable { commit: job.commit().into(), source });
            }
            let args = ["fetch", "--no-tags", "origin", job.commit()].map(OsStr::new);
            run(repo, &args).map_err(git("fetch commit"))?;
        }

        let root = resolve(&self.0).map_err(disk("find the job folder"))?;
        let (work, empty) = (root.join("work"), root.join("empty"));
        fs::create_dir(&empty).map_err(disk("create the job folder"))?;
        let quiet = NoHooks { host, allowed, option: option("core.hooksPath=", &empty) };
        let template = option("--template=", &empty);
        let clone = ["clone", "--quiet", "--shared", "--no-checkout"].map(OsStr::new);
        let clone = [&clone[..], &[&template, repo.as_ref(), work.as_ref()]].concat();
        quiet.git(&root, &clone).map_err(git("clone the repository"))?;
        point_origin_upstream(&quiet, repo, &work).map_err(git("set the origin of the clone"))?;
        let checkout = ["checkout", "--quiet", "--force", "--detach", "--no-recurse-submodules"];
        let checkout = [&checkout.map(OsStr::new)[..], &[job.commit().as_ref()]].concat();
        quiet.git(&work, &checkout).map_err(git("check out commit"))?;

        if !job.patch().is_empty() {
            let patch = root.join("changes.patch");
            write_private(&patch, job.patch()).map_err(disk("save patch"))?;
            let apply = ["apply", "--binary", "--whitespace=nowarn"].map(OsStr::new);
            let apply = [&apply[..], &[patch.as_ref()]].concat();
            quiet.git(&work, &apply).map_err(git("apply patch"))?;
        }
        Ok(work)
    }
}

impl Drop for JobFolder {
    fn drop(&mut self) {
        // A live marker means the job was not confirmed complete. Leave it for the next owner to
        // inspect rather than deleting a checkout whose process may have outlived this worker.
        if !Self::is_active(&self.0) {
            let _ = remove(&self.0);
        }
    }
}

/// Git with a hooks folder that is empty, so no hook of the owner runs for a job.
struct NoHooks<'a> {
    host: &'a Host,
    allowed: &'a Allowed,
    option: OsString,
}

impl NoHooks<'_> {
    fn git(&self, folder: &Path, args: &[&OsStr]) -> Result<Vec<u8>, GitError> {
        self.git_with(folder, args, Vec::new())
    }

    fn git_with(
        &self,
        folder: &Path,
        args: &[&OsStr],
        input: Vec<u8>,
    ) -> Result<Vec<u8>, GitError> {
        let args = [&["-c".as_ref(), self.option.as_os_str()], args].concat();
        self.host.git(folder, &args, input, self.allowed)
    }
}

/// An option of git that ends with a path, which it reads with slashes.
fn option(start: &str, path: &Path) -> OsString {
    let mut option = OsString::from(start);
    if cfg!(windows) {
        option.push(path.to_string_lossy().replace('\\', "/"));
    } else {
        option.push(path);
    }
    option
}

/// Gives the clone the origin of the repository instead of the repository itself, so a fetch or a
/// relative submodule URL reaches the project, and a push cannot reach the owner's checkout. The
/// clone's origin/* refs are what the last fetch of the repository left, rather than its local
/// branches, which clone records there. A repository without origin leaves the clone without one.
fn point_origin_upstream(quiet: &NoHooks<'_>, repo: &Path, work: &Path) -> Result<(), GitError> {
    let upstream = match quiet.git(repo, &words(&["remote", "get-url", "origin"])) {
        Ok(url) => Some(upstream_url(repo, String::from_utf8_lossy(&url).trim())),
        Err(GitError::Failed { code: Some(2), .. }) => None,
        Err(error) => return Err(error),
    };
    let fields = "--format=%(objectname)%00%(refname)%00%(symref)%00";
    let refs = match &upstream {
        Some(_) => quiet.git(repo, &words(&["for-each-ref", fields, "refs/remotes/origin/"]))?,
        None => Vec::new(),
    };
    quiet.git(work, &words(&["remote", "remove", "origin"]))?;
    let Some(upstream) = upstream else { return Ok(()) };
    let add = [&words(&["remote", "add", "origin"])[..], &[&upstream]].concat();
    quiet.git(work, &add)?;

    let (mut create, mut links) = (Vec::new(), Vec::new());
    for line in refs.split(|byte| *byte == b'\n') {
        let mut fields = line.split(|byte| *byte == 0);
        let (Some(object), Some(name), Some(leads_to)) =
            (fields.next(), fields.next(), fields.next())
        else {
            continue;
        };
        if leads_to.is_empty() {
            create.extend([b"create ", name, b" ", object, b"\n"].concat());
        } else {
            links.push([name, leads_to].map(|name| String::from_utf8_lossy(name).into_owned()));
        }
    }
    quiet.git_with(work, &words(&["update-ref", "--stdin"]), create)?;
    for [name, leads_to] in links {
        quiet.git(work, &["symbolic-ref".as_ref(), name.as_ref(), leads_to.as_ref()])?;
    }
    Ok(())
}

fn words<'a>(args: &[&'a str]) -> Vec<&'a OsStr> {
    args.iter().copied().map(OsStr::new).collect()
}

/// Makes a relative local path, which git reads from `repo`, absolute. Git takes a text whose first
/// colon comes before its first slash for a URL or `host:path`.
fn upstream_url(repo: &Path, url: &str) -> OsString {
    let url = shown_url(url.trim());
    let before_slash = url.split('/').next().unwrap_or_default();
    if before_slash.contains(':') || Path::new(&url).is_absolute() {
        return url.into();
    }
    repo.join(url).into()
}

/// Removes a job folder, also when the job left read-only files or folders in it, as a Go module
/// cache is.
pub fn remove(folder: &Path) -> io::Result<()> {
    if let Err(error) = if_there(fs::remove_dir_all(folder)) {
        make_writable(folder);
        if_there(fs::remove_dir_all(folder)).map_err(|_| error)?;
    }
    Ok(())
}

/// Follows no link, so it changes nothing outside `folder`. On Unix it leaves the files alone: removing
/// one takes rights to its folder only, and a file can share its mode with another place through a hard
/// link, as the packages of pnpm do.
fn make_writable(folder: &Path) {
    allow_removal(folder);
    for entry in fs::read_dir(folder).into_iter().flatten().flatten() {
        match entry.file_type() {
            Ok(kind) if kind.is_dir() => make_writable(&entry.path()),
            Ok(kind) if cfg!(windows) && kind.is_file() => allow_removal(&entry.path()),
            Ok(_) | Err(_) => {}
        }
    }
}

#[cfg(unix)]
fn allow_removal(path: &Path) {
    let _ = fs::set_permissions(path, std::os::unix::fs::PermissionsExt::from_mode(0o700));
}

#[cfg(windows)]
fn allow_removal(path: &Path) {
    if let Ok(info) = fs::metadata(path) {
        let mut permissions = info.permissions();
        #[expect(clippy::permissions_set_readonly_false, reason = "Windows has no mode to widen")]
        permissions.set_readonly(false);
        let _ = fs::set_permissions(path, permissions);
    }
}

#[cfg(test)]
mod tests {
    use super::upstream_url;
    use std::path::Path;

    #[cfg(unix)]
    #[test]
    fn removing_a_job_folder_leaves_the_mode_of_a_hard_linked_file() -> std::io::Result<()> {
        use std::fs::{self, Permissions};
        use std::os::unix::fs::PermissionsExt;

        let root = tempfile::tempdir()?;
        let (store, job) = (root.path().join("store"), root.path().join("job"));
        let sealed = job.join("modcache");
        fs::create_dir_all(&sealed)?;
        fs::write(&store, "program")?;
        fs::set_permissions(&store, Permissions::from_mode(0o755))?;
        fs::hard_link(&store, job.join("program"))?;
        fs::hard_link(&store, sealed.join("program"))?;
        fs::set_permissions(&sealed, Permissions::from_mode(0o500))?;

        super::remove(&job)?;
        assert!(!job.exists());
        assert_eq!(fs::metadata(&store)?.permissions().mode() & 0o777, 0o755);
        Ok(())
    }

    #[cfg(unix)]
    #[test]
    fn a_job_folder_is_private_even_on_an_existing_volume() -> Result<(), Box<dyn std::error::Error>>
    {
        use std::os::unix::fs::PermissionsExt;

        let jobs = tempfile::tempdir()?;
        let folder = super::JobFolder::new(jobs.path())?;
        let mode = std::fs::metadata(&folder.0)?.permissions().mode();
        assert_eq!(mode & 0o777, 0o700);
        folder.remove()?;
        Ok(())
    }

    #[test]
    fn a_job_clone_does_not_keep_credentials_in_its_origin() {
        assert_eq!(
            upstream_url(Path::new("/repo"), "https://worker:secret@example.test/project.git"),
            "https://example.test/project.git"
        );
    }

    #[test]
    fn a_relative_origin_stays_relative_to_the_project() {
        assert_eq!(
            upstream_url(Path::new("/repo"), "../upstream"),
            Path::new("/repo").join("../upstream").as_os_str()
        );
    }
}
