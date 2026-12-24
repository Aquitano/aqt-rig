//! Writes `.rig/aqt-rig.ts` for an editor and tsc: the helpers of aqt-rig with the types of what the
//! repo holds. Nothing here is read when `rig.ts` runs.

use std::collections::{BTreeMap, BTreeSet};
use std::ffi::OsStr;
use std::fs;
use std::io::{self, ErrorKind};
use std::path::{Path, PathBuf};
use std::time::{SystemTime, UNIX_EPOCH};

use rig_config::{RIG_FILE, Tree};
use rig_native::atomic::stage;
use rig_native::links;
use rig_sync::{Git, SKILL_FILE, may_have_history};
use rig_tools::{CodegenError, Place, SCHEMA, TSCONFIG, Tools};
use serde::{Deserialize, Serialize};
use serde_json::json;

use crate::repo_files::{link_on_the_way, make_folder};

const HELPER: &str = include_str!("../../../internal/rigts/helper.ts");
const STATUS: &str = include_str!("../../../internal/rigts/status.ts");
const PLAN: &str = include_str!("../../../internal/rigts/plan.ts");
/// The types of a repo whose tsconfig.json has tsc ask aqt-rig for them.
const LIVE: &str = include_str!("../../../internal/rigts/editor.ts");
const HEADER: &str =
    "// Written by aqt-rig for an editor and tsc from aqt-rig's own helpers and .env.schema. Do not
// edit or commit it: rig.ts runs with the helpers built into aqt-rig.

";

pub const FOLDER: &str = ".rig";
const HELPER_FILE: &str = ".rig/aqt-rig.ts";
pub const TYPES_FILE: &str = "varlock-types.ts";
/// The folder with the schema that asks Varlock for types. A plain `varlock load` never reads it.
const TYPES_FOLDER: &str = ".rig/varlock";
const MAPPER: &str = "./.rig/mapper";
/// Makes this program answer tsc.
pub const MAPPER_ARGUMENT: &str = "__map-rig-data";
const MAPPER_MANIFEST: &str = ".rig/mapper/package.json";
/// Stands for the types of the repo. A change to it makes tsc ask for them again.
pub const MAPPER_INDEX: &str = ".rig/mapper/repo.aqt";

/// Folders whose files no link names.
pub const SKIPPED: [&str; 3] = [".git", FOLDER, "node_modules"];
/// How many paths an editor can offer without getting slow.
const MOST_SOURCES: usize = 1000;
/// How deep the paths go when there are more files than that.
const DEEPEST: usize = 3;

