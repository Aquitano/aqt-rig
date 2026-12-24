//! What the parts of a file want on this machine, folded into one value.

use std::collections::{BTreeMap, BTreeSet};

use rig_config::{Decision, Exposed, FileFormat, Filled, Known, Mode, Value, Waits};
use rig_native::doc::{self, DocError, Format, Leaf};

use crate::target::TargetFile;

/// Its content may be secret, so it has no `Debug`.
pub(crate) struct Rendering {
    pub wants: Wants,
    /// A secret went into it.
    pub secret: bool,
    secret_leaves: Vec<doc::Path>,
    modes: BTreeMap<doc::Path, Mode>,
    named: BTreeMap<doc::Path, usize>,
}

pub(crate) enum Wants {
    /// No part holds here.
    Nothing,
    Keys(Vec<Leaf>),
    Whole(Vec<u8>),
}

pub(crate) enum NotRendered {
    Exposes(Exposed),
    Waits(Vec<String>),
    Broken { error: DocError, format: Format, secret: bool },
}

fn add_new(names: &mut Vec<String>, more: Vec<String>) {
    for name in more {
        if !names.contains(&name) {
            names.push(name);
        }
    }
}

pub(crate) fn render(known: &Known, file: &TargetFile<'_>) -> Result<Rendering, NotRendered> {
    let mut out = Rendering {
        wants: Wants::Nothing,
        secret: false,
        secret_leaves: Vec::new(),
        modes: BTreeMap::new(),
        named: BTreeMap::new(),
    };
    let (mut exposed, mut missing) = (Vec::new(), Vec::new());
    let (mut leaves, mut text, mut held) = (Vec::new(), String::new(), false);
    for part in &file.parts {
        match known.decide(part.when) {
            Decision::DoesNotHold(_) => continue,
            Decision::Undecided(Waits(names)) => {
                add_new(&mut missing, names);
                continue;
            }
            Decision::Exposes(Exposed(names)) => {
                add_new(&mut exposed, names);
                continue;
            }
            Decision::Holds => held = true,
        }
        let filled = match file.format {
            FileFormat::Keys(format) => known.document(part.content).map(|filled| {
                let own = doc::leaves(&out.open(filled));
                out.note_leaves(known, part.content, &own);
                if leaves.is_empty() && !doc::overlaps_itself(format) {
                    leaves = own;
                } else {
                    own.into_iter().for_each(|leaf| fold(format, &mut leaves, leaf));
                }
            }),
            FileFormat::Text => known.text(part.content).map(|filled| text = out.open(filled)),
        };
        if let Err(Waits(names)) = filled {
            add_new(&mut missing, names);
        }
    }
    if !exposed.is_empty() {
        return Err(NotRendered::Exposes(Exposed(exposed)));
    }
    if !missing.is_empty() {
        return Err(NotRendered::Waits(missing));
    }
    if held {
        let secret = out.secret;
        let broken = |format| move |error| NotRendered::Broken { error, format, secret };
        out.wants = match file.format {
            FileFormat::Keys(Format::Json | Format::Toml) => Wants::Keys(leaves),
            FileFormat::Keys(format @ Format::Ini) => {
                Wants::Whole(doc::write_ini(&leaves).map_err(broken(format))?.into_bytes())
            }
            FileFormat::Keys(format @ Format::Gitconfig) => {
                Wants::Whole(doc::write_gitconfig(&leaves).map_err(broken(format))?.into_bytes())
            }
            FileFormat::Text => Wants::Whole(text.into_bytes()),
        };
    }
    Ok(out)
}

/// Sets a leaf of a later part over those of the earlier ones. It takes the place of the same leaf,
/// and of every leaf it leads into or that leads into it.
fn fold(format: Format, leaves: &mut Vec<Leaf>, next: Leaf) {
    if let Some(same) = leaves.iter_mut().find(|l| doc::same_leaf(format, &l.path, &next.path)) {
        *same = next;
        return;
    }
    leaves.retain(|l| !doc::overlaps(format, &l.path, &next.path));
    leaves.push(next);
}

impl TargetFile<'_> {
    /// The secrets that a condition of the file reads, which stop every write of it.
    pub(crate) fn exposes(&self, known: &Known) -> Option<Exposed> {
        match render(known, self) {
            Err(NotRendered::Exposes(names)) => Some(names),
            Err(NotRendered::Waits(_) | NotRendered::Broken { .. }) | Ok(_) => None,
        }
    }

    /// Whether a part of the file holds here and nothing keeps it from being written.
    pub(crate) fn renders(&self, known: &Known) -> bool {
        render(known, self).is_ok_and(|rendering| !rendering.is_nothing())
    }
}

impl Rendering {
    fn open<T: Clone>(&mut self, filled: Filled<T>) -> T {
        match filled {
            Filled::Public(value) => value,
            Filled::Secret(secret) => {
                self.secret = true;
                secret.expose().clone()
            }
        }
    }

    /// Notes what a part says of its keys, whose values on this machine are `filled`.
    fn note_leaves(&mut self, known: &Known, content: &Value, filled: &[Leaf]) {
        let written = content.leaves();
        let names: BTreeSet<_> = written.iter().map(|leaf| &leaf.path.0[..]).collect();
        for Leaf { path, .. } in filled {
            let is_written =
                |keys: &usize| path.0.get(..*keys).is_some_and(|keys| names.contains(keys));
            let named = (1..=path.0.len()).rev().find(is_written).unwrap_or(0);
            self.named.insert(path.clone(), named);
        }
        for leaf in written {
            if matches!(known.document(&leaf.value), Ok(Filled::Secret(_))) {
                self.secret_leaves.push(leaf.path.clone());
            }
            self.modes.insert(leaf.path, leaf.mode);
        }
    }

    pub fn is_nothing(&self) -> bool {
        matches!(self.wants, Wants::Nothing)
    }

    /// The mode of a key, or `None` for one that only a value of the machine brought.
    pub fn mode(&self, key: &doc::Path) -> Option<&Mode> {
        self.modes.get(key)
    }

    /// How many keys of a path `rig.ts` wrote itself. The ones below come from an object of this machine.
    pub fn named(&self, path: &doc::Path) -> usize {
        self.named.get(path).copied().unwrap_or(0)
    }

    /// Whether a write at the address puts a value there that comes from a secret.
    pub fn is_secret_at(&self, format: FileFormat, key: &doc::Path) -> bool {
        match (&self.wants, format) {
            (Wants::Keys(_), FileFormat::Keys(format)) => {
                self.secret_leaves.iter().any(|secret| doc::overlaps(format, secret, key))
            }
            (Wants::Keys(_), FileFormat::Text) | (Wants::Nothing | Wants::Whole(_), _) => {
                self.secret
            }
        }
    }
}
