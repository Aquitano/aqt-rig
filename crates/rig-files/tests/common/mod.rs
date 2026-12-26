//! Runs of apply, each on a home folder of its own.
#![allow(clippy::unwrap_used, clippy::panic, dead_code)]

use std::collections::BTreeMap;
use std::fs;
use std::panic::{AssertUnwindSafe, catch_unwind, resume_unwind};
use std::path::{Path, PathBuf};

use rig_config::{
    Available, Call, CallKind, File, FileFormat, Given, Known, Literal, Os, Plan, Secret, Site,
    Value,
};
use rig_files::{Consent, Files, TargetFile};
use rig_native::doc::{self, Format, from_json};
use rig_native::records::StateFolder;
use serde_json::Value as Json;

pub const SETTINGS: &str = "~/.app/settings.json";
pub const NOTE: &str = "~/.note";

struct Cut;

pub fn put(path: &Path, text: &str) {
    fs::create_dir_all(path.parent().unwrap()).unwrap();
    fs::write(path, text).unwrap();
}

/// One run on one home folder.
#[derive(Clone, Debug, Default)]
pub struct Run {
    pub home: PathBuf,
    pub repo: PathBuf,
    pub profile: String,
    pub calls: Vec<Declared>,
    pub values: BTreeMap<String, String>,
    pub raw: BTreeMap<String, Json>,
    pub sensitive: Vec<String>,
    pub overwrite: Vec<String>,
    pub agree: bool,
    /// The point the run ends at: 1 claimed, 2 written, 3 based, or 0 for none.
    pub cut: u8,
}

/// A call of `rig.ts` that sets a file.
#[derive(Clone, Debug)]
pub struct Declared {
    pub target: String,
    pub format: String,
    pub doc: Json,
}

fn value(json: &Json) -> Value {
    Value::from_plan(&json.to_string()).unwrap()
}

pub fn format_named(name: &str) -> FileFormat {
    match name {
        "json" => FileFormat::Keys(Format::Json),
        "toml" => FileFormat::Keys(Format::Toml),
        "text" => FileFormat::Text,
        _ => panic!("no format is called {name}"),
    }
}

impl Run {
    /// A run on a new home folder below `root`.
    pub fn at(root: &Path) -> Self {
        let run = Self {
            home: root.join("home"),
            repo: root.join("repo"),
            profile: "main".into(),
            ..Self::default()
        };
        for folder in [&run.home, &run.repo] {
            fs::create_dir_all(folder).unwrap();
        }
        run
    }

    pub fn declaring(&self, format: &str, target: &str, doc: Json) -> Self {
        let (target, format) = (target.into(), format.into());
        let calls = vec![Declared { target, format, doc }];
        Self { calls, ..self.clone() }
    }

    pub fn plan(&self) -> Plan {
        let calls = self.calls.iter().map(|call| {
            let file = File {
                target: call.target.clone(),
                format: format_named(&call.format),
                content: value(&call.doc),
            };
            Call {
                id: format!("file:{}", call.target),
                at: Site::default(),
                via: Vec::new(),
                when: Vec::new(),
                kind: CallKind::File(file),
            }
        });
        let calls = calls.collect();
        Plan {
            profile: self.profile.clone(),
            os: Os::current(),
            calls,
            inputs: Vec::new(),
            read: Default::default(),
        }
    }

    pub fn known(&self) -> Known {
        let mut values = BTreeMap::new();
        let given = |name: &String, value: doc::Value| {
            if self.sensitive.contains(name) {
                Available::Sensitive(Given::Value(Secret::new(vec![name.clone()], value)))
            } else {
                Available::Public(Given::Value(value))
            }
        };
        for (name, text) in &self.values {
            values
                .insert(name.clone(), given(name, doc::Value::from(&Literal::Text(text.clone()))));
        }
        for (name, json) in &self.raw {
            values
                .insert(name.clone(), given(name, from_json(json.to_string().as_bytes()).unwrap()));
        }
        Known { values, ..Known::default() }
    }

    /// Gives `act` the home folder of the run and the files it declares.
    pub fn on_files<T>(&self, act: impl FnOnce(Files<'_>, &[TargetFile<'_>]) -> T) -> T {
        let (plan, known, state) = (self.plan(), self.known(), StateFolder::of(&self.home));
        let files = Files {
            home: &self.home,
            repo: &self.repo,
            state: &state,
            profile: &self.profile,
            known: &known,
            links: Default::default(),
            overwrite: self.overwrite.iter().cloned().collect(),
            consent: Consent::default(),
        };
        act(files, &TargetFile::of_plan(&plan))
    }

    /// Applies what is declared and gives back the rest. Says whether the run was cut off.
    pub fn apply(&self) -> bool {
        self.on_files(|mut files, declared| {
            let released = files.released(declared).unwrap();
            let all: Vec<_> = released.files.iter().chain(declared).collect();
            for file in &all {
                files.compare(file);
            }
            let questions = files.questions(declared);
            if self.agree {
                files.consent = Consent::to(questions);
            }
            for file in all {
                let made = catch_unwind(AssertUnwindSafe(|| {
                    files.decide(file).apply(&mut |point| {
                        if point as u8 + 1 == self.cut {
                            resume_unwind(Box::new(Cut));
                        }
                    })
                }));
                match made {
                    Ok(_) => {}
                    Err(cut) if cut.is::<Cut>() => return true,
                    Err(broken) => resume_unwind(broken),
                }
            }
            false
        })
    }
}

#[cfg(unix)]
pub fn snapshot(root: &Path) -> BTreeMap<String, String> {
    use std::os::unix::fs::PermissionsExt;
    fn walk(root: &Path, folder: &Path, out: &mut BTreeMap<String, String>) {
        let shown = root.to_str().unwrap();
        for entry in fs::read_dir(folder).unwrap() {
            let path = entry.unwrap().path();
            let info = fs::symlink_metadata(&path).unwrap();
            let mode = info.permissions().mode() & 0o777;
            let what = if info.is_symlink() {
                format!("link to {}", fs::read_link(&path).unwrap().display())
            } else if info.is_dir() {
                walk(root, &path, out);
                format!("folder {mode:o}")
            } else {
                format!("{mode:o} {}", String::from_utf8_lossy(&fs::read(&path).unwrap()))
            };
            let name = path.strip_prefix(root).unwrap().to_str().unwrap().to_owned();
            out.insert(name, what.replace(shown, "ROOT"));
        }
    }
    let mut out = BTreeMap::new();
    walk(root, root, &mut out);
    out
}