#[derive(Debug, thiserror::Error)]
pub enum EditorError {
    #[error("{folder} leads outside the repo, to {}; aqt-rig writes {HELPER_FILE} only inside the repo", to.display())]
    Outside { folder: String, to: PathBuf },
    #[error("cannot write the TypeScript mapper through the link {0}")]
    Linked(String),
    #[error("list the files of the repo: {0}")]
    List(#[source] io::Error),
    #[error("write {file}: {source}")]
    Write { file: String, source: io::Error },
}

/// How the helper types the values that `.env.schema` declares.
enum ValueTypes {
    /// The repo declares none.
    None,
    /// Varlock wrote them.
    Written,
    /// Every name is allowed as text.
    Loose(CodegenError),
}

/// What a refresh wrote, as `validate` has to know it.
#[derive(Default)]
pub struct Written {
    /// Why every value has the type of a text.
    pub untyped: Option<CodegenError>,
    /// The package.json of the content mapper, when the repo uses it.
    pub mapper: Option<Vec<u8>>,
}

/// Brings the files in `.rig` up to date. `mapper` is the program tsc may ask.
pub fn refresh(place: &Place, mapper: &Path) -> Result<Written, EditorError> {
    let repo = &place.repo.path;
    if uses_mapper(repo, &[]) {
        inside(repo, FOLDER)?;
        let files = [MAPPER_MANIFEST, MAPPER_INDEX];
        if let Some(link) = files.iter().find_map(|name| link_on_the_way(repo, name)) {
            return Err(EditorError::Linked(link));
        }
        write(repo, HELPER_FILE, &[HEADER, HELPER, STATUS, PLAN, LIVE].concat())?;
        let manifest = manifest(mapper);
        let index = "// TypeScript asks aqt-rig for the current repo types here.\n";
        for (name, text) in files.into_iter().zip([manifest.as_str(), index]) {
            write(repo, name, text)?;
        }
        return Ok(Written { untyped: None, mapper: Some(manifest.into_bytes()) });
    }
    let (types, text) = std::thread::scope(|threads| {
        let sources =
            threads.spawn(|| files(repo).and_then(|files| repository_types(repo, &files)));
        let types = generate(place);
        (types, sources.join().unwrap_or_else(|panic| std::panic::resume_unwind(panic)))
    });
    inside(repo, FOLDER)?;
    write(repo, HELPER_FILE, &whole(&types, &text.map_err(EditorError::List)?))?;
    let untyped = match types {
        ValueTypes::None | ValueTypes::Written => None,
        ValueTypes::Loose(why) => Some(why),
    };
    Ok(Written { untyped, mapper: None })
}

/// The helper for a folder that declares no value, such as an install of extensions.
pub fn helper_of(folder: &Path) -> Result<String, EditorError> {
    let types = files(folder).and_then(|files| repository_types(folder, &files));
    Ok(whole(&ValueTypes::None, &types.map_err(EditorError::List)?))
}

fn whole(types: &ValueTypes, sources: &str) -> String {
    let values = match types {
        ValueTypes::Written => format!(
            "\nimport type {{ CoercedEnvSchema, PublicCoercedEnvSchema as Public }} from \"./{TYPES_FILE}\";\ntype Env = EnvOf<CoercedEnvSchema, Public>;\n"
        ),
        ValueTypes::Loose(_) => "\n/** Varlock wrote no types for .env.schema, so every name is allowed as public text. */\ntype Env = { readonly [name: string]: OptionalVar<string> };\n".into(),
        ValueTypes::None => "\n/** The repo has no .env.schema, so it declares no value. */\ntype Env = {};\n".into(),
    };
    [HEADER, HELPER, STATUS, PLAN, &values, sources].concat()
}

/// Has Varlock write the types of the values, as it decides their type and sensitivity and whether a
/// machine may leave them unset.
fn generate(place: &Place) -> ValueTypes {
    let repo = &place.repo.path;
    if !repo.join(SCHEMA).exists() {
        return ValueTypes::None;
    }
    let generated = repo.join(FOLDER).join(TYPES_FILE);
    let generate = || -> Result<(), CodegenError> {
        for folder in [FOLDER, TYPES_FOLDER] {
            inside(repo, folder).map_err(io::Error::other)?;
        }
        // Gone first, so a failed run leaves no types of an older schema to read.
        match fs::remove_file(&generated) {
            Err(error) if error.kind() != ErrorKind::NotFound => return Err(error.into()),
            Ok(()) | Err(_) => {}
        }
        generate_in(place, TYPES_FOLDER, &format!("../{TYPES_FILE}")).map(drop)
    };
    match generate() {
        Ok(()) => ValueTypes::Written,
        Err(why) => ValueTypes::Loose(why),
    }
}

/// Has Varlock write the types to `output`, seen from a folder two below the repo that is aqt-rig's own.
pub fn generate_in(place: &Place, folder: &str, output: &str) -> Result<String, CodegenError> {
    let repo = &place.repo.path;
    // A link here leads into a folder of the owner's, whose .env.schema this one would replace.
    if fs::symlink_metadata(repo.join(folder)).is_ok_and(|found| !found.is_dir()) {
        return Err(io::Error::other(format!("{folder} is no folder but a link or a file; remove it, since aqt-rig writes a schema of its own there")).into());
    }
    let schema = format!(
        "# Written by aqt-rig for Varlock. Do not edit or commit it.\n# @import(../../.env.schema)\n# @generateTsTypes(path={output}, auto=false, exposeEnv=local, processEnv=strict, importMetaEnv=strict)\n# ---\n"
    );
    write(repo, &format!("{folder}/{SCHEMA}"), &schema).map_err(io::Error::other)?;
    Tools::new(place).codegen(&format!("{folder}/"))?;
    fs::read_to_string(repo.join(folder).join(output)).map_err(|error| {
        let why = format!("varlock codegen wrote no {output}: {error}");
        io::Error::new(error.kind(), why).into()
    })
}

/// Fails when a folder of the repo is a link that leads out of it.
fn inside(repo: &Path, folder: &str) -> Result<(), EditorError> {
    let failed = |source| EditorError::Write { file: folder.into(), source };
    let root = links::resolve(repo).map_err(failed)?;
    match links::resolve(&repo.join(folder)) {
        Ok(to) if to.starts_with(&root) => Ok(()),
        Ok(to) => Err(EditorError::Outside { folder: folder.into(), to }),
        Err(error) if error.kind() == ErrorKind::NotFound => Ok(()),
        Err(error) => Err(failed(error)),
    }
}

/// Writes a file of the repo when its text differs, through a file beside it that is renamed.
fn write(repo: &Path, name: &str, text: &str) -> Result<(), EditorError> {
    let path = repo.join(name);
    let is_file = path.symlink_metadata().is_ok_and(|found| found.is_file());
    if is_file && fs::read(&path).is_ok_and(|old| old == text.as_bytes()) {
        return Ok(());
    }
    let written = || -> io::Result<()> {
        let folder = path.parent().unwrap_or(repo);
        make_folder(folder)?;
        Ok(stage(&path, text.as_bytes(), 0o600)?.persist(&path)?)
    };
    written().map_err(|source| EditorError::Write { file: name.into(), source })
}

/// Whether the repo has the content mapper as this program writes it, with no link that could replace it.
pub fn has_mapper(repo: &Path, mapper: &Path) -> bool {
    uses_mapper(repo, &[])
        && link_on_the_way(repo, MAPPER_MANIFEST).is_none()
        && fs::read(repo.join(MAPPER_MANIFEST)).is_ok_and(|is| is == manifest(mapper).as_bytes())
}

/// Makes tsc read the types of the repo again.
pub fn touch_index(repo: &Path, mapper: &Path) -> io::Result<()> {
    if !has_mapper(repo, mapper) || link_on_the_way(repo, MAPPER_INDEX).is_some() {
        return Err(ErrorKind::PermissionDenied.into());
    }
    let now = SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_nanos();
    write(repo, MAPPER_INDEX, &format!("// Repo paths changed. {now}\n")).map_err(io::Error::other)
}

/// Whether tsconfig.json names aqt-rig's content mapper and nothing that could start another one. When
/// it lists what the mapper reads, `extensions` have to be among them.
pub fn uses_mapper(repo: &Path, extensions: &[&str]) -> bool {
    #[derive(Deserialize)]
    struct Project {
        extends: Option<serde_json::Value>,
        references: Option<Vec<serde_json::Value>>,
        #[serde(rename = "contentMappers")]
        mappers: Option<Vec<Registration>>,
    }
    #[derive(Deserialize)]
    struct Registration {
        package: String,
        extensions: Option<Vec<String>>,
    }
    let Ok(project) = fs::read(repo.join(TSCONFIG)) else { return false };
    let Ok(Project { extends: None, references, mappers: Some(mappers) }) =
        serde_json::from_slice(&project)
    else {
        return false;
    };
    let reads_all = |listed: &Vec<String>| {
        let mut needed = extensions.iter().chain(&[".aqt"]);
        needed.all(|extension| listed.iter().any(|name| name == extension))
    };
    references.is_none_or(|references| references.is_empty())
        && matches!(&mappers[..], [only] if only.package == MAPPER && only.extensions.as_ref().is_none_or(reads_all))
}

fn manifest(mapper: &Path) -> String {
    json!({
        "name": "aqt-rig-data",
        "typescript": { "contentMapper": {
            "compilerOptions": [],
            "dynamicConfig": true,
            "exec": [mapper.to_string_lossy(), MAPPER_ARGUMENT],
            "extensions": [".toml", ".yaml", ".yml", ".aqt"],
        }},
        "version": "1.0.0",
    })
    .to_string()
}

/// What a link and a folder of skills may name, as a TypeScript type.
#[derive(Default, Serialize)]
struct Repository {
    paths: BTreeSet<String>,
    folders: BTreeSet<String>,
    skills: BTreeMap<String, Vec<String>>,
    limited: bool,
}

pub fn repository_types(repo: &Path, files: &[String]) -> io::Result<String> {
    let depths = [usize::MAX].into_iter().chain((1..=DEEPEST).rev());
    let sources = depths.into_iter().find_map(|depth| Repository::to_depth(files, depth));
    let mut sources = sources.unwrap_or(Repository { limited: true, ..Repository::default() });
    sources.skills = skills(repo, files);
    let literal = serde_json::to_string(&sources)?;
    Ok(format!("\nexport type Repository = {literal};\n"))
}

impl Repository {
    /// The files and folders down to a depth, or `None` when they are too many. A folder at that depth
    /// stands for everything below it.
    fn to_depth(files: &[String], depth: usize) -> Option<Self> {
        let mut found = Self::default();
        for file in files {
            let mut ends = file.match_indices('/').map(|(at, _)| &file[..at]).take(depth);
            let mut folders = 0;
            for folder in &mut ends {
                found.paths.insert(folder.into());
                folders += 1;
                if folders == depth {
                    found.folders.insert(folder.into());
                }
            }
            if folders < depth {
                found.paths.insert(file.clone());
            }
            if found.paths.len() + found.folders.len() > MOST_SOURCES {
                return None;
            }
        }
        Some(found)
    }
}

/// The names a skill can have under each folder that could be a source of skills.
fn skills(repo: &Path, files: &[String]) -> BTreeMap<String, Vec<String>> {
    let mut sources = BTreeSet::new();
    for file in files.iter().filter(|file| file.rsplit('/').next() == Some(SKILL_FILE)) {
        let above = Path::new(file).ancestors().skip(2).take(2);
        let above = above.filter_map(Path::to_str).filter(|folder| !folder.is_empty());
        sources.extend(above.filter(|folder| folder.split('/').all(|name| !name.starts_with('.'))));
    }
    let tree = Tree::on_disk(repo);
    let named = sources.into_iter().filter_map(|folder| {
        let skills = tree.skills(folder).ok()?;
        let names = skills.iter().filter_map(|skill| str::from_utf8(skill.as_bytes()).ok());
        let names: Vec<_> = names.map(str::to_owned).collect();
        (!names.is_empty()).then(|| (folder.to_owned(), names))
    });
    named.collect()
}

/// The files a link may name, as slash paths. In a checkout they are the ones git has or would add,
/// since a file it ignores is on this machine only. A name that is not text has no spelling here.
pub fn files(repo: &Path) -> io::Result<Vec<String>> {
    let listed = ["ls-files", "-z", "--cached", "--others", "--exclude-standard"].map(OsStr::new);
    let is_shown = |file: &&str| {
        !file.is_empty()
            && !file.split('/').any(|part| SKIPPED.contains(&part))
            && repo.join(file).symlink_metadata().is_ok()
    };
    // Outside a checkout, such as in an install of extensions, git lists nothing.
    if may_have_history(repo)
        && let Ok(listed) =
            Git::new(repo.into(), String::new(), None).question(&listed, &[], Vec::new())
    {
        let files = listed.split(|b| *b == 0).filter_map(|file| str::from_utf8(file).ok());
        return Ok(files.filter(is_shown).map(str::to_owned).collect());
    }
    let mut files = Vec::new();
    walk(repo, "", &mut files)?;
    Ok(files)
}

fn walk(folder: &Path, name: &str, files: &mut Vec<String>) -> io::Result<()> {
    for entry in fs::read_dir(folder)? {
        let entry = entry?;
        let Ok(own) = entry.file_name().into_string() else { continue };
        let path = if name.is_empty() { own.clone() } else { format!("{name}/{own}") };
        if !entry.file_type()?.is_dir() {
            files.push(path);
        } else if !SKIPPED.contains(&&*own) {
            walk(&entry.path(), &path, files)?;
        }
    }
    Ok(())
}

/// Whether the repo has settings that load. Without them nothing writes the helper.
pub fn has_settings(repo: &Path) -> bool {
    repo.join(RIG_FILE).is_file() && rig_config::Rig::load(repo).1.is_empty()
}
