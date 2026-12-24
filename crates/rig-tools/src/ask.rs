use std::time::Duration;

use percent_encoding::{AsciiSet, CONTROLS, utf8_percent_encode};
use rig_config::{Secret, check_report_url};
use ureq::http::{HeaderValue, Response, StatusCode, header};
use ureq::{Body, RequestBuilder};

use crate::http::{Http, UnusableProxy};

/// How much of an answer is read, so that a server can finish it.
const ANSWER: u64 = 64 << 10;

/// What no path or query can hold as it is, besides what is not ASCII.
const ESCAPED: AsciiSet = CONTROLS
    .add(b' ')
    .add(b'"')
    .add(b'<')
    .add(b'>')
    .add(b'\\')
    .add(b'^')
    .add(b'`')
    .add(b'{')
    .add(b'|')
    .add(b'}');

/// Something to send to a server that awaits it.
pub struct Post<'a> {
    pub headers: &'a [(&'static str, &'a str)],
    /// Goes into the Authorization header.
    pub token: Option<&'a Secret<String>>,
    pub body: &'a [u8],
}

/// How a server answered. A redirect is an answer too, since nothing follows one.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Reply {
    pub status: StatusCode,
    pub location: Option<String>,
}

/// An answer with its body.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Answer {
    pub status: StatusCode,
    pub body: Vec<u8>,
}

/// Why there is no answer. It names no address, which can hold a password.
#[derive(Debug, thiserror::Error)]
pub enum SendError {
    #[error("the address is not https, or http to this machine")]
    Address,
    #[error("the token holds a character that no header can hold")]
    Token,
    #[error("a header holds a character that it cannot hold")]
    Header,
    #[error(transparent)]
    Proxy(#[from] UnusableProxy),
    #[error(transparent)]
    Failed(ureq::Error),
}

impl Http {
    /// Asks for the headers of an address.
    pub fn head(&self, url: &str, limit: Duration) -> Result<Reply, SendError> {
        let agent = self.0.as_ref().map_err(|error| *error)?;
        let answer = once(|url| agent.head(url), url, limit)?.call();
        Ok(reply(&answer.map_err(failed)?))
    }

    /// Reads an address without its redirects. A body over `largest` bytes is an error.
    pub fn read(&self, url: &str, limit: Duration, largest: u64) -> Result<Answer, SendError> {
        let agent = self.0.as_ref().map_err(|error| *error)?;
        answer(once(|url| agent.get(url), url, limit)?.call().map_err(failed)?, largest)
    }

    /// Sends over HTTPS, or over HTTP to this machine. `limit` covers all of it, the answer included.
    pub fn post(&self, url: &str, post: &Post<'_>, limit: Duration) -> Result<Reply, SendError> {
        let mut answer = self.send(url, post, limit)?;
        // The status says it all. Whatever goes wrong behind it changes nothing.
        let _ = answer.body_mut().with_config().limit(ANSWER).read_to_vec();
        Ok(reply(&answer))
    }

    /// Sends as [`Http::post`] does, and gives the body of the answer. One over `largest` bytes is an
    /// error.
    pub fn exchange(
        &self,
        url: &str,
        post: &Post<'_>,
        limit: Duration,
        largest: u64,
    ) -> Result<Answer, SendError> {
        answer(self.send(url, post, limit)?, largest)
    }

    fn send(
        &self,
        url: &str,
        post: &Post<'_>,
        limit: Duration,
    ) -> Result<Response<Body>, SendError> {
        let agent = self.0.as_ref().map_err(|error| *error)?;
        let mut request = once(|url| agent.post(url), url, limit)?;
        for (name, value) in post.headers {
            let value = HeaderValue::from_str(value).map_err(|_| SendError::Header)?;
            request = request.header(*name, value);
        }
        if let Some(token) = post.token {
            let bearer = format!("Bearer {}", token.expose());
            let mut bearer = HeaderValue::from_str(&bearer).map_err(|_| SendError::Token)?;
            bearer.set_sensitive(true);
            request = request.header(header::AUTHORIZATION, bearer);
        }
        request.send(post.body).map_err(failed)
    }
}

/// A request that follows no redirect, so a token goes nowhere else.
fn once<B>(
    request: impl FnOnce(&str) -> RequestBuilder<B>,
    url: &str,
    limit: Duration,
) -> Result<RequestBuilder<B>, SendError> {
    check_report_url(url).map_err(|_| SendError::Address)?;
    let is_plain = url.get(..5).is_some_and(|scheme| scheme.eq_ignore_ascii_case("http:"));
    let config = request(&escaped(url)).config().timeout_global(Some(limit)).max_redirects(0);
    let config = if is_plain { config.https_only(false).proxy(None) } else { config };
    Ok(config.build())
}

/// The address with the characters escaped that people may write in its path and query. Its own escapes
/// stay, and the fragment is never sent.
fn escaped(url: &str) -> String {
    let url = url.split('#').next().unwrap_or_default();
    let host = url.find("://").map_or(0, |at| at + 3);
    let end =
        url.get(host..).and_then(|rest| rest.find(['/', '?'])).map_or(url.len(), |at| host + at);
    let (before, rest) = url.split_at(end);
    format!("{before}{}", utf8_percent_encode(rest, &ESCAPED))
}

fn answer(mut answer: Response<Body>, largest: u64) -> Result<Answer, SendError> {
    let body = answer.body_mut().with_config().limit(largest).read_to_vec().map_err(failed)?;
    Ok(Answer { status: answer.status(), body })
}

fn reply(answer: &Response<Body>) -> Reply {
    let location = answer.headers().get(header::LOCATION).and_then(|value| value.to_str().ok());
    Reply { status: answer.status(), location: location.map(str::to_owned) }
}

/// Two kinds of failure quote the address.
fn failed(error: ureq::Error) -> SendError {
    if matches!(error, ureq::Error::BadUri(_) | ureq::Error::RequireHttpsOnly(_)) {
        SendError::Address
    } else {
        SendError::Failed(error)
    }
}
