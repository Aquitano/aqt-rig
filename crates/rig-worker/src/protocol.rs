//! The JSON a worker and a Hub exchange, as hub/protocol.md describes it.

use std::io;
use std::num::NonZeroI64;

use base64::Engine;
use base64::alphabet::STANDARD;
use base64::engine::general_purpose::{GeneralPurpose, PAD};
use serde::ser::SerializeStruct;
use serde::{Deserialize, Serialize, Serializer};
use sha2::{Digest, Sha256};

use crate::json::{Object, null_as_default};
use crate::policy::is_uuid;

const MAX_PATCH: usize = 4 << 20;
const MAX_ERROR: usize = 4096;
const MAX_LABEL: usize = 200;

/// The Hub's body was not what the protocol says.
#[derive(Debug, thiserror::Error)]
pub enum ProtocolError {
    #[error("decode the hub's reply: {0}")]
    Json(#[from] serde_json::Error),
    #[error("invalid job ID, commit or patch size")]
    Assignment,
}

#[derive(Clone, Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Heartbeat {
    pub slots: u32,
    pub reserve: f64,
    pub on_battery: bool,
    pub sample: Sample,
    #[serde(skip_serializing_if = "is_unset")]
    pub turnstash_id: Option<String>,
    pub active: Vec<String>,
    pub offers: Vec<Offer>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub config_head: Option<String>,
    /// `None` keeps what the Hub has, and an empty list clears it.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub inventory: Option<Vec<Inventory>>,
    #[serde(skip_serializing_if = "is_unset")]
    pub inventory_error: Option<String>,
    #[serde(skip_serializing_if = "is_unset")]
    pub inventory_digest: Option<String>,
    #[serde(rename = "workerVersion", skip_serializing_if = "is_unset")]
    pub version: Option<String>,
}

fn is_unset(text: &Option<String>) -> bool {
    text.as_deref().is_none_or(str::is_empty)
}

/// Readings of the machine. A sensor without a reading is sent as null.
#[derive(Clone, Debug, Default, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Sample {
    /// `linux`, `mac` or `windows`.
    pub os: String,
    pub system: String,
    pub arch: String,
    pub chip: String,
    pub cores: u32,
    pub cpu: Option<f64>,
    /// GiB, as are `free` and `total`.
    pub memory: f64,
    /// Percent in use.
    pub ram: f64,
    pub gpu: Option<f64>,
    pub gpu_fan: Option<f64>,
    pub cpu_temp: Option<f64>,
    pub gpu_temp: Option<f64>,
    pub battery: Option<bool>,
    pub power: Option<String>,
    /// KiB/s, as are the three after it.
    pub received: Option<f64>,
    pub sent: Option<f64>,
    pub read: Option<f64>,
    pub write: Option<f64>,
    pub volume: String,
    pub free: f64,
    pub total: f64,
    /// Sent only when true, so a machine that cannot tell looks like one that needs no reboot.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub reboot_required: bool,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Offer {
    pub project: String,
    pub task: String,
    pub head: String,
    /// Seconds.
    pub timeout: u32,
    pub fetch: bool,
}

/// The files of one agent, by their Git blob hashes.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Inventory {
    pub agent: String,
    pub instructions: Option<String>,
    pub skills: Vec<Skill>,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Skill {
    pub name: String,
    pub hash: String,
}

/// The digest the Go worker sends for the same inventory, so changing the program sends nothing
/// again.
pub fn inventory_digest(inventory: &[Inventory]) -> Result<String, serde_json::Error> {
    let mut json = serde_json::Serializer::with_formatter(Vec::new(), GoStrings);
    inventory.serialize(&mut json)?;
    Ok(Sha256::digest(json.into_inner())[..8].iter().map(|byte| format!("{byte:02x}")).collect())
}

/// Escapes in strings what Go's encoder does beyond the JSON standard.
struct GoStrings;

