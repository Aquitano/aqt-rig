use std::fs;
use std::path::{Path, PathBuf};
use std::sync::LazyLock;

use regex_lite::Regex;
use rig_native::links::{link_on_the_way, same_place};
use rig_tools::{Mapper, SCHEMA, TSCONFIG, Tool, Tools, TypeCheckError};
use serde::Deserialize;

use super::{EditorTypes, Problem};

pub enum Types {
    Checked(Vec<Problem>),
    Unchecked(String),
}

/// Runs tsc over the repo. One that failed without an error of the config is a problem too, so CI
/// never passes a check that did not happen.
pub fn check(tools: &Tools<'_>, editor: &EditorTypes<'_>, are_values_unread: bool) -> Types {
    let unchecked =
        |why: String| Types::Unchecked(format!("the types went unchecked, since {why}"));
    let repo = &tools.place().repo.path;
    if !repo.join(TSCONFIG).is_file() {
        return unchecked(format!("the repo has no {TSCONFIG}"));
    }
    if editor.untyped.is_some() {
        return unchecked(
            "the value types fell back to text, against which a valid value can fail".into(),
        );
    }
    if are_values_unread {
        return unchecked(format!("the mapper needs Varlock to read {SCHEMA}"));
    }
    let failed = |why: String| {
        let message = format!("the types could not be checked: {why}");
        Types::Checked(vec![Problem::new(TSCONFIG, 0, message)])
    };
    match tools.type_check(mapper(repo, editor.mapper)) {
        Ok(checked) => {
            let found = diagnostics(repo, &checked.output);
            if found.is_empty() && checked.code != 0 {
                let first = checked.output.trim().lines().next().map(str::trim).unwrap_or_default();
                return failed(if first.is_empty() {
                    format!("exit status {}", checked.code)
                } else {
                    format!("tsc failed: {first}")
                });
            }
            Types::Checked(found)
        }
        Err(TypeCheckError::NotFound) => {
            let hint = tools.missing_hint(Tool::TypeScript).map(|hint| format!("; {hint}"));
            let why = format!(
                "no tsc {} is on the tool path or in aqt-rig's state folder{}",
                Tool::TypeScript.version(),
                hint.unwrap_or_default()
            );
            unchecked(why)
        }
        Err(error @ (TypeCheckError::Stopped | TypeCheckError::NotRun(_))) => {
            failed(error.to_string())
        }
    }
}

const MAPPER: &str = "./.rig/mapper";
pub const MAPPER_MANIFEST: &str = ".rig/mapper/package.json";

/// tsc may start every mapper the project names or none, so there may be only aqt-rig's own.
fn mapper(repo: &Path, manifest: Option<&[u8]>) -> Mapper {
    let is_own = manifest.is_some_and(|manifest| is_own_mapper(repo, manifest));
    if is_own { Mapper::Own } else { Mapper::Refused }
}

/// Whether the repo has aqt-rig's content mapper alone, in the words aqt-rig wrote it, `manifest`, and
/// not behind a link.
pub fn is_own_mapper(repo: &Path, manifest: &[u8]) -> bool {
    uses_mapper(repo, &[])
        && link_on_the_way(repo, MAPPER_MANIFEST).is_none()
        && fs::read(repo.join(MAPPER_MANIFEST)).is_ok_and(|written| written == manifest)
}

/// Whether tsconfig.json names aqt-rig's content mapper and nothing that could start another one. When
/// it lists what the mapper reads, `extensions` have to be among them.
pub fn uses_mapper(repo: &Path, extensions: &[&str]) -> bool {
    // Two of the same key are an error, since tsc could read the other one.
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

#[expect(clippy::expect_used, reason = "the pattern is constant")]
static DIAGNOSTIC: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"^(?:(.+)\((\d+),\d+\): )?error ((?:TS|RIG)\d+): (.*)$")
        .expect("a constant pattern")
});

