//! The modules aqt-rig ships, which a repo copies into its `lib`. A copy is the repo's: only one that
//! is still as it was copied is ever replaced.

use std::collections::{BTreeMap, BTreeSet};
use std::fmt::{self, Display, Formatter, Write};
use std::path::Path;
use std::{fs, io};

use include_dir::{Dir, include_dir};
use rig_native::atomic::ChangeError;
use rig_script::specifiers;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use similar::TextDiff;

use crate::editor;
use crate::example::EXAMPLE;
use crate::repo_files::{Changes, link_on_the_way, make_folder, make_new_folder};

/// Where the copies of a repo are.
pub const FOLDER: &str = "lib";

/// Lists the copies of a repo.
pub const MANIFEST: &str = "lib/modules.json";

static MODULES: Dir<'_> = include_dir!("$CARGO_MANIFEST_DIR/../../internal/rigts/lib");
/// What each module does, and the lowest release it needs.
static ABOUT: Dir<'_> = include_dir!("$CARGO_MANIFEST_DIR/../../internal/rigts/libmeta");

type Files = BTreeMap<String, Vec<u8>>;

/// A module of the library.
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Shipped {
    pub name: String,
    /// One line that names the function a profile calls and what it does.
    pub purpose: String,
    /// The lowest release it needs.
    pub requires: String,
}

/// A module the repo has a copy of, as its manifest lists it.
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Copied {
    pub name: String,
    /// The folder of the copy, as a slash path in the repo.
    pub path: String,
    /// The release it was copied from.
    pub version: String,
    /// The lowest release it needs.
    pub requires: String,
    /// Of its files as they were copied.
    pub hash: String,
}

/// How a copy stands to the module that this aqt-rig ships.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum Standing {
    Current,
    Behind,
    Edited,
    EditedAndBehind,
    /// This aqt-rig ships no such module.
    Unknown,
}

#[derive(Clone, Debug, Serialize)]
pub struct Copy {
    pub name: String,
    pub path: String,
    pub copied: String,
    /// This release, or empty when it ships no such module.
    pub shipped: String,
    pub state: Standing,
}