impl serde_json::ser::Formatter for GoStrings {
    fn write_string_fragment<W: ?Sized + io::Write>(
        &mut self,
        writer: &mut W,
        fragment: &str,
    ) -> io::Result<()> {
        for part in fragment.split_inclusive(['<', '>', '&', '\u{2028}', '\u{2029}']) {
            match part.char_indices().next_back() {
                Some((at, c @ ('<' | '>' | '&' | '\u{2028}' | '\u{2029}'))) => {
                    write!(writer, "{}\\u{:04x}", &part[..at], u32::from(c))?;
                }
                _ => writer.write_all(part.as_bytes())?,
            }
        }
        Ok(())
    }
}

/// The Hub's answer to a heartbeat.
#[derive(Clone, Debug, Default, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct Reply {
    #[serde(deserialize_with = "null_as_default")]
    pub cancel: Vec<String>,
    #[serde(deserialize_with = "null_as_default")]
    pub reserved: bool,
    pub queued: Option<bool>,
    pub inventory_digest: Option<String>,
    /// How many seconds the Hub holds a claim open, 0 when it does not.
    #[serde(deserialize_with = "null_as_default")]
    pub claim_wait: i64,
}

impl Reply {
    pub fn decode(body: &[u8]) -> Result<Self, ProtocolError> {
        decode(body)
    }

    /// Whether a claim would be for nothing. A Hub that holds a claim open, or leaves out `queued`,
    /// expects a claim after every heartbeat.
    pub fn idle(&self) -> bool {
        self.reserved || (self.claim_wait == 0 && self.queued == Some(false))
    }
}

#[derive(Clone, Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ClaimRequest {
    pub request_id: String,
    /// Seconds the Hub may hold the claim, left out when 0.
    #[serde(skip_serializing_if = "is_zero")]
    pub wait: u32,
}

#[expect(clippy::trivially_copy_pass_by_ref, reason = "serde passes a reference")]
fn is_zero(number: &u32) -> bool {
    *number == 0
}

/// A job from the Hub, with an ID, a commit and a patch of the right form.
#[derive(Debug, PartialEq, Eq)]
pub struct Assignment {
    id: String,
    project: String,
    task: String,
    commit: String,
    patch: Vec<u8>,
}

impl Assignment {
    /// The Hub's answer to a claim, `None` when it has no job.
    pub fn decode(body: &[u8]) -> Result<Option<Self>, ProtocolError> {
        #[derive(Default, Deserialize)]
        #[serde(default)]
        struct Wire {
            id: Option<String>,
            project: Option<String>,
            task: Option<String>,
            commit: Option<String>,
            patch: Option<String>,
        }
        let Some(Object(wire)) = serde_json::from_slice::<Option<Object<Wire>>>(body)? else {
            return Ok(None);
        };
        let patch = base64(&wire.patch.unwrap_or_default())?;
        let job = Self {
            id: wire.id.unwrap_or_default(),
            project: wire.project.unwrap_or_default(),
            task: wire.task.unwrap_or_default(),
            commit: wire.commit.unwrap_or_default(),
            patch,
        };
        let commit = matches!(job.commit.len(), 40 | 64)
            && job.commit.bytes().all(|byte| byte.is_ascii_hexdigit());
        if !is_uuid(&job.id) || !commit || job.patch.len() > MAX_PATCH {
            return Err(ProtocolError::Assignment);
        }
        Ok(Some(job))
    }

    pub fn id(&self) -> &str {
        &self.id
    }

    pub fn project(&self) -> &str {
        &self.project
    }

    pub fn task(&self) -> &str {
        &self.task
    }

    pub fn commit(&self) -> &str {
        &self.commit
    }

    pub fn patch(&self) -> &[u8] {
        &self.patch
    }
}

