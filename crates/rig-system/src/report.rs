//! Sends the status of this machine to the URL that `machine.yaml` names, once after each run.

use std::fs;
use std::io::{self, ErrorKind};
use std::path::Path;
use std::time::Duration;

use rig_config::{Secret, escape_html};
use rig_state::Event;
use rig_tools::{Http, Post, SendError};
use serde::Serialize;

/// Ends a report that takes longer. Nothing retries it, since the next run reports again.
pub const REPORT_LIMIT: Duration = Duration::from_secs(10);
/// How long collecting the status may take, and a scheduler for one answer, so that neither holds up the
/// timer's sync.
pub const COLLECT_LIMIT: Duration = Duration::from_mins(1);
/// What the Hub takes of a report.
const LARGEST: usize = 512 << 10;

/// Who started the run that a report follows.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Source {
    Scheduled,
    Manual,
}

impl Source {
    fn name(self) -> &'static str {
        match self {
            Self::Scheduled => "scheduled",
            Self::Manual => "manual",
        }
    }
}

pub struct Report<'a> {
    pub url: &'a str,
    pub token: Option<&'a Secret<String>>,
    pub event: Event,
    pub source: Source,
    /// The running release, or the name of a build that is none.
    pub version: &'a str,
    pub body: &'a [u8],
}

/// Why a report did not arrive. The address is named without what can hold a password.
#[derive(Debug, thiserror::Error)]
pub enum ReportError {
    #[error("send to {to}: {source}")]
    NotSent { to: String, source: SendError },
    #[error("{to} answered {status}")]
    Refused { to: String, status: String },
}

impl Report<'_> {
    /// Sends the report. Only an answer of 2xx takes it, and a redirect is none.
    pub fn send(&self, http: &Http) -> Result<(), ReportError> {
        let agent = format!("aqt-rig/{}", self.version);
        let headers = [
            ("Content-Type", "application/json"),
            ("User-Agent", &agent),
            ("X-Aqt-Rig-Event", self.event.name()),
            ("X-Aqt-Rig-Source", self.source.name()),
        ];
        let post = Post { headers: &headers, token: self.token, body: self.body };
        let to = || without_secrets(self.url);
        let answer = http
            .post(self.url, &post, REPORT_LIMIT)
            .map_err(|source| ReportError::NotSent { to: to(), source })?;
        if answer.status.is_success() {
            Ok(())
        } else {
            Err(ReportError::Refused { to: to(), status: answer.status.to_string() })
        }
    }
}

/// A URL without its user, query and fragment.
fn without_secrets(url: &str) -> String {
    let url = url.split(['?', '#']).next().unwrap_or_default();
    let Some((scheme, rest)) = url.split_once("://") else { return String::new() };
    let end = rest.find('/').unwrap_or(rest.len());
    let (authority, path) = rest.split_at(end);
    let host = authority.rsplit('@').next().unwrap_or_default();
    format!("{scheme}://{host}{path}")
}

/// What a report says when there is no status to send.
#[derive(Serialize)]
struct Uncollected<'a> {
    schema_version: u32,
    machine: Sender<'a>,
    error: &'a str,
}

/// The machine behind a report.
#[derive(Clone, Copy, Debug, Serialize)]
pub struct Sender<'a> {
    /// Of `status --json`.
    #[serde(skip)]
    pub schema_version: u32,
    /// Empty for a machine without one.
    pub id: &'a str,
    pub aqt_rig_version: &'a str,
}

/// The body of a report: the status as `status --json` prints it. When it could not be collected, or is
/// more than a hub takes, the body says who sends it and why, so the hub still hears from the machine.
pub fn report_body(
    status: Result<Vec<u8>, String>,
    machine: Sender<'_>,
) -> serde_json::Result<Vec<u8>> {
    let error = match status {
        Ok(status) if status.len() <= LARGEST => return Ok(status),
        Ok(status) => format!(
            "the status has {} KiB, and a report has at most {} KiB",
            status.len().div_ceil(1024),
            LARGEST >> 10
        ),
        Err(why) => why,
    };
    let body = Uncollected { schema_version: machine.schema_version, machine, error: &error };
    Ok(format!("{}\n", escape_html(&serde_json::to_string_pretty(&body)?)).into_bytes())
}

#[derive(Debug, thiserror::Error)]
pub enum TokenError {
    #[error("read the report token: {0}")]
    Io(#[from] io::Error),
    #[error("read the report token: it is not text")]
    NotText,
}

/// Reads the first line of the token file. A missing or empty one is no token.
pub fn read_token(path: &Path) -> Result<Option<Secret<String>>, TokenError> {
    let data = match fs::read(path) {
        Ok(data) => data,
        Err(error) if error.kind() == ErrorKind::NotFound => return Ok(None),
        Err(error) => return Err(error.into()),
    };
    let line = data.split(|b| *b == b'\n').next().unwrap_or_default();
    let line = std::str::from_utf8(line).map_err(|_| TokenError::NotText)?.trim();
    let token = || Secret::new(vec!["report.token".into()], line.to_owned());
    Ok((!line.is_empty()).then(token))
}
