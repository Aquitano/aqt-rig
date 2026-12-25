use std::net::IpAddr;

/// The parts of a URL that decide whether aqt-rig may use it. A URL library would rewrite the host,
/// and would take spellings that the programs aqt-rig hands the URL to read as another host.
pub(crate) struct Url<'a> {
    /// In lower case, and empty when there is none.
    pub scheme: String,
    host: &'a str,
    pub has_user: bool,
    pub has_fragment: bool,
}

impl<'a> Url<'a> {
    /// Reads a URL with a host.
    pub fn parse(raw: &'a str) -> Option<Self> {
        let (rest, fragment) = raw.split_once('#').unwrap_or((raw, ""));
        let (scheme, rest) = match rest.strip_prefix("//") {
            Some(rest) => ("", rest),
            None => rest.split_once("://").filter(|(scheme, _)| !scheme.is_empty())?,
        };
        let valid_scheme = !scheme.starts_with(|c: char| !c.is_ascii_alphabetic())
            && scheme.chars().all(|c| c.is_ascii_alphanumeric() || "+-.".contains(c));
        let rest = rest.split('?').next().unwrap_or(rest);
        let (authority, path) = rest.split_at(rest.find('/').unwrap_or(rest.len()));
        let (user, host) = match authority.rsplit_once('@') {
            Some((user, host)) => (Some(user), host),
            None => (None, authority),
        };
        let user_char = |c: char| c.is_ascii_alphanumeric() || "-._:~!$&'()*+,;=%@".contains(c);
        let valid = valid_scheme
            && !raw.contains(|c: char| c.is_ascii_control())
            && user.is_none_or(|user| user.chars().all(user_char) && escapes(user).is_some())
            && escapes(path).is_some();
        let host = host_without_port(host).filter(|_| valid)?;
        Some(Self {
            scheme: scheme.to_ascii_lowercase(),
            host,
            has_user: user.is_some(),
            has_fragment: !fragment.is_empty(),
        })
    }

    pub fn is_this_machine(&self) -> bool {
        self.host == "localhost"
            || self.host.parse::<IpAddr>().is_ok_and(|address| address.to_canonical().is_loopback())
    }
}

fn host_without_port(host: &str) -> Option<&str> {
    let bracketed = host.strip_prefix('[').and_then(|rest| rest.split_once(']'));
    let (name, port) = match bracketed {
        Some((address, port)) => {
            address.parse::<std::net::Ipv6Addr>().ok()?;
            (address, port)
        }
        None => host.split_at(host.find(':').unwrap_or(host.len())),
    };
    let valid =
        |c: char| !c.is_ascii() || c.is_ascii_alphanumeric() || "-_.~!$&'()*+,;=<>\"%:".contains(c);
    let port_ok = port.is_empty()
        || port.strip_prefix(':').is_some_and(|port| port.bytes().all(|b| b.is_ascii_digit()));
    let escapes_ok = escapes(name)?.iter().all(|byte| !byte.is_ascii());
    (!name.is_empty() && name.chars().all(valid) && port_ok && escapes_ok).then_some(name)
}

/// The bytes that `%` escapes stand for, when each is whole.
fn escapes(text: &str) -> Option<Vec<u8>> {
    let digit = |b: Option<&u8>| char::from(*b?).to_digit(16);
    let escape = |part: &str| {
        let bytes = part.as_bytes();
        u8::try_from(digit(bytes.first())? * 16 + digit(bytes.get(1))?).ok()
    };
    text.split('%').skip(1).map(escape).collect()
}

#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
pub enum ReportUrlError {
    #[error("{0} is not a URL such as https://hub.example/api/worker/report")]
    NotAUrl(String),
    #[error("{0} is http to another machine; use https, or http only to localhost")]
    Insecure(String),
    #[error("{0} is neither https nor http")]
    Scheme(String),
}

/// Allows https anywhere and http only to this machine, since a report carries a token and the state
/// of the machine.
pub fn check_report_url(raw: &str) -> Result<(), ReportUrlError> {
    let url = Url::parse(raw).ok_or_else(|| ReportUrlError::NotAUrl(raw.into()))?;
    match url.scheme.as_str() {
        "https" => Ok(()),
        "http" if url.is_this_machine() => Ok(()),
        "http" => Err(ReportUrlError::Insecure(raw.into())),
        _ => Err(ReportUrlError::Scheme(raw.into())),
    }
}
