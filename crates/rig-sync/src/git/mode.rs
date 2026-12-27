use std::collections::{BTreeMap, HashSet};
use std::ffi::OsString;
use std::fs;
use std::io::ErrorKind;
use std::path::PathBuf;

use rig_native::atomic::private_draft;
use rig_native::os_name;
use rig_native::process::Input;
use tempfile::TempDir;

use super::{Git, GitError, Result, Upstream, With, fields, line, literal, not_signed, trimmed};
use crate::engine::Attendance;
use crate::path::RepoPath;
use crate::source::{Advanced, LocalChange, Published, Revision, ShareCommit, SyncSource};

const IN_THE_WAY: &str = "local changes are in the way of the update";

/// The steps that differ between a run and its plan. Everything else in [`Git`] only reads, or
/// writes objects that nothing refers to, where [`Mode::objects`] says.
pub trait Mode: Sized {
    fn finish_record(git: &Git<Self>) -> Result<()>;

    fn objects(&self) -> Vec<(&'static str, OsString)>;

    fn record(
        git: &Git<Self>,
        onto: &Revision,
        path: &RepoPath,
        message: &str,
        attendance: Attendance,
    ) -> Result<Revision>;

    fn advance(git: &Git<Self>, from: &Revision, to: &Revision) -> Result<Advanced>;

    fn publish(
        git: &Git<Self>,
        remote: &Upstream,
        revision: &Revision,
        attendance: Attendance,
    ) -> Result<Published>;

    fn share(
        git: &Git<Self>,
        onto: &Revision,
        files: &BTreeMap<RepoPath, Vec<u8>>,
        message: &str,
        attendance: Attendance,
    ) -> Result<ShareCommit>;
}

/// Works on the checkout itself.
#[derive(Clone, Copy, Debug)]
pub struct Live;

fn unfinished(git: &Git) -> Result<PathBuf> {
    let path = git.run(["rev-parse", "--path-format=absolute", "--git-path", "aqt-rig-record"])?;
    Ok(PathBuf::from(os_name(line(&path))))
}

impl Mode for Live {
    /// Stages what a record committed, except where the owner staged something since.
    fn finish_record(git: &Git) -> Result<()> {
        let file = unfinished(git)?;
        let failed = |source| GitError::File { path: file.clone(), source };
        let Some(noted) = rig_native::if_there(fs::read(&file)).map_err(failed)? else {
            return Ok(());
        };
        let mut noted = fields(&noted);
        let before = String::from_utf8_lossy(noted.next().unwrap_or_default()).into_owned();
        if git.resolve("HEAD")?.as_str() == before {
            // A killed parent can leave git in a hook with the old HEAD. Keep the note until a
            // later checkout observes the commit, otherwise the orphaned git can leave a stale
            // owner index behind after this run has already removed the note.
            return Ok(());
        }
        let args = [
            "diff-index",
            "--cached",
            "--ita-invisible-in-index",
            "--name-only",
            "-z",
            "--no-renames",
            &before,
            "--",
        ];
        let staged = git.run(args)?;
        let staged: HashSet<_> = fields(&staged).collect();
        let paths: Vec<_> = noted.filter(|path| !staged.contains(path)).collect();
        if !paths.is_empty() {
            let with = With {
                env: vec![("GIT_LITERAL_PATHSPECS", "1".into())],
                input: Input::Bytes(paths.join(&0)),
                ..With::default()
            };
            let reset = ["reset", "-q", "--pathspec-from-file=-", "--pathspec-file-nul"];
            git.run_with(reset, &with)?;
        }
        fs::remove_file(&file).map_err(failed)
    }

    fn objects(&self) -> Vec<(&'static str, OsString)> {
        Vec::new()
    }

