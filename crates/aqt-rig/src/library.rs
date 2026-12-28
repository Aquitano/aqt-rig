//! The modules aqt-rig ships, which a repo copies into its `lib`. A copy is the repo's: only one that
//! is still as it was copied is ever replaced.

use std::collections::{BTreeMap, BTreeSet};
use std::fmt::{self, Display, Formatter};
use std::fs;
use std::io::{self, ErrorKind};
use std::path::{Path, PathBuf};
use std::time::SystemTime;

use include_dir::{Dir, include_dir};
use rig_native::atomic::{
    ChangeError, TEMPORARY, Whose, make_folder, rename_new, sweep, write_private,
};
use rig_native::links::link_on_the_way;
use rig_native::{hex, if_there, unless_missing};
use rig_script::specifiers;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use similar::TextDiff;

use crate::editor;
use crate::example::EXAMPLE;
use crate::repo_files::{Change, Changes};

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
    HalfAdded { why: Box<Self>, undo: Box<ChangeError> },
    #[error("{why}\nthe copy is now at {}: {source}", old.display())]
    Aside { why: Box<Self>, old: PathBuf, source: io::Error },
    #[error(
        "an update that was cut off left your copy at {0}: it is not the copy {MANIFEST} lists; move what you need out of it and remove it"
    )]
    LeftAside(String),
    #[error(
        "an update that was cut off left your copy at {old}, and {path} holds something else now; move what you need out of one of them and remove it"
    )]
    Both { old: String, path: String },
    #[error(
        "{0} is not what an add or an update of aqt-rig leaves there when it is cut off; move what you need out of it and remove it"
    )]
    NotLeft(String),
}

/// What a copy of a module changed in the repo.
#[derive(Debug, Serialize)]
pub struct Added {
    pub module: String,
    /// Every file it wrote or changed.
    pub files: Vec<String>,
    /// The places that still name the module otherwise than in an import with a plain string.
    #[serde(skip_serializing_if = "Vec::is_empty")]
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
        let Some(data) = if_there(fs::read(repo.join(MANIFEST)))? else {
            return Ok(Self { data: None, modules: Vec::new() });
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
        let change = Change { file: MANIFEST.into(), was: data, now: text.into_bytes() };
        Ok(changes.write(change)?)
    }
}

