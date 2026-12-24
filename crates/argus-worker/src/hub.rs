//! The requests of the worker to its Hub.

use std::time::Duration;

use rig_config::Secret;
use rig_tools::{Http, Post, SendError};
use rig_worker::Grant;
use serde::Deserialize;

/// How long one request may take, a claim the Hub holds open included.
pub const REQUEST: Duration = Duration::from_secs(10);
/// An assignment with the largest patch fits.
const LARGEST_ANSWER: u64 = 6 << 20;
const FIRST_PAUSE: Duration = Duration::from_millis(250);

/// One Hub and this machine's credential there. Both come from the same grant, so the credential
/// goes to no other Hub.
#[derive(Clone)]
pub struct Hub {
    http: Http,
    origin: String,
    token: Secret<String>,
}

/// Why the Hub did not take a request. It shows neither the token nor what was sent.
#[derive(Debug, thiserror::Error)]
pub enum HubError {
    #[error("send {path}: {source}")]
    Send { path: String, source: SendError },
    #[error("{path}: {status}{}", after_colon(.reason))]
    Refused { path: String, status: u16, reason: String },
}

fn after_colon(text: &str) -> String {
    if text.is_empty() { String::new() } else { format!(": {text}") }
}

impl HubError {
    /// Whether the same request may succeed later.
    pub fn may_pass(&self) -> bool {
        match self {
            Self::Send { .. } => true,
            Self::Refused { status, .. } => *status == 429 || *status >= 500,
        }
    }
}

/// How long to wait before a request is sent for the `n`th time after the first.
pub fn pause(n: u32) -> Duration {
    FIRST_PAUSE * 2_u32.pow(n.saturating_sub(1).min(8))
}

impl Hub {
    pub fn of(http: Http, grant: &Grant) -> Self {
        let token = Secret::new(vec!["worker.token".into()], grant.token().secret().to_owned());
        Self { http, origin: grant.policy().origin.clone(), token }
    }

    pub fn is_same(&self, other: &Self) -> bool {
        self.origin == other.origin && self.token.expose() == other.token.expose()
    }

    /// Posts once, and gives the body of a 2xx answer. A redirect is a refusal.
    pub fn post(&self, path: &str, body: &[u8], limit: Duration) -> Result<Vec<u8>, HubError> {
        let post = Post {
            headers: &[("Content-Type", "application/json"), ("User-Agent", "argus-worker")],
            token: Some(&self.token),
            body,
        };
        let url = format!("{}/api/worker/{path}", self.origin);
        let answer = self
            .http
            .exchange(&url, &post, limit, LARGEST_ANSWER)
            .map_err(|source| HubError::Send { path: path.into(), source })?;
        if answer.status.is_success() {
            return Ok(answer.body);
        }
        let (path, status) = (path.into(), answer.status.as_u16());
        Err(HubError::Refused { path, status, reason: self.reason(&answer.body) })
    }

    /// Posts until the Hub answers, at most `retries` times more. Each time it is the same request, so
    /// the Hub sees a repeat for what it is.
    pub fn post_again(&self, path: &str, body: &[u8], retries: u32) -> Result<Vec<u8>, HubError> {
        let mut sent = 0;
        loop {
            match self.post(path, body, REQUEST) {
                Err(error) if error.may_pass() && sent < retries => {
                    sent += 1;
                    std::thread::sleep(pause(sent));
                }
                done => return done,
            }
        }
    }

    /// The Hub's own words, which go into the log.
    fn reason(&self, body: &[u8]) -> String {
        #[derive(Deserialize)]
        struct Said {
            error: String,
        }
        let said = serde_json::from_slice(body).map(|Said { error }| error).unwrap_or_default();
        said.replace(self.token.expose().as_str(), "(hidden)")
    }
}