    /// Runs without a signature, since nobody may be there to answer for a key.
    fn record(
        git: &Git,
        _: &Revision,
        path: &RepoPath,
        message: &str,
        attendance: Attendance,
    ) -> Result<Revision> {
        let owned = path.clone();
        let path = literal(&owned);
        if git.index_lock()?.is_some() {
            return Err(GitError::Busy("record own skills".into()));
        }
        let flags = git.run(["ls-files", "-z", "-v", "--full-name"])?;
        let flags: Vec<_> = fields(&flags)
            .filter_map(|entry| {
                let tag = *entry.first()?;
                let path = RepoPath::new(entry.get(2..)?);
                let skipped = tag.eq_ignore_ascii_case(&b'S');
                let assumed = tag.is_ascii_lowercase();
                (skipped || assumed)
                    .then_some((path, skipped))
                    .filter(|(path, _)| path.is_or_is_in(&owned))
            })
            .collect();
        let at = std::env::temp_dir();
        let scratch = private_draft("aqt-rig-record-", &at)
            .map_err(|source| GitError::File { path: at, source })?;
        let index = scratch.path().join("index");
        let run = |args: Vec<OsString>, mut with: With<'_>| {
            with.env.push(("GIT_INDEX_FILE", index.clone().into()));
            let config = ["-c", "core.splitIndex=false"].into_iter().map(OsString::from);
            git.run_with(config.chain(args), &with)
        };
        // Build a complete index of the requested path away from the owner's index. If this
        // process is cut off, Git can leave only the private draft behind.
        let head = git.resolve("HEAD")?;
        run(vec!["read-tree".into(), head.as_str().into()], With::default())?;
        for (path, skipped) in &flags {
            let flag = if *skipped { "--skip-worktree" } else { "--assume-unchanged" };
            let args: Vec<OsString> = ["update-index", flag, "--"]
                .into_iter()
                .map(OsString::from)
                .chain([os_name(path.as_bytes())])
                .collect();
            let with = With { env: vec![("GIT_LITERAL_PATHSPECS", "1".into())], ..With::default() };
            run(args, with)?;
        }
        let add =
            ["add", "-A", "--"].into_iter().map(OsString::from).chain([path.clone()]).collect();
        run(add, With::default())?;
        let changed = ["diff-index", "--cached", "--name-only", "-z", "--no-renames"]
            .into_iter()
            .map(OsString::from)
            .chain([head.as_str().into(), "--".into()])
            .collect();
        let changed: Vec<_> = fields(&run(changed, With::default())?).map(RepoPath::new).collect();
        if changed.is_empty() {
            return git.resolve("HEAD");
        }
        let mut contents = [head.as_str().as_bytes(), b"\0"].concat();
        let path_file = scratch.path().join("paths");
        let mut paths = Vec::new();
        let mut pathspecs = Vec::new();
        for path in &changed {
            paths.extend_from_slice(path.as_bytes());
            paths.push(0);
            pathspecs.extend_from_slice(b":(literal)");
            pathspecs.extend_from_slice(path.as_bytes());
            pathspecs.push(0);
        }
        contents.extend_from_slice(&paths);
        fs::write(&path_file, pathspecs)
            .map_err(|source| GitError::File { path: path_file.clone(), source })?;
        let pathspec = format!("--pathspec-from-file={}", path_file.display());
        // Whatever ends this run, the next one brings the owner's index up to the commit.
        let unfinished = unfinished(git)?;
        rig_native::atomic::write_private(&unfinished, &contents)
            .map_err(|source| GitError::File { path: unfinished, source })?;
        let commit: Vec<OsString> = [
            "commit",
            "-q",
            "--no-gpg-sign",
            "-m",
            message,
            "--only",
            &pathspec,
            "--pathspec-file-nul",
        ]
        .into_iter()
        .map(OsString::from)
        .collect();
        let with = With::default().asking(attendance);
        if let Err(error) = run(commit, with) {
            let _ = Self::finish_record(git);
            return Err(error);
        }
        Self::finish_record(git)?;
        git.resolve("HEAD")
    }