/// Reads the errors tsc prints, each with the lines under it that say more. One about the project
/// names no place, and is a problem of tsconfig.json.
fn diagnostics(repo: &Path, output: &str) -> Vec<Problem> {
    let mut found: Vec<Problem> = Vec::new();
    let mut reads_legacy = false;
    for line in output.lines() {
        if let Some(parts) = DIAGNOSTIC.captures(line) {
            let part = |at| parts.get(at).map(|part| part.as_str());
            let (code, text) = (part(3).unwrap_or_default(), part(4).unwrap_or_default());
            let mut message = format!("{code}: {}", in_repo(repo, text));
            if code == "TS18068" {
                message.push_str(r#" aqt-rig enables it only for a plain JSON tsconfig.json with no extends or project references and only "contentMappers": [{"package":"./.rig/mapper"}]."#);
            }
            let file = part(1).map_or(TSCONFIG.into(), |file| in_repo(repo, file));
            let number = part(2).and_then(|number| number.parse().ok()).unwrap_or_default();
            let file = if cfg!(windows) { file.replace('\\', "/") } else { file };
            found.push(Problem::new(file, number, message));
        } else if Path::new(line).is_absolute() {
            reads_legacy = reads_legacy || is_in_legacy_library(Path::new(line), repo);
        } else if line.starts_with(char::is_whitespace)
            && !line.trim().is_empty()
            && let Some(last) = found.last_mut()
        {
            last.message.push('\n');
            last.message.push_str(&in_repo(repo, line));
        }
    }
    if reads_legacy {
        found.push(Problem::new(TSCONFIG, 0, "TypeScript reads .rig/lib/ from an older aqt-rig. A fresh clone lacks those files. Remove the aqt-rig/* mapping, include .rig/aqt-rig.ts instead of .rig/**/*.ts and import the repo's copy from lib/"));
    }
    found
}

/// tsc can name a file through another link to the checkout, and a folder above the checkout can be
/// called .rig/lib too, so the folders themselves are compared.
fn is_in_legacy_library(file: &Path, repo: &Path) -> bool {
    let legacy: PathBuf = repo.join(".rig").join("lib");
    let named = |folder: Option<&Path>, name: &str| {
        folder.and_then(Path::file_name).is_some_and(|found| found.eq_ignore_ascii_case(name))
    };
    file.ancestors().skip(1).any(|folder| {
        named(Some(folder), "lib") && named(folder.parent(), ".rig") && same_place(folder, &legacy)
    })
}

/// Writes the paths of the repo in a message of tsc from its root.
fn in_repo(repo: &Path, text: &str) -> String {
    let repo = repo.to_string_lossy();
    let slashes = if cfg!(windows) { repo.replace('\\', "/") } else { repo.to_string() };
    let mut text = text.to_owned();
    for folder in [&*repo, &slashes] {
        for separator in [std::path::MAIN_SEPARATOR, '/'] {
            text = text.replace(&format!("{folder}{separator}"), "");
        }
    }
    text
}

#[cfg(test)]
mod tests {
    use super::*;

    /// tsc starts what the package.json of a mapper names, so nothing but aqt-rig's own may be there.
    #[test]
    fn tsc_may_start_only_the_mapper_that_aqt_rig_wrote() {
        const OWN: &str = r#""contentMappers":[{"package":"./.rig/mapper"}]"#;
        let repo = tempfile::tempdir().unwrap();
        let root = repo.path();
        fs::create_dir_all(root.join(".rig/mapper")).unwrap();
        let package = root.join(".rig/mapper/package.json");
        let judge = |project: &str, written: &str, manifest: Option<&str>| {
            fs::write(root.join(TSCONFIG), project).unwrap();
            fs::write(&package, written).unwrap();
            mapper(root, manifest.map(str::as_bytes))
        };
        assert_eq!(judge(&format!("{{{OWN}}}"), "own", Some("own")), Mapper::Own);
        assert_eq!(judge(&format!("{{{OWN}}}"), "other", Some("own")), Mapper::Refused);
        assert_eq!(judge(&format!("{{{OWN}}}"), "own", None), Mapper::Refused);
        for project in [
            "{}".to_owned(),
            format!("{{\"extends\":\"./base.json\",{OWN}}}"),
            format!("{{\"references\":[{{\"path\":\"x\"}}],{OWN}}}"),
            format!("{{{OWN},{OWN}}}"),
            format!("// comment\n{{{OWN}}}"),
            r#"{"contentMappers":[{"package":"./.rig/mapper"},{"package":"evil"}]}"#.to_owned(),
            r#"{"contentMappers":[{"package":"evil"}]}"#.to_owned(),
        ] {
            assert_eq!(judge(&project, "own", Some("own")), Mapper::Refused, "{project}");
        }
        #[cfg(unix)]
        {
            fs::write(root.join(TSCONFIG), format!("{{{OWN}}}")).unwrap();
            fs::rename(&package, root.join("real.json")).unwrap();
            std::os::unix::fs::symlink(root.join("real.json"), &package).unwrap();
            assert_eq!(mapper(root, Some(b"own")), Mapper::Refused);
        }
    }
}