/// Decodes base64 as leniently as Go: line breaks and stray bits at the end are fine.
fn base64(text: &str) -> Result<Vec<u8>, serde_json::Error> {
    let engine = GeneralPurpose::new(&STANDARD, PAD.with_decode_allow_trailing_bits(true));
    let text: String = text.chars().filter(|c| !matches!(c, '\r' | '\n')).collect();
    engine.decode(text).map_err(serde::de::Error::custom)
}

/// A part of a job's log. A retry sends the same part with the same number.
#[derive(Clone, Debug, Serialize)]
pub struct OutputPart {
    pub log: String,
    /// Counts from 1.
    pub sequence: u64,
    /// Whether the job has ended and this is the rest of its log.
    pub publishing: bool,
}

/// The Hub's answer to a part of a log.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Deserialize)]
#[serde(default)]
pub struct OutputReply {
    #[serde(deserialize_with = "null_as_default")]
    pub cancel: bool,
}

impl OutputReply {
    pub fn decode(body: &[u8]) -> Result<Self, ProtocolError> {
        decode(body)
    }
}

fn decode<'de, T: Deserialize<'de> + Default>(body: &'de [u8]) -> Result<T, ProtocolError> {
    let reply: Option<Object<T>> = serde_json::from_slice(body)?;
    Ok(reply.map(|Object(reply)| reply).unwrap_or_default())
}

/// How a job ended. Only a failure has an exit code of its own.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Outcome {
    Succeeded,
    /// `None` when no command ended with a code.
    Failed {
        exit_code: Option<NonZeroI64>,
    },
    Cancelled,
    TimedOut,
}

/// What the Hub is told once a job has ended.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Completion {
    outcome: Outcome,
    error: Option<String>,
}

impl Completion {
    pub fn new(outcome: Outcome) -> Self {
        Self { outcome, error: None }
    }

    /// Adds an explanation for people, cut to what the Hub takes. A job that succeeded can have one
    /// too, when the end of its log was lost.
    pub fn explained(self, error: &str) -> Self {
        Self { error: Some(clip_error(error)), ..self }
    }

    pub fn outcome(&self) -> Outcome {
        self.outcome
    }

    pub fn error(&self) -> Option<&str> {
        self.error.as_deref()
    }
}

impl Serialize for Completion {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        let (state, exit_code) = match self.outcome {
            Outcome::Succeeded => ("succeeded", 0),
            Outcome::Failed { exit_code } => ("failed", exit_code.map_or(-1, NonZeroI64::get)),
            Outcome::Cancelled => ("cancelled", -1),
            Outcome::TimedOut => ("timed-out", -1),
        };
        let mut json = serializer.serialize_struct("Completion", 3)?;
        json.serialize_field("state", state)?;
        json.serialize_field("exitCode", &exit_code)?;
        json.serialize_field("error", &self.error)?;
        json.end()
    }
}

fn clip_error(text: &str) -> String {
    let end = text.floor_char_boundary(MAX_ERROR);
    let cut_a_character = end < text.len().min(MAX_ERROR);
    format!("{}{}", &text[..end], if cut_a_character { "\u{fffd}" } else { "" })
}

/// A text as the Hub stores it as a label.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Label<'a> {
    pub text: &'a str,
    /// Whether the Hub takes the label as it is, neither empty nor too long.
    pub fits: bool,
}

/// Trims as JavaScript does and cuts to 200 UTF-16 code units.
pub fn label(text: &str) -> Label<'_> {
    let text = text.trim_matches(is_js_space);
    let mut units = 0;
    for (at, c) in text.char_indices() {
        units += c.len_utf16();
        if units > MAX_LABEL {
            return Label { text: text[..at].trim_end_matches(is_js_space), fits: false };
        }
    }
    Label { text, fits: !text.is_empty() }
}

/// JavaScript's trim removes U+FEFF and keeps U+0085, the reverse of Unicode's white space.
fn is_js_space(c: char) -> bool {
    c == '\u{feff}' || c != '\u{85}' && c.is_whitespace()
}