    fn advance(git: &Git, from: &Revision, to: &Revision) -> Result<Advanced> {
        let files = staged_under(git, from, to)?;
        if !files.is_empty() {
            return Ok(Advanced::Refused { message: IN_THE_WAY.into(), files });
        }
        let args = ["merge", "-q", "--ff-only", "--no-autostash", "--no-overwrite-ignore"];
        match git.run(args.iter().chain(&["--no-stat", to.as_str()])) {
            Ok(_) => Ok(Advanced::Moved),
            Err(error) => git.refused(error, |why| Advanced::Refused {
                message: format!("git refused the update: {why}"),
                files: Vec::new(),
            }),
        }
    }

    fn publish(
        git: &Git,
        remote: &Upstream,
        revision: &Revision,
        attendance: Attendance,
    ) -> Result<Published> {
        let refspec = format!("{revision}:{}", remote.merge);
        let args = ["push", "-q", "--recurse-submodules=no", "--no-follow-tags"];
        let target = ["--end-of-options", &remote.remote, &refspec];
        match git.run_with(args.iter().chain(&target), &git.network()?.asking(attendance)) {
            Ok(_) => Ok(Published::Done),
            Err(GitError::Failed { message, .. }) => Ok(Published::Refused(message)),
            Err(error @ (GitError::TimedOut { .. } | GitError::Killed { .. })) => {
                Ok(Published::Refused(error.to_string()))
            }
            Err(error) => Err(error),
        }
    }

    fn share(
        git: &Git,
        onto: &Revision,
        files: &BTreeMap<RepoPath, Vec<u8>>,
        message: &str,
        attendance: Attendance,
    ) -> Result<ShareCommit> {
        let scheduled = attendance == Attendance::Scheduled;
        // A signing config that cannot be read holds the value, like a signature that fails.
        let format = match git.signing_format() {
            Ok(format) => format,
            Err(error) => return Ok(not_signed(scheduled, &error)),
        };
        if let Some(format) = &format
            && scheduled
        {
            match git.signs_quietly(format) {
                Ok(true) => {}
                Ok(false) => return Ok(ShareCommit::SignByHand),
                Err(error) => return Ok(not_signed(scheduled, &error)),
            }
        }
        let tree = git.tree_from(onto.as_str(), |run| {
            for (path, content) in files {
                let input = With { input: Input::Bytes(content.clone()), ..With::default() };
                let blob = trimmed(&git.run_with(["hash-object", "-w", "--stdin"], &input)?);
                let entry =
                    os_name(&[format!("100644,{blob},").as_bytes(), path.as_bytes()].concat());
                run(&["update-index".as_ref(), "--add".as_ref(), "--cacheinfo".as_ref(), &entry])?;
            }
            Ok(())
        })?;
        if format.is_none() {
            return git.commit_tree(&tree, message, &[onto]).map(ShareCommit::Made);
        }
        let args = ["commit-tree", "-S", "-m", message, "-p", onto.as_str(), &tree];
        let with = match attendance {
            // A key's passphrase is asked for there.
            Attendance::Terminal => With::default().asking(attendance),
            Attendance::Scheduled | Attendance::Unattended => With {
                env: vec![
                    ("SSH_ASKPASS_REQUIRE", "never".into()),
                    ("SSH_AUTH_SOCK", OsString::new()),
                ],
                ..With::default()
            },
        };
        match git.run_with(args, &with) {
            Ok(commit) => Ok(ShareCommit::Made(Revision::new(trimmed(&commit)))),
            Err(error) => Ok(not_signed(scheduled, &error)),
        }
    }
}

/// The staged files inside a folder that the update turns into a file. Git drops these without a
/// word, where it refuses for every other local change.
fn staged_under(git: &Git, from: &Revision, to: &Revision) -> Result<Vec<RepoPath>> {
    let staged: Vec<_> = git.local_changes()?.into_iter().filter(|c| c.staged).collect();
    if staged.is_empty() {
        return Ok(Vec::new());
    }
    let incoming = git.changed(from, to)?;
    let mut under = Vec::new();
    for change in staged {
        if !incoming.iter().any(|path| change.path.below(path).is_some()) {
            continue;
        }
        // The stage is written out, since 0:foo would be read as a stage and a path.
        let entry = [b":0:", change.path.as_bytes()].concat();
        let query = ["rev-parse", "-q", "--verify"].map(OsString::from);
        if git.ask(query.into_iter().chain([os_name(&entry)]))?.is_some() {
            under.push(change.path);
        }
    }
    Ok(under)
}

