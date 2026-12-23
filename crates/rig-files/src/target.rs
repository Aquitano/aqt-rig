use std::path::{Component, Path, PathBuf};

use rig_config::{
    Call, CallKind, Condition, Decision, FileFormat, Known, Plan, Value, expand_home,
};
use rig_native::links;

/// One file of the home folder with every part of it that a plan declares. A file without parts is
/// one that only the records still know.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct TargetFile<'p> {
    /// In the home folder, as the config writes it.
    pub target: String,
    pub format: FileFormat,
    /// In the order of `rig.ts`, where a later part wins.
    pub(crate) parts: Vec<Part<'p>>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) struct Part<'p> {
    pub when: &'p [Condition],
    pub content: &'p Value,
}

impl<'p> TargetFile<'p> {
    /// The files of a plan, in the order of their first calls.
    pub fn of_plan(plan: &'p Plan) -> Vec<Self> {
        let mut files: Vec<Self> = Vec::new();
        for Call { when, kind, .. } in &plan.calls {
            let file = match kind {
                CallKind::File(file) => file,
                CallKind::Link(_) | CallKind::Step(_) | CallKind::Clean(_) => continue,
            };
            let part = Part { when, content: &file.content };
            match files.iter_mut().find(|known| known.target == file.target) {
                Some(known) => known.parts.push(part),
                None => files.push(Self {
                    target: file.target.clone(),
                    format: file.format,
                    parts: vec![part],
                }),
            }
        }
        files
    }

    /// The file a person named, as the config writes it or as the path the shell makes of it. A name
    /// with `..` names none, since a link on its way may lead elsewhere.
    pub fn named<'f>(files: &'f [Self], name: &str, home: &Path) -> Option<&'f Self> {
        let path = Path::new(name);
        if path.components().any(|part| part == Component::ParentDir) {
            return None;
        }
        let path = links::clean(path);
        files.iter().find(|file| file.target == name || file.path(home) == path)
    }

    pub fn path(&self, home: &Path) -> PathBuf {
        links::clean(&expand_home(Path::new(&self.target), home))
    }

    /// Whether a part of it holds on this machine, or may once a value is set.
    pub fn is_wanted(&self, known: &Known) -> bool {
        self.parts.iter().any(|part| !matches!(known.decide(part.when), Decision::DoesNotHold(_)))
    }
}
