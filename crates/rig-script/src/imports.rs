//! What `rig.ts` may import, and the source of each module it does.

use std::collections::BTreeMap;
use std::path::{Path, PathBuf};

use crate::location::{self, absent, file_path, file_url, folder_url, quoted, real_path};
use crate::typescript::{self, Import, Language, Purpose, Script};
use crate::{BuildError, Problem, data};

pub const ENTRY: &str = "rig.ts";
pub const HELPER: &str = ".rig/aqt-rig.ts";
const HELPER_NAME: &str = "aqt-rig";
const LEGACY_LIB: &str = ".rig/lib/";
const MODULES_FOLDER: &str = "lib";
const LIBRARY: [&str; 5] = ["agents", "argus", "cliproxy", "git", "t3code"];

/// The modules of one run, by their slash path in the repo.
#[derive(Default)]
pub struct Graph {
    /// The repo's file URL, with a slash at the end.
    repo: String,
    modules: BTreeMap<String, Module>,
    /// The bytes of each file of the repo that an import read.
    files: BTreeMap<String, Vec<u8>>,
    /// Files an import named that are not there.
    pub missing: Vec<String>,
}

pub struct Module {
    pub url: String,
    pub path: PathBuf,
    script: Script,
}

impl Module {
    pub fn code(&self) -> &str {
        &self.script.code
    }
}

impl Graph {
    pub fn new(repo: &Path) -> Self {
        Self { repo: folder_url(repo), ..Self::default() }
    }

    pub fn files(&self) -> &BTreeMap<String, Vec<u8>> {
        &self.files
    }

    /// A module of the repo, which a problem may point at. aqt-rig's own scripts and the helper are none.
    pub fn own(&self, name: &str) -> Option<&Script> {
        self.modules.get(name).filter(|_| name != HELPER).map(|module| &module.script)
    }

    /// The import that asks the module `name` for `export`, and the module it stands in.
    pub fn importer(&self, name: &str, export: &str) -> Option<(&str, &Import)> {
        self.modules.iter().filter(|(name, _)| *name != HELPER).find_map(|(importer, module)| {
            let found = module.script.imports.iter().find(|import| {
                import.names.iter().any(|wanted| wanted == export)
                    && self
                        .follow(&module.url, &import.specifier)
                        .is_ok_and(|url| self.relative(&url) == name)
            });
            Some((importer.as_str(), found?))
        })
    }

    /// The name of the module `specifier` means in the module `from`, or at the root of the repo. The
    /// engine knows the line only of an import().
    pub fn resolve(
        &mut self,
        from: &str,
        specifier: &str,
        line: Option<u32>,
    ) -> Result<String, BuildError> {
        let importer = self
            .modules
            .get(from)
            .map_or(self.repo.as_str(), |module| module.url.as_str())
            .to_owned();
        let error = match self.checked(&importer, specifier) {
            Ok(url) => return Ok(self.relative(&url)),
            Err(error) => error,
        };
        let Some(script) = self.own(from) else { return Err(error) };
        let written =
            || script.imports.iter().find(|import| import.literal && import.specifier == specifier);
        let line = line.or_else(|| written().map(|import| import.line)).unwrap_or_default();
        Err(match error.problem {
            Some(problem) => BuildError::at_line(Problem { line, ..problem }),
            None => BuildError::located(error.to_string(), from, line),
        })
    }

    fn follow(&self, from: &str, specifier: &str) -> Result<String, String> {
        if specifier == HELPER_NAME {
            Ok(format!("{}{HELPER}", self.repo))
        } else {
            location::resolve(from, specifier)
        }
    }

    /// Applies the import rules: only code and data files of the repo, outside node_modules, by their
    /// path, and not through a link, and the helper aqt-rig serves.
    fn checked(&mut self, from: &str, specifier: &str) -> Result<String, BuildError> {
        if let Some(module) = specifier.strip_prefix("aqt-rig/") {
            return Err(self.library_import(from, specifier, module));
        }
        let path = specifier.trim_start_matches('.');
        let relative = path.starts_with('/') && specifier.len() - path.len() <= 2;
        if specifier != HELPER_NAME && !relative && !specifier.starts_with("file:") {
            return Err(BuildError::config(format!(
                "aqt-rig: rig.ts may import only files inside the repo, not {specifier}"
            )));
        }
        if specifier.contains(['?', '#']) {
            return Err(BuildError::config(format!(
                "aqt-rig: rig.ts may import a file only by its path, without a query or fragment, not {specifier}"
            )));
        }
        let wanted = self.follow(from, specifier).map_err(|why| {
            BuildError::config(format!("aqt-rig: {specifier} is not a path: {why}"))
        })?;
        // A module is known by its name as text, which would lead to another file.
        if file_path(&wanted).to_str().is_none() {
            return Err(BuildError::config(format!(
                "aqt-rig: rig.ts may import only files whose path is valid text, not {specifier}"
            )));
        }
        let name = self.relative(&wanted);
        if name == HELPER && wanted.starts_with(&self.repo) {
            return Ok(wanted);
        }
        if let Some(module) = name.strip_prefix(LEGACY_LIB) {
            let module = first_part(module);
            return Err(BuildError::config(format!(
                "aqt-rig: {} imports {name}, which an earlier aqt-rig wrote and this one no longer reads; import the repo's own copy from {MODULES_FOLDER}/{module}, which aqt-rig module add {module} makes",
                self.relative(from)
            )));
        }
        if name.starts_with(".rig/") {
            return Err(BuildError::config(format!(
                "aqt-rig: {name} is generated for the editor and cannot be imported by rig.ts"
            )));
        }
        if !self.inside(&wanted) {
            return Err(refused(&wanted));
        }
        let on_disk = match real_path(&file_path(&wanted)) {
            Ok(path) => file_url(&path),
            Err(error) if absent(&error) => {
                self.missing.push(name);
                return Err(self.not_found(from, &wanted));
            }
            Err(error) => return Err(BuildError::config(format!("resolve {name}: {error}"))),
        };
        if on_disk == wanted {
            Ok(wanted)
        } else if self.inside(&on_disk) {
            Err(BuildError::config(format!(
                "aqt-rig: rig.ts may not import through a link, as {name} does"
            )))
        } else {
            Err(refused(&on_disk))
        }
    }