#[derive(Debug, thiserror::Error)]
pub enum ManifestError {
    #[error("read {MANIFEST}: {0}")]
    Read(#[from] io::Error),
    #[error("{MANIFEST} does not parse: {0}")]
    Parse(#[from] serde_json::Error),
    #[error("{MANIFEST} has no list of modules")]
    NoList,
    #[error("{MANIFEST} lists the module {0} twice")]
    Twice(String),
    #[error("{MANIFEST} lists no module {0}")]
    Unlisted(String),
}

/// Why a module was not copied or updated.
#[derive(Debug, thiserror::Error)]
pub enum CopyError {
    #[error(transparent)]
    Manifest(#[from] ManifestError),
    #[error("aqt-rig has no module {0}; it has {names}", names = names())]
    NoModule(String),
    #[error("{link} is a link, and {command} writes only into folders of the repo")]
    Linked { link: String, command: &'static str },
    #[error("{0} is there already and {MANIFEST} does not list it; move it away and add again")]
    NotListed(String),
    #[error("{FOLDER}/{0} is there already; aqt-rig module update {0} updates it")]
    There(String),
    #[error("list the files of the repo: {0}")]
    List(#[source] io::Error),
    #[error("{file}: {source}")]
    File { file: String, source: io::Error },
    /// The code of the repo that names the module does not parse.
    #[error("{0}")]
    Code(String),
    #[error("{file} imports {module} through the link {link}; add rewrites only files of the repo")]
    Through { file: String, module: String, link: String },
    #[error("{0} is edited, so module update leaves it as it is")]
    Edited(String),
    #[error(transparent)]
    Change(#[from] ChangeError),
    #[error("{why}\nundo the partial add: {undo}")]
    HalfAdded { why: Box<ChangeError>, undo: Box<ChangeError> },
}

/// What a copy of a module changed in the repo.
#[derive(Debug)]
pub struct Added {
    /// Every file it wrote or changed.
    pub files: Vec<String>,
    /// The places that still name the module otherwise than in an import with a plain string.
    pub untouched: Vec<String>,
}

impl Display for Standing {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.write_str(match self {
            Self::Current => "current",
            Self::Behind => "behind",
            Self::Edited => "edited",
            Self::EditedAndBehind => "edited-and-behind",
            Self::Unknown => "unknown",
        })
    }
}

impl Display for Copy {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        let Self { path, copied, shipped, state, .. } = self;
        let ships = if *state == Standing::Unknown { "none" } else { shipped };
        write!(f, "{path}, copied from {copied}, this aqt-rig ships {ships}: {state}")
    }
}

/// The manifest of a repo. One that has none lists nothing.
struct Manifest {
    data: Option<Vec<u8>>,
    modules: Vec<Copied>,
}

impl Manifest {
    fn read(repo: &Path) -> Result<Self, ManifestError> {
        #[derive(Deserialize)]
        struct Written {
            modules: Option<Vec<Copied>>,
        }
        let data = match fs::read(repo.join(MANIFEST)) {
            Ok(data) => data,
            Err(error) if error.kind() == io::ErrorKind::NotFound => {
                return Ok(Self { data: None, modules: Vec::new() });
            }
            Err(error) => return Err(error.into()),
        };
        let written = serde_json::from_slice::<Written>(&data)?;
        let modules = written.modules.ok_or(ManifestError::NoList)?;
        let mut names = BTreeSet::new();
        match modules.iter().find(|module| !names.insert(&module.name)) {
            Some(twice) => Err(ManifestError::Twice(twice.name.clone())),
            None => Ok(Self { data: Some(data), modules }),
        }
    }

    fn find(&self, name: &str) -> Option<&Copied> {
        self.modules.iter().find(|module| module.name == name)
    }

    /// Lists a module in place of the one of its name.
    fn write(self, copied: Copied, changes: &mut Changes<'_>) -> Result<(), CopyError> {
        #[derive(Serialize)]
        struct Written {
            modules: Vec<Copied>,
        }
        let Self { data, mut modules } = self;
        modules.retain(|module| module.name != copied.name);
        modules.push(copied);
        modules.sort_by(|a, b| a.name.cmp(&b.name));
        let text = rig_status::json(&Written { modules }).map_err(ManifestError::Parse)? + "\n";
        Ok(changes.write(MANIFEST.into(), data, text.into_bytes())?)
    }
}

/// How each copy of the repo stands to what this aqt-rig, whose release is `release`, ships.
pub fn standing(repo: &Path, release: &str) -> Result<Vec<Copy>, ManifestError> {
    let stands = |copied: Copied| {
        let shipped = shipped(&copied.name);
        let state = shipped.as_ref().map_or(Standing::Unknown, |shipped| {
            let is_edited =
                read_copy(repo, &copied.path).map_or(true, |own| hash(&own) != copied.hash);
            match (is_edited, hash(shipped) != copied.hash) {
                (false, false) => Standing::Current,
                (false, true) => Standing::Behind,
                (true, false) => Standing::Edited,
                (true, true) => Standing::EditedAndBehind,
            }
        });
        let shipped = shipped.map_or("", |_| release).into();
        Copy { name: copied.name, path: copied.path, copied: copied.version, shipped, state }
    };
    Ok(Manifest::read(repo)?.modules.into_iter().map(stands).collect())
}

/// Every module that ships, by name.
pub fn library() -> Vec<Shipped> {
    let mut library: Vec<_> =
        ABOUT.files().filter_map(|file| about(file.path().file_stem()?.to_str()?)).collect();
    library.sort_by(|a, b| a.name.cmp(&b.name));
    library
}

fn about(name: &str) -> Option<Shipped> {
    let about = ABOUT.get_file(format!("{name}.json"))?;
    let about = serde_json::from_slice(about.contents()).unwrap_or_default();
    Some(Shipped { name: name.into(), ..about })
}

fn names() -> String {
    library().into_iter().map(|module| module.name).collect::<Vec<_>>().join(", ")
}

/// Copies a module into the repo, points what imports it from `aqt-rig` at the copy, and lists it in
/// the manifest. It looks at every path before it writes any, and a write that fails takes back the
/// ones before it.
pub fn add(repo: &Path, name: &str, release: &str) -> Result<Added, CopyError> {
    let Some(files) = shipped(name) else { return Err(CopyError::NoModule(name.into())) };
    let manifest = Manifest::read(repo)?;
    let into = format!("{FOLDER}/{name}");
    if let Some(link) = [&into, MANIFEST].iter().find_map(|path| link_on_the_way(repo, path)) {
        return Err(CopyError::Linked { link, command: "add" });
    }
    let folder = repo.join(&into);
    if folder.symlink_metadata().is_ok() {
        return Err(match manifest.find(name) {
            Some(_) => CopyError::There(name.into()),
            None => CopyError::NotListed(into),
        });
    }
    let Imports { rewritten, untouched } = point_imports(repo, name, &files)?;
    // It fails when another add made the folder meanwhile, whose copy an undo would take away.
    let reserved = make_folder(&repo.join(FOLDER)).and_then(|()| make_new_folder(&folder));
    reserved.map_err(|source| {
        if source.kind() == io::ErrorKind::AlreadyExists {
            CopyError::There(name.into())
        } else {
            CopyError::File { file: into.clone(), source }
        }
    })?;
    let copied = Copied {
        name: name.into(),
        path: into.clone(),
        version: release.into(),
        requires: about(name).unwrap_or_default().requires,
        hash: hash(&files),
    };
    let mut changes = Changes::new(repo);
    let write = || {
        for (file, data) in files {
            changes.write(format!("{into}/{file}"), None, data)?;
        }
        for Rewritten { file, was, now } in rewritten {
            changes.write(file, Some(was), now)?;
        }
        manifest.write(copied, &mut changes)
    };
    match write() {
        Ok(()) => Ok(Added { files: changes.into_files(), untouched }),
        Err(why) => {
            let undone = changes.undo();
            remove_empty(&folder);
            match (why, undone) {
                (CopyError::Change(why), Err(undo)) => {
                    Err(CopyError::HalfAdded { why: why.into(), undo: undo.into() })
                }
                (why, _) => Err(why),
            }
        }
    }
}

/// Removes a folder and those in it while they hold no file.
fn remove_empty(folder: &Path) {
    for entry in fs::read_dir(folder).into_iter().flatten().flatten() {
        if entry.file_type().is_ok_and(|kind| kind.is_dir()) {
            remove_empty(&entry.path());
        }
    }
    // One with a file in it is not aqt-rig's to remove.
    let _ = fs::remove_dir(folder);
}

/// What the code of a repo becomes once it imports a copy.
struct Imports {
    rewritten: Vec<Rewritten>,
    untouched: Vec<String>,
}

struct Rewritten {
    file: String,
    was: Vec<u8>,
    now: Vec<u8>,
}

fn point_imports(repo: &Path, name: &str, files: &Files) -> Result<Imports, CopyError> {
    let module = format!("aqt-rig/{name}");
    let mut found = Imports { rewritten: Vec::new(), untouched: Vec::new() };
    let mut listed = editor::files(repo).map_err(CopyError::List)?;
    listed.sort_unstable();
    let is_code = |file: &String| {
        let ending = file.rsplit('/').next().and_then(|name| name.rsplit_once('.'));
        ending.is_some_and(|(_, ending)| ["ts", "mts", "js", "mjs"].contains(&ending))
    };
    for file in listed.into_iter().filter(is_code) {
        let was = fs::read(repo.join(&file))
            .map_err(|source| CopyError::File { file: file.clone(), source })?;
        let source = String::from_utf8_lossy(&was);
        if !source.contains(&module) {
            continue;
        }
        let mut now = source.clone().into_owned();
        for import in specifiers(&file, &source).map_err(CopyError::Code)?.into_iter().rev() {
            let target = import.module.strip_prefix(&module).and_then(|rest| file_of(rest, files));
            if let Some(target) = target {
                let target = relative(&file, &format!("{FOLDER}/{name}/{target}"));
                now.replace_range(import.text, &target);
            }
        }
        let named = now.split('\n').enumerate().filter(|(_, line)| line.contains(&module));
        found.untouched.extend(named.map(|(at, _)| format!("{file}:{}", at + 1)));
        if now == source {
            continue;
        }
        if let Some(link) = link_on_the_way(repo, &file) {
            return Err(CopyError::Through { file, module, link });
        }
        if matches!(source, std::borrow::Cow::Owned(_)) {
            return Err(CopyError::Code(format!("{file}: it is not UTF-8")));
        }
        found.rewritten.push(Rewritten { file, was, now: now.into_bytes() });
    }
    Ok(found)
}

/// The file of a module that `rest`, what an import has behind the name of the module, leads to.
fn file_of(rest: &str, files: &Files) -> Option<String> {
    if rest.is_empty() {
        return Some("index.ts".into());
    }
    let path = rest.strip_prefix('/')?;
    let found = [path.into(), format!("{path}.ts"), format!("{path}/index.ts")];
    found.into_iter().find(|path| files.contains_key(path))
}

/// The import path from one file of the repo to another.
fn relative(from: &str, to: &str) -> String {
    let (from, to): (Vec<_>, Vec<_>) = (from.split('/').collect(), to.split('/').collect());
    let above = from.len() - 1;
    let shared = from.iter().take(above).zip(&to).take_while(|(a, b)| a == b).count();
    let up = if above == shared { "./".into() } else { "../".repeat(above - shared) };
    up + &to.iter().skip(shared).copied().collect::<Vec<_>>().join("/")
}

/// Replaces the files of a copy that nobody edited with those that ship, and gives the files it wrote
/// or removed.
pub fn update(repo: &Path, name: &str, release: &str) -> Result<Vec<String>, CopyError> {
    let manifest = Manifest::read(repo)?;
    if let Some(link) = link_on_the_way(repo, MANIFEST) {
        return Err(CopyError::Linked { link, command: "update" });
    }
    let copied = manifest.find(name).ok_or_else(|| ManifestError::Unlisted(name.into()))?.clone();
    let files = shipped(name).ok_or_else(|| CopyError::NoModule(name.into()))?;
    let own = read_copy(repo, &copied.path).ok().filter(|own| hash(own) == copied.hash);
    let mut own = own.ok_or_else(|| CopyError::Edited(copied.path.clone()))?;
    let updated = Copied {
        version: release.into(),
        requires: about(name).unwrap_or_default().requires,
        hash: hash(&files),
        ..copied
    };
    let mut changes = Changes::new(repo);
    for (file, data) in files {
        let was = own.remove(&file);
        if was.as_ref().is_none_or(|was| with_lf(was) != data) {
            changes.write(format!("{}/{file}", updated.path), was, data)?;
        }
    }
    for (file, was) in own {
        changes.remove(format!("{}/{file}", updated.path), was)?;
    }
    manifest.write(updated, &mut changes)?;
    Ok(changes.into_files())
}

/// How a copy differs from the module that ships, as a unified diff.
pub fn difference(repo: &Path, copy: &Copy) -> io::Result<String> {
    let own = match read_copy(repo, &copy.path) {
        Ok(own) => own,
        // A copy that is gone, or that a link leads to, differs in every file.
        Err(error)
            if matches!(error.kind(), io::ErrorKind::NotFound | io::ErrorKind::NotADirectory) =>
        {
            Files::new()
        }
        Err(error) => return Err(error),
    };
    let shipped = shipped(&copy.name).unwrap_or_default();
    let names: BTreeSet<_> = own.keys().chain(shipped.keys()).collect();
    let mut diff = String::new();
    for name in names {
        let (from, to) = (format!("{}/{name}", copy.path), format!("aqt-rig/{}/{name}", copy.name));
        let text = |files: &Files| {
            let data = files.get(name).map(|data| with_lf(data)).unwrap_or_default();
            String::from_utf8_lossy(&data).into_owned()
        };
        let (mine, theirs) = (text(&own), text(&shipped));
        diff += &match (own.contains_key(name), shipped.contains_key(name)) {
            // A diff says nothing of an empty file that is only on one side.
            (true, false) if mine.is_empty() => format!("--- {from}\n+++ /dev/null\n"),
            (false, true) if theirs.is_empty() => format!("--- /dev/null\n+++ {to}\n"),
            (true | false, true | false) => {
                let diff = TextDiff::from_lines(&mine, &theirs);
                diff.unified_diff().header(&from, &to).to_string()
            }
        };
    }
    Ok(diff)
}

/// The files of a module that ships, by slash path below its folder.
pub fn shipped(name: &str) -> Option<Files> {
    // A folder is also found by `git/` or `./git`, which is no name.
    library().iter().find(|module| module.name == name)?;
    // The example works as a checkout, so its module is the copy that ships.
    let folder = MODULES.get_dir(name).or_else(|| EXAMPLE.get_dir(format!("{FOLDER}/{name}")))?;
    let mut files = Files::new();
    collect(folder, folder.path(), &mut files);
    if name == "argus" {
        // A release has the pins of the worker's programs here.
        let missing = || b"export const release = \"path\";\n".to_vec();
        files.entry("release.ts".into()).or_insert_with(missing);
    }
    Some(files)
}

fn collect(folder: &Dir<'_>, root: &Path, files: &mut Files) {
    for file in folder.files() {
        let path = file.path().strip_prefix(root).unwrap_or(file.path());
        files.insert(path.to_string_lossy().replace('\\', "/"), file.contents().into());
    }
    folder.dirs().for_each(|folder| collect(folder, root, files));
}

/// The files of a copy. One that lies behind a link, or outside the repo, is no folder.
fn read_copy(repo: &Path, path: &str) -> io::Result<Files> {
    let mut folder = repo.to_path_buf();
    for part in path.split('/') {
        folder.push(part);
        if matches!(part, "" | "." | "..") || !folder.symlink_metadata()?.is_dir() {
            return Err(io::ErrorKind::NotADirectory.into());
        }
    }
    let mut files = Files::new();
    read(&folder, "", &mut files)?;
    Ok(files)
}

fn read(folder: &Path, name: &str, files: &mut Files) -> io::Result<()> {
    for entry in fs::read_dir(folder)? {
        let entry = entry?;
        let own = entry.file_name().to_string_lossy().into_owned();
        let path = if name.is_empty() { own } else { format!("{name}/{own}") };
        let kind = entry.file_type()?;
        if kind.is_dir() {
            read(&entry.path(), &path, files)?;
        } else if kind.is_file() {
            files.insert(path, fs::read(entry.path())?);
        } else {
            // A link makes the copy an edited one.
            files.insert(path, b"\0not a regular file".into());
        }
    }
    Ok(())
}

/// The hash the manifest keeps: each file in the order of its path, as the path, its length and its
/// content, with a zero byte after the first two and CRLF read as LF.
pub fn hash(files: &Files) -> String {
    let mut sum = Sha256::new();
    for (name, data) in files {
        let text = with_lf(data);
        sum.update(format!("{name}\0{}\0", text.len()));
        sum.update(text);
    }
    sum.finalize().iter().fold(String::new(), |mut hex, byte| {
        let _ = write!(hex, "{byte:02x}");
        hex
    })
}

/// The content as git stores it, since a checkout can hold CRLF.
fn with_lf(data: &[u8]) -> Vec<u8> {
    let ends_crlf = |at: usize| data.get(at) == Some(&b'\r') && data.get(at + 1) == Some(&b'\n');
    data.iter().enumerate().filter(|(at, _)| !ends_crlf(*at)).map(|(_, &byte)| byte).collect()
}

#[cfg(test)]
mod tests {
    #![allow(clippy::unwrap_used)]

    use std::fs;

    use super::{CopyError, Standing, add, standing, update};

    #[cfg(unix)]
    #[test]
    fn an_add_that_fails_partway_leaves_the_repo_as_it_was() {
        use std::os::unix::fs::PermissionsExt;
        let repo = tempfile::tempdir().unwrap();
        let modules = repo.path().join("modules");
        fs::create_dir(&modules).unwrap();
        let code = "import { gitIdentities } from \"aqt-rig/git\";\n";
        fs::write(modules.join("git.ts"), code).unwrap();
        // The copy is written first, and then no file in this folder can be replaced.
        fs::set_permissions(&modules, fs::Permissions::from_mode(0o500)).unwrap();
        let added = add(repo.path(), "git", "1.0.0");
        fs::set_permissions(&modules, fs::Permissions::from_mode(0o700)).unwrap();
        assert!(matches!(added, Err(CopyError::Change(_))), "{added:?}");
        assert_eq!(fs::read_to_string(modules.join("git.ts")).unwrap(), code);
        assert_eq!(fs::read_dir(repo.path().join("lib")).unwrap().count(), 0);
    }

    #[test]
    fn an_update_leaves_a_copy_that_was_edited_since_someone_looked() {
        let repo = tempfile::tempdir().unwrap();
        add(repo.path(), "git", "1.0.0").unwrap();
        let state = || standing(repo.path(), "1.1.0").unwrap().remove(0).state;
        assert_eq!(state(), Standing::Current);
        let index = repo.path().join("lib/git/index.ts");
        fs::write(&index, "mine").unwrap();
        assert!(matches!(update(repo.path(), "git", "1.1.0"), Err(CopyError::Edited(_))));
        assert_eq!(fs::read_to_string(index).unwrap(), "mine");
        assert_eq!(state(), Standing::Edited);
    }
}