/// How each copy of the repo stands to what this aqt-rig, whose release is `release`, ships.
pub fn standing(repo: &Path, release: &str) -> Result<Vec<Copy>, ManifestError> {
    let stands = |copied: Copied| {
        let shipped = shipped(&copied.name);
        let state = shipped.as_ref().map_or(Standing::Unknown, |shipped| {
            let is_edited = !read_copy(repo, &copied.path)
                .is_ok_and(|own| is_as_copied(&own, &copied, Some(shipped)));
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
    let copied = Copied {
        name: name.into(),
        path: into.clone(),
        version: release.into(),
        requires: about(name).unwrap_or_default().requires,
        hash: hash(&files),
    };
    let mut changes = Changes::new(repo);
    // The copy goes in last: only its folder keeps the next add from starting over after this one was
    // cut off.
    let write = || {
        for change in rewritten {
            changes.write(change)?;
        }
        manifest.write(copied, &mut changes)?;
        place_copy(repo, &into, None, &files)
    };
    match write() {
        Ok(()) => {
            let copied = files.keys().map(|file| format!("{into}/{file}"));
            let files = copied.chain(changes.into_files()).collect();
            Ok(Added { module: name.into(), files, untouched })
        }
        Err(why) => Err(match changes.undo() {
            Ok(()) => why,
            Err(undo) => CopyError::HalfAdded { why: why.into(), undo: undo.into() },
        }),
    }
}

/// Puts a folder with `files` at `into`, in place of the one there that holds `was`, or where nothing is.
/// A folder that appeared or changed meanwhile stays. The new one is whole before it takes the place, so
/// a run that is cut off leaves the old copy or the new one, or the old one beside its place, where
/// [`finish_cut_off`] finds it.
fn place_copy(
    repo: &Path,
    into: &str,
    was: Option<&Files>,
    files: &Files,
) -> Result<(), CopyError> {
    let (at, staged, old) = (repo.join(into), beside(repo, into, NEW), beside(repo, into, OLD));
    let failed = |source| CopyError::File { file: into.into(), source };
    let place = || {
        for (file, data) in files {
            let path = staged.join(file);
            make_folder(path.parent().unwrap_or(&staged)).map_err(failed)?;
            write_private(&path, data).map_err(failed)?;
        }
        let Some(was) = was else {
            return rename_new(&staged, &at).map_err(|source| {
                if source.kind() == ErrorKind::AlreadyExists {
                    CopyError::There(into.trim_start_matches("lib/").into())
                } else {
                    failed(source)
                }
            });
        };
        fs::rename(&at, &old).map_err(failed)?;
        let swapped = match files_in(&old) {
            Ok(now) if hash(&now) == hash(was) => rename_new(&staged, &at).map_err(failed),
            Ok(_) => Err(CopyError::Edited(into.into())),
            Err(source) => Err(failed(source)),
        };
        swapped.map_err(|why| match rename_new(&old, &at) {
            Ok(()) => why,
            Err(source) => CopyError::Aside { why: why.into(), old: old.clone(), source },
        })
    };
    clear_staged(repo, into, None, files)?;
    if let Err(why) = place() {
        remove_folder(&staged).map_err(failed)?;
        return Err(why);
    }
    if was.is_some() { discard(&old, &staged).map_err(failed) } else { Ok(()) }
}

/// Puts right what an add or an update that was cut off left beside the copies, before the next one looks
/// at them: an old copy goes back when none is in its place, and goes when both are as they were copied.
/// What may be someone's own stops it and stays. The caller keeps every
/// other add and update out.
pub fn finish_cut_off(repo: &Path) -> Result<(), CopyError> {
    // Behind a link, what looks like a leftover is of someone else.
    if let Ok(folder) = folder_of_copy(repo, FOLDER)
        && let Some(error) = sweep(&folder, Whose::Owners, SystemTime::now()).pop()
    {
        return Err(error.into());
    }
    for copied in Manifest::read(repo)?.modules {
        let path = &copied.path;
        let is_inside = path.split('/').all(|part| is_one_folder(part, cfg!(windows)));
        let is_reached =
            path.rsplit_once('/').is_none_or(|(folder, _)| folder_of_copy(repo, folder).is_ok());
        if !is_inside || !is_reached || link_on_the_way(repo, path).is_some() {
            continue;
        }
        let (staged, old) = (beside(repo, path, NEW), beside(repo, path, OLD));
        let failed = |source| CopyError::File { file: path.clone(), source };
        let kept = |source| CopyError::File { file: sibling(path, NEW), source };
        let ships = shipped(&copied.name);
        clear_staged(repo, path, Some(&copied.hash), ships.as_ref().unwrap_or(&Files::new()))?;
        match if_there(old.symlink_metadata()).map_err(failed)? {
            None => continue,
            Some(info) if !info.is_dir() => return Err(CopyError::NotLeft(sibling(path, OLD))),
            Some(_) => {}
        }
        let at = repo.join(path);
        if at.symlink_metadata().is_err_and(|error| error.kind() == ErrorKind::NotFound) {
            rename_new(&old, &at).map_err(failed)?;
        } else if files_in(&old).is_ok_and(|files| hash(&files) == copied.hash) {
            let own = read_copy(repo, path);
            if !own.is_ok_and(|own| is_as_copied(&own, &copied, ships.as_ref())) {
                return Err(CopyError::Both { old: sibling(path, OLD), path: path.clone() });
            }
            discard(&old, &staged).map_err(kept)?;
        } else {
            return Err(CopyError::LeftAside(sibling(path, OLD)));
        }
    }
    Ok(())
}

/// Removes the folder a new copy is written in, or an old one is removed in, once every file in it is
/// known: it is the copy of that hash, or part of the module that ships.
fn clear_staged(
    repo: &Path,
    into: &str,
    copied: Option<&str>,
    shipped: &Files,
) -> Result<(), CopyError> {
    let staged = beside(repo, into, NEW);
    let is_folder = match if_there(staged.symlink_metadata()) {
        Ok(None) => return Ok(()),
        Ok(Some(info)) => info.is_dir(),
        Err(_) => false,
    };
    let is_known = |(file, data): (&String, &Vec<u8>)| {
        shipped.get(file).is_some_and(|text| with_lf(data) == *text)
            || is_start_of(file, data, shipped)
    };
    let is_left = is_folder
        && files_in(&staged).is_ok_and(|files| {
            copied.is_some_and(|copied| hash(&files) == copied) || files.iter().all(is_known)
        });
    if !is_left {
        return Err(CopyError::NotLeft(sibling(into, NEW)));
    }
    remove_folder(&staged).map_err(|source| CopyError::File { file: sibling(into, NEW), source })
}

/// Whether a file has the name of a temporary one, in this program or in Go, and holds a file of the
/// module, or its start.
fn is_start_of(file: &str, data: &[u8], shipped: &Files) -> bool {
    let name = file.rsplit('/').next().unwrap_or(file);
    let is_go = name.strip_prefix('.').and_then(|name| name.rsplit_once('.')).is_some_and(
        |(name, random)| {
            let is_random = |byte| matches!(byte, b'A'..=b'Z' | b'2'..=b'7');
            !name.is_empty() && random.len() == 26 && random.bytes().all(is_random)
        },
    );
    (is_go || name.len() > TEMPORARY.len() && name.starts_with(TEMPORARY))
        && shipped.values().any(|text| text.starts_with(data))
}

/// Removes an old copy under the name of a staged one, so the next run does not take what a removal that
/// is cut off leaves for the copy to put back.
fn discard(old: &Path, staged: &Path) -> io::Result<()> {
    rename_new(old, staged)?;
    remove_folder(staged)
}

const NEW: &str = "new";
const OLD: &str = "old";

/// Where a copy is on its way in or out. The Go program uses the same names.
fn beside(repo: &Path, into: &str, what: &str) -> PathBuf {
    repo.join(sibling(into, what))
}

fn sibling(into: &str, what: &str) -> String {
    let (folder, name) = into.rfind('/').map_or(("", into), |slash| into.split_at(slash + 1));
    format!("{folder}.{name}.aqt-rig-{what}")
}

fn remove_folder(path: &Path) -> io::Result<()> {
    if_there(fs::remove_dir_all(path)).map(drop)
}

/// What the code of a repo becomes once it imports a copy.
struct Imports {
    rewritten: Vec<Change>,
    untouched: Vec<String>,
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
        found.rewritten.push(Change { file, was: Some(was), now: now.into_bytes() });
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
    let own = read_copy(repo, &copied.path).ok();
    let own = own.filter(|own| is_as_copied(own, &copied, Some(&files)));
    let own = own.ok_or_else(|| CopyError::Edited(copied.path.clone()))?;
    let updated = Copied {
        version: release.into(),
        requires: about(name).unwrap_or_default().requires,
        hash: hash(&files),
        ..copied
    };
    let into = updated.path.clone();
    let differs = |(file, data): &(&String, &Vec<u8>)| {
        own.get(*file).is_none_or(|was| with_lf(was) != **data)
    };
    let written = files.iter().filter(differs).map(|(file, _)| file);
    let removed = own.keys().filter(|file| !files.contains_key(*file));
    let mut changed: Vec<_> = written.chain(removed).map(|file| format!("{into}/{file}")).collect();
    if !changed.is_empty() {
        place_copy(repo, &into, Some(&own), &files)?;
    }
    let mut changes = Changes::new(repo);
    manifest.write(updated, &mut changes)?;
    changed.extend(changes.into_files());
    Ok(changed)
}

/// Whether nobody edited a copy. One of the module that ships is not edited either, whatever the
/// manifest says: an update that was cut off leaves it before it writes the manifest.
fn is_as_copied(own: &Files, copied: &Copied, shipped: Option<&Files>) -> bool {
    let own = hash(own);
    own == copied.hash || shipped.is_some_and(|shipped| hash(shipped) == own)
}

/// How a copy differs from the module that ships, as a unified diff.
pub fn difference(repo: &Path, copy: &Copy) -> io::Result<String> {
    // A copy that is gone, or that a link leads to, differs in every file.
    let own = unless_missing(read_copy(repo, &copy.path))?.unwrap_or_default();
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
        // A checkout used by an earlier release may still contain its generated worker pins.
        let pins =
            option_env!("AQT_RIG_ARGUS_PINS").unwrap_or("export const release = \"path\";\n");
        files.insert("release.ts".into(), pins.as_bytes().to_vec());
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

/// The files of a copy.
fn read_copy(repo: &Path, path: &str) -> io::Result<Files> {
    files_in(&folder_of_copy(repo, path)?)
}

/// Whether a part of a slash path names one folder, and not the way to another. Windows also reads a
/// drive, a stream and a backslash in it, and leaves out a dot or a space at its end.
fn is_one_folder(part: &str, on_windows: bool) -> bool {
    !matches!(part, "" | "." | "..")
        && !(on_windows && (part.contains(['\\', ':']) || part.ends_with(['.', ' '])))
}

/// A folder of the repo. One that lies behind a link, or outside the repo, is none.
fn folder_of_copy(repo: &Path, path: &str) -> io::Result<PathBuf> {
    let mut folder = repo.to_path_buf();
    for part in path.split('/') {
        folder.push(part);
        if !is_one_folder(part, cfg!(windows)) || !folder.symlink_metadata()?.is_dir() {
            return Err(ErrorKind::NotADirectory.into());
        }
    }
    Ok(folder)
}

pub(crate) fn files_in(folder: &Path) -> io::Result<Files> {
    let mut files = Files::new();
    read(folder, "", &mut files)?;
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
    hex(&sum.finalize())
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

    use super::{
        Copied, CopyError, Standing, add, finish_cut_off, is_one_folder, standing, update,
    };

    #[cfg(unix)]
    #[test]
    fn an_add_that_fails_partway_leaves_the_repo_as_it_was() {
        use std::os::unix::fs::PermissionsExt;
        let repo = tempfile::tempdir().unwrap();
        let modules = repo.path().join("modules");
        fs::create_dir(&modules).unwrap();
        let code = "import { gitIdentities } from \"aqt-rig/git\";\n";
        fs::write(modules.join("git.ts"), code).unwrap();
        // No file in this folder can be replaced.
        fs::set_permissions(&modules, fs::Permissions::from_mode(0o500)).unwrap();
        let added = add(repo.path(), "git", "1.0.0");
        fs::set_permissions(&modules, fs::Permissions::from_mode(0o700)).unwrap();
        assert!(matches!(added, Err(CopyError::Change(_))), "{added:?}");
        assert_eq!(fs::read_to_string(modules.join("git.ts")).unwrap(), code);
        assert!(!repo.path().join("lib").exists());
    }

    /// Only Windows reads the last two as ways out of the repo, and finds the folders there.
    #[test]
    fn nothing_outside_the_repo_is_put_right() {
        let folder = tempfile::tempdir().unwrap();
        let (repo, outside) = (folder.path().join("repo"), folder.path().join("outside"));
        fs::create_dir_all(repo.join("lib")).unwrap();
        let old = outside.join(".git.aqt-rig-old");
        fs::create_dir_all(&old).unwrap();
        fs::write(old.join("mine.ts"), "mine").unwrap();
        let absolute = format!("{}/git", outside.display());
        for path in [
            "../outside/git",
            "lib/../../outside/git",
            &absolute,
            r"..\outside/git",
            r"lib\..\..\outside/git",
        ] {
            let copied = Copied { name: "git".into(), path: path.into(), ..Copied::default() };
            let manifest = serde_json::json!({ "modules": [copied] }).to_string();
            fs::write(repo.join("lib/modules.json"), manifest).unwrap();
            finish_cut_off(&repo).unwrap();
            assert!(old.join("mine.ts").exists() && !outside.join("git").exists(), "{path}");
        }
    }

    #[test]
    fn a_part_of_a_path_is_one_folder_below_the_one_before_it() {
        for part in ["lib", "argus", ".hidden", "with space"] {
            assert!(is_one_folder(part, true) && is_one_folder(part, false), "{part}");
        }
        for part in ["", ".", ".."] {
            assert!(!is_one_folder(part, true) && !is_one_folder(part, false), "{part}");
        }
        for part in ["C:", "C:argus", r"..\argus", r"\\host", r"lib\argus", ".. ", "argus."] {
            assert!(!is_one_folder(part, true) && is_one_folder(part, false), "{part}");
        }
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