    fn library_import(&self, from: &str, specifier: &str, module: &str) -> BuildError {
        let (specifier, module) = (quoted(specifier), first_part(module));
        let message = if LIBRARY.contains(&module) {
            format!(
                "imports {specifier}, but aqt-rig serves only \"aqt-rig\"; aqt-rig module add {module} copies the module into {MODULES_FOLDER}/{module} and points the import at the copy"
            )
        } else {
            format!(
                "imports {specifier}, but aqt-rig serves only \"aqt-rig\", and its library has no module {module}; it has {}",
                LIBRARY.join(", ")
            )
        };
        BuildError::at_line(Problem { file: self.relative(from), line: 0, message })
    }

    fn inside(&self, url: &str) -> bool {
        let name = format!("/{}", self.relative(url));
        let code = [".ts", ".mts", ".js", ".mjs"].iter().any(|end| url.ends_with(end));
        url.starts_with(&self.repo)
            && !name.contains("/node_modules/")
            && !name.contains("/.git/")
            && (code || data::supported(url))
    }

    fn not_found(&self, from: &str, wanted: &str) -> BuildError {
        let name = self.relative(wanted);
        if from == self.repo {
            return BuildError::config(format!("cannot find {name} at the root of the repo"));
        }
        let older = if name.rsplit('/').next() == Some("$rig.ts") {
            "; aqt-rig 0.3 wrote that file. This version imports from \"aqt-rig\", and a profile is profile(os, (m) => { ... })"
        } else {
            ""
        };
        BuildError::config(format!(
            "cannot find {name}, which {} imports{older}",
            self.relative(from)
        ))
    }

    fn relative(&self, url: &str) -> String {
        location::decoded(url.strip_prefix(&self.repo).unwrap_or(url))
    }

    /// Reads the module `name`, which `resolve` gave, and turns it into JavaScript.
    pub fn load(&mut self, name: &str) -> Result<&Module, BuildError> {
        let url = if name == HELPER { format!("{}{HELPER}", self.repo) } else { self.url_of(name) };
        let path = file_path(&url);
        let script = if name == HELPER {
            // The engine has its bytecode.
            Script::written(String::new())
        } else {
            let bytes = std::fs::read(&path)
                .map_err(|error| BuildError::config(format!("read {name}: {error}")))?;
            script_of(name, self.files.entry(name.into()).insert_entry(bytes).get())?
        };
        let module = Module { url, path, script };
        Ok(self.modules.entry(name.into()).insert_entry(module).into_mut())
    }

    fn url_of(&self, name: &str) -> String {
        file_url(&file_path(&self.repo).join(name))
    }
}

fn script_of(name: &str, bytes: &[u8]) -> Result<Script, BuildError> {
    let source = std::str::from_utf8(bytes).map_err(|_| {
        let message = "is not UTF-8, so its text would reach the machine changed; save it as UTF-8";
        BuildError::at_line(Problem { file: name.into(), line: 0, message: message.into() })
    })?;
    if data::supported(name) {
        let json = data::to_json(name, bytes).map_err(|refused| {
            BuildError::at_line(Problem {
                file: name.into(),
                line: refused.line,
                message: format!("RIG1: {}", refused.message),
            })
        })?;
        // JSON.parse keeps "__proto__" an ordinary data key. Its reviver sees children first.
        let quoted = serde_json::Value::from(json);
        return Ok(Script::written(format!(
            "export default JSON.parse({quoted}, (_, value) => Object.freeze(value));"
        )));
    }
    let language = if name.ends_with("ts") { Language::TypeScript } else { Language::JavaScript };
    typescript::strip(source, name, language, Purpose::Repo).map_err(|unreadable| match unreadable
        .line
    {
        Some(line) => BuildError::located(unreadable.text, name, line),
        None => BuildError::config(unreadable.text),
    })
}

fn first_part(path: &str) -> &str {
    path.split('/').next().unwrap_or(path)
}

fn refused(url: &str) -> BuildError {
    BuildError::config(format!(
        "aqt-rig: rig.ts may import only .ts, .mts, .js, .mjs, .toml, .yaml, .yml and .json files inside the repo, not {}",
        file_path(url).display()
    ))
}

#[cfg(test)]
mod tests {
    use super::*;

    /// What the build script compiles.
    const HELPER_CODE: &str = include_str!("helper.js");

    #[test]
    fn the_helper_is_helper_ts_without_its_types() {
        const UPDATE: &str = "AQT_RIG_UPDATE_HELPER";
        let source = include_str!("../../../internal/rigts/helper.ts").replace("\r\n", "\n");
        let stripped = typescript::strip(&source, HELPER, Language::TypeScript, Purpose::Helper);
        let code = stripped.map_err(|unreadable| unreadable.text).expect("read helper.ts").code;
        if std::env::var_os(UPDATE).is_some() {
            let file = Path::new(env!("CARGO_MANIFEST_DIR")).join("src/helper.js");
            std::fs::write(file, code).expect("write helper.js");
            return;
        }
        assert!(
            code == HELPER_CODE.replace("\r\n", "\n"),
            "helper.js is out of date; run {UPDATE}=1 cargo test -p rig-script the_helper_is"
        );
    }
}
