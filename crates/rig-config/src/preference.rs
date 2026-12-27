use std::fs;

use rig_native::doc;
use rig_native::hex;
use serde::{Deserialize, Serialize};
use serde_json::value::RawValue;
use sha2::{Digest, Sha256};

use crate::call::{Call, CallKind};
use crate::problem::{Problem, Problems};
use crate::text::{escape_html, quote, reason};
use crate::tree::{Presence, Tree};
use crate::value::{Choices, Data, Literal, Mode, Value};

/// The folder of the repo with the shared value of each key `sync()` wraps, one file each.
pub const PREFERENCES_FOLDER: &str = "preferences";

/// How long the file of one boolean or one of a few choices may be.
const MOST_BYTES: usize = 4 << 10;

/// The value every machine shares for one key of one file.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Preference {
    pub target: String,
    pub key: doc::Path,
    pub value: Literal,
}

#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
#[error("would be {0} bytes long, where a preference file holds at most {MOST_BYTES}")]
pub struct TooLong(usize);

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct RawPreference<'a> {
    target: String,
    key: Vec<String>,
    #[serde(borrow)]
    value: &'a RawValue,
}

/// The slash path in the repo of the file that holds the shared value of a key.
pub fn preference_file(target: &str, key: &doc::Path) -> String {
    let keys: Vec<_> = key.0.iter().map(|key| quote(key)).collect();
    let digest = Sha256::digest(format!("{target}\0[{}]", keys.join(" ")));
    let name = hex(&digest[..12]);
    format!("{PREFERENCES_FOLDER}/{name}.json")
}

impl Preference {
    /// The content of its file. It fails when the file would be too long to read back, counting a
    /// carriage return before each newline, which Git may write there.
    pub fn encode(&self) -> Result<Vec<u8>, TooLong> {
        #[derive(Serialize)]
        struct Fields<'a> {
            target: &'a str,
            key: &'a [String],
            value: serde_json::Value,
        }
        let value = match &self.value {
            Literal::Text(text) => text.as_str().into(),
            Literal::Bool(yes) => (*yes).into(),
            Literal::Number(number) => serde_json::from_str(number).unwrap_or_default(),
            Literal::Null => serde_json::Value::Null,
        };
        let fields = Fields { target: &self.target, key: &self.key.0, value };
        let json = serde_json::to_string_pretty(&fields).unwrap_or_default();
        let text = escape_html(&json) + "\n";
        let size = text.len() + text.matches('\n').count();
        if size > MOST_BYTES { Err(TooLong(size)) } else { Ok(text.into_bytes()) }
    }
}

/// The file of a shared value.
pub(crate) struct PreferenceFile {
    pub name: String,
    /// What it held, or `None` for one that is not there.
    pub data: Option<Vec<u8>>,
}

/// Gives the calls with each value that sync shares set to the one its file in the repo holds, and
/// those files.
pub(crate) fn with_preferences(
    tree: &Tree,
    calls: &[Call],
    found: &mut Problems,
) -> (Vec<Call>, Vec<PreferenceFile>) {
    let mut files = Vec::new();
    let mut calls = calls.to_vec();
    for call in &mut calls {
        let (what, site) = (call.what(), call.at.short());
        let CallKind::File(file) = &mut call.kind else { continue };
        if !file.format.is_edited_by_key() {
            continue;
        }
        let mut problem = None;
        let mut share = |key: &doc::Path, choices: &Choices, literal: &mut Literal| {
            let name = preference_file(&file.target, key);
            match read(tree, &name, &file.target, key, choices) {
                Ok(shared) => {
                    let (value, data) = shared.unzip();
                    *literal = value.unwrap_or_else(|| literal.clone());
                    files.push(PreferenceFile { name, data });
                }
                Err(error) => {
                    problem.get_or_insert_with(|| {
                        let message = format!(
                            "is the shared value of {key} in {what} at {site}, and {error}"
                        );
                        Problem::new(name, 0, message)
                    });
                }
            }
        };
        share_leaves(&mut doc::Path::default(), &mut file.content, &mut share);
        problem.into_iter().for_each(|problem| found.add_once(problem));
    }
    (calls, files)
}

fn share_leaves(
    key: &mut doc::Path,
    value: &mut Value,
    share: &mut impl FnMut(&doc::Path, &Choices, &mut Literal),
) {
    match (&value.mode, &mut value.data) {
        (Some(Mode::Sync(choices)), Data::Literal(literal)) => share(key, choices, literal),
        (_, Data::Object(members)) => {
            for (name, value) in members {
                key.0.push(name.clone());
                share_leaves(key, value, share);
                key.0.pop();
            }
        }
        (_, Data::Literal(_) | Data::List(_) | Data::Reference(_)) => {}
    }
}

/// Reads the shared value of a key, which has to be in a regular file that names the key and holds
/// what `sync()` there allows, and the bytes of the file.
fn read(
    tree: &Tree,
    name: &str,
    target: &str,
    key: &doc::Path,
    choices: &Choices,
) -> Result<Option<(Literal, Vec<u8>)>, String> {
    match tree.presence(name) {
        Presence::Absent => return Ok(None),
        Presence::Other => return Err("is no file".into()),
        Presence::File => {}
    }
    let path = tree.local(name);
    let data =
        fs::read(&path).map_err(|error| format!("open {}: {}", path.display(), reason(&error)))?;
    let named = serde_json::from_slice::<RawPreference<'_>>(&data)
        .ok()
        .filter(|p| data.len() <= MOST_BYTES && p.target == target && p.key == key.0)
        .ok_or("does not name that file and key")?;
    let not_allowed = || format!("holds {}, which sync() there does not allow", named.value);
    match Value::from_plan(named.value.get()).map(|value| value.data) {
        Ok(Data::Literal(literal)) if choices.allow(&(&literal).into()) => {
            Ok(Some((literal, data)))
        }
        Ok(Data::Literal(_) | Data::List(_) | Data::Object(_) | Data::Reference(_)) | Err(_) => {
            Err(not_allowed())
        }
    }
}