/// Works out what a run would do. It has no step that moves a branch, writes the index or the
/// checkout, or pushes. The objects it needs go to a folder that is removed with it.
#[derive(Debug)]
pub struct Plan {
    objects: TempDir,
    /// The objects of the checkout, which it only reads.
    store: OsString,
}

impl Plan {
    pub(super) fn beside(store: &[u8]) -> Result<Self> {
        // Quoted, since a colon in the path would end it there.
        let mut quoted = vec![b'"'];
        for byte in store {
            if matches!(byte, b'"' | b'\\') {
                quoted.push(b'\\');
            }
            quoted.push(*byte);
        }
        quoted.push(b'"');
        let at = std::env::temp_dir();
        let objects = private_draft("aqt-rig-dry-run-", &at)
            .map_err(|source| GitError::File { path: at, source })?;
        Ok(Self { objects, store: os_name(&quoted) })
    }
}

impl Mode for Plan {
    fn finish_record(_: &Git<Self>) -> Result<()> {
        Ok(())
    }

    fn objects(&self) -> Vec<(&'static str, OsString)> {
        vec![
            ("GIT_OBJECT_DIRECTORY", self.objects.path().into()),
            ("GIT_ALTERNATE_OBJECT_DIRECTORIES", self.store.clone()),
        ]
    }

    fn record(
        git: &Git<Self>,
        onto: &Revision,
        path: &RepoPath,
        message: &str,
        _: Attendance,
    ) -> Result<Revision> {
        let path = literal(path);
        let add = ["add".as_ref(), "-A".as_ref(), "--".as_ref(), path.as_os_str()];
        let tree = git.tree_from(onto.as_str(), |run| run(&add).map(drop))?;
        git.commit_tree(&tree, message, &[onto])
    }

    /// Predicts what git would refuse: an incoming file that meets a local change or an ignored
    /// file.
    fn advance(git: &Git<Self>, from: &Revision, to: &Revision) -> Result<Advanced> {
        let incoming = git.changed(from, to)?;
        let planned: HashSet<_> = git.changed(&git.resolve("HEAD")?, from)?.into_iter().collect();
        // Git writes an incoming file over one that is only deleted.
        let is_left = |change: &LocalChange| {
            let found = change.path.local(&git.root).symlink_metadata();
            change.staged || !found.is_err_and(|error| error.kind() == ErrorKind::NotFound)
        };
        let changed = git.local_changes()?.into_iter();
        let changed = changed.filter(|c| is_left(c) && !planned.contains(&c.path)).map(|c| c.path);
        let ignored = git.run(["ls-files", "-z", "--others", "--ignored", "--exclude-standard"])?;
        let files: Vec<_> = changed
            .chain(fields(&ignored).map(RepoPath::new))
            .filter(|path| {
                incoming.iter().any(|new| path.is_or_is_in(new) || new.is_or_is_in(path))
            })
            .collect();
        if files.is_empty() {
            return Ok(Advanced::Moved);
        }
        Ok(Advanced::Refused { message: IN_THE_WAY.into(), files })
    }

    fn publish(_: &Git<Self>, _: &Upstream, _: &Revision, _: Attendance) -> Result<Published> {
        Ok(Published::Done)
    }

    fn share(
        _: &Git<Self>,
        _: &Revision,
        _: &BTreeMap<RepoPath, Vec<u8>>,
        _: &str,
        _: Attendance,
    ) -> Result<ShareCommit> {
        Ok(ShareCommit::Planned)
    }
}
