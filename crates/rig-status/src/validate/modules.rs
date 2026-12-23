//! What is wrong with the copies of library modules in a repo, and with its extensions.

use std::fs;
use std::io::{self, ErrorKind};
use std::path::Path;

use rig_config::{Pin, Release};
use serde::Deserialize;

use super::Problem;

/// Lists the modules of the library a repo copied.
const MANIFEST: &str = "lib/modules.json";
const EXTENSIONS: &str = "extensions";

#[derive(Deserialize)]
struct Manifest {
    modules: Option<Vec<Copied>>,
}

#[derive(Deserialize)]
#[serde(default)]
#[derive(Default)]
struct Copied {
    name: String,
    /// The folder of the copy, as a slash path in the repo.
    path: String,
    /// The lowest release it needs.
    requires: String,
}

/// Lists each copy that is not where the manifest says, or that needs a release the pin of the repo
/// does not reach.
pub fn copies(repo: &Path, pin: Option<&Pin>) -> Vec<Problem> {
    let whole = |message: String| vec![Problem::new(MANIFEST, 0, message)];
    let data = match fs::read_to_string(repo.join(MANIFEST)) {
        Ok(data) => data,
        Err(error) if error.kind() == ErrorKind::NotFound => return Vec::new(),
        Err(error) => return whole(format!("cannot be read: {error}")),
    };
    let modules = match serde_json::from_str::<Manifest>(&data) {
        Ok(Manifest { modules: Some(modules) }) => modules,
        Ok(Manifest { modules: None }) => return whole("has no list of modules".into()),
        Err(error) => return whole(format!("does not parse: {error}")),
    };
    for (at, module) in modules.iter().enumerate() {
        if modules.iter().take(at).any(|before| before.name == module.name) {
            return whole(format!("lists the module {} twice", module.name));
        }
    }
    let wrong = modules.iter().flat_map(|module| {
        let name = serde_json::to_string(&module.name).unwrap_or_default();
        let line = data.find(&format!("\"name\": {name}")).map_or(0, |at| {
            let before = data.get(..at).unwrap_or_default();
            u32::try_from(before.matches('\n').count() + 1).unwrap_or(u32::MAX)
        });
        let messages = module.wrong(repo, pin);
        messages.into_iter().map(move |message| {
            Problem::new(MANIFEST, line, format!("module {}: {message}", module.name))
        })
    });
    wrong.collect()
}

impl Copied {
    fn wrong(&self, repo: &Path, pin: Option<&Pin>) -> Vec<String> {
        let Self { name, path, requires } = self;
        if path.split('/').any(|part| matches!(part, "" | "." | "..")) {
            return vec![format!("path {path:?} is no folder of the repo")];
        }
        if let Some(link) = link_on_the_way(repo, path) {
            return vec![format!(
                "{path} is behind the link {link}, and aqt-rig reads a copy only from folders of the repo"
            )];
        }
        let mut wrong = Vec::new();
        if !repo.join(path).is_dir() {
            let usual = format!("lib/{name}");
            wrong.push(if usual != *path && repo.join(&usual).symlink_metadata().is_ok() {
                format!("{path} is missing; put the copy back there, or set its path to {usual} if that is the copy")
            } else {
                format!("{path} is missing; aqt-rig module add {name} copies it again")
            });
        }
        let Some(needs) = Release::new(requires) else {
            wrong.push(format!("requires {requires:?} is not one release, such as 0.6.1"));
            return wrong;
        };
        if let Some(lowest) =
            pin.and_then(Pin::release).filter(|lowest| lowest.is_older_than(&needs))
        {
            wrong.push(format!("needs aqt-rig {needs} or later, and rig.yaml lets {lowest} apply the repo; pin {needs} or a later release, as aqt-rig pin --min {needs} does"));
        }
        wrong
    }
}

/// The first part of `path` that is neither a folder nor a file of its own.
fn link_on_the_way(repo: &Path, path: &str) -> Option<String> {
    let ends = path.match_indices('/').map(|(at, _)| at).chain([path.len()]);
    for prefix in ends.filter_map(|end| path.get(..end)) {
        let info = repo.join(prefix).symlink_metadata().ok()?;
        if !info.is_dir() && !info.is_file() {
            return Some(prefix.into());
        }
    }
    None
}

/// Lists each file of an extension that imports `aqt-rig` by its bare name. tsc finds that name
/// through the paths of tsconfig.json, and Node, which runs an extension, does not. A folder that is a
/// link out of the repo is not read.
pub fn extensions(repo: &Path) -> io::Result<Vec<Problem>> {
    let mut found = Vec::new();
    let folder = repo.join(EXTENSIONS);
    if folder.is_symlink() {
        let leaves = match folder.canonicalize() {
            Ok(real) => !real.starts_with(repo.canonicalize()?),
            Err(error) if error.kind() == ErrorKind::NotFound => false,
            Err(error) => return Err(error),
        };
        if leaves || fs::read_link(&folder)?.is_absolute() {
            return Err(io::Error::other("extensions is a link that leaves the repo"));
        }
    }
    walk(&folder, EXTENSIONS, &mut found)?;
    Ok(found)
}

fn walk(folder: &Path, name: &str, found: &mut Vec<Problem>) -> io::Result<()> {
    let entries = match fs::read_dir(folder) {
        Err(error) if error.kind() == ErrorKind::NotFound && name == EXTENSIONS => return Ok(()),
        // A file called extensions holds no extension.
        Err(error) if error.kind() == ErrorKind::NotADirectory => return Ok(()),
        entries => entries?,
    };
    for entry in entries {
        let entry = entry?;
        let own = entry.file_name().to_string_lossy().into_owned();
        let path = format!("{name}/{own}");
        let kind = entry.file_type()?;
        if kind.is_dir() {
            if ![".git", ".rig", "node_modules"].contains(&&*own) {
                walk(&entry.path(), &path, found)?;
            }
            continue;
        }
        let is_code = [".ts", ".mts", ".js", ".mjs"].iter().any(|ending| own.ends_with(ending));
        // Node never loads a declaration file.
        let is_declaration = own.ends_with(".d.ts") || own.ends_with(".d.mts");
        if !kind.is_file() || !is_code || is_declaration {
            continue;
        }
        let source = fs::read(entry.path())?;
        let source = String::from_utf8_lossy(&source);
        if let Some(line) = rig_script::importing_line(&path, &source, "aqt-rig") {
            let helper = format!("{}.rig/aqt-rig.ts", "../".repeat(path.matches('/').count()));
            found.push(Problem::new(path, line, format!("imports \"aqt-rig\", which tsc finds through the paths of tsconfig.json and Node does not, so the extension fails on every run; import \"{helper}\" instead")));
        }
    }
    Ok(())
}
