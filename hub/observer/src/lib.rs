mod plugin;

use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering::Relaxed};
use std::sync::mpsc::{self, Receiver, RecvTimeoutError, SyncSender};
use std::thread::{self, JoinHandle};
use std::time::{Duration, Instant};
use ureq::http::{HeaderValue, Uri};
use ureq::tls::{RootCerts, TlsConfig};

#[derive(Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
struct Usage {
    #[serde(rename = "RequestID")]
    request_id: String,
    #[serde(rename = "SessionID")]
    session_id: String,
    provider: String,
    model: String,
    response_model: String,
    alias: String,
    latency: i64,
    #[serde(rename = "TTFT")]
    ttft: i64,
    failed: bool,
    stream: bool,
    failure: Option<Failure>,
    detail: Option<Detail>,
}

#[derive(Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
struct Detail {
    input_tokens: i64,
    output_tokens: i64,
    cached_tokens: i64,
}

#[derive(Default, Deserialize)]
#[serde(default, rename_all = "PascalCase")]
struct Failure {
    status_code: i64,
}

// Only this allowlist crosses the worker queue. The host record may contain keys or bodies.
#[derive(Serialize)]
struct Measurement {
    id: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    session: Option<String>,
    provider: String,
    model: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    alias: Option<String>,
    ms: i64,
    #[serde(skip_serializing_if = "Option::is_none")]
    first: Option<i64>,
    failed: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    code: Option<i64>,
    input: i64,
    output: i64,
    cached: i64,
}

fn label(s: &str) -> bool {
    s.len() <= 160
        && s.as_bytes().first().is_some_and(u8::is_ascii_alphanumeric)
        && s.bytes().all(|c| c.is_ascii_alphanumeric() || b"._/+():-".contains(&c))
}

fn digest(value: impl AsRef<[u8]>) -> String {
    Sha256::digest(value).iter().fold(String::with_capacity(64), |mut text, byte| {
        use std::fmt::Write;
        let _ = write!(text, "{byte:02x}");
        text
    })
}

fn session(s: &str) -> Option<String> {
    let (agent, id) = s.split_once(':')?;
    if !matches!(agent.to_ascii_lowercase().as_str(), "codex" | "claude") || id.len() != 36 {
        return None;
    }
    id.bytes()
        .enumerate()
        .all(|(i, c)| match i {
            8 | 13 | 18 | 23 => c == b'-',
            _ => c.is_ascii_hexdigit(),
        })
        .then(|| digest(s.to_ascii_lowercase()))
}

fn measurement(data: &[u8]) -> Option<Measurement> {
    let u: Usage = serde_json::from_slice(data).ok()?;
    let id = if u.request_id.is_empty() {
        let mut random = [0; 32];
        getrandom::fill(&mut random).ok()?;
        digest(random)
    } else {
        digest(u.request_id)
    };
    let model = if u.response_model.is_empty() { u.model } else { u.response_model };
    let safe = |s: String| if label(&s) { s } else { "unknown".into() };
    let detail = u.detail.unwrap_or_default();
    Some(Measurement {
        id,
        session: session(&u.session_id),
        provider: safe(u.provider),
        alias: (label(&u.alias) && u.alias != model).then_some(u.alias),
        model: safe(model),
        ms: (u.latency / 1_000_000).max(0),
        failed: u.failed,
        code: u.failure.map(|f| f.status_code).filter(|c| u.failed && (400..600).contains(c)),
        first: (!u.failed && u.stream && u.ttft > 0).then_some((u.ttft / 1_000_000).max(1)),
        input: detail.input_tokens.max(0),
        output: detail.output_tokens.max(0),
        cached: detail.cached_tokens.max(0),
    })
}

#[derive(Serialize)]
struct Batch {
    records: Vec<Measurement>,
    dropped: u64,
}

#[derive(Default)]
struct State {
    dropped: AtomicU64,
    stopped: AtomicBool,
}

struct Observer {
    inbox: SyncSender<Measurement>,
    state: Arc<State>,
    worker: JoinHandle<()>,
}

fn endpoint(origin: &str) -> Option<String> {
    let uri = origin.parse::<Uri>().ok()?;
    let host = uri.host()?;
    let local = matches!(host, "127.0.0.1" | "localhost" | "[::1]");
    let scheme = uri.scheme_str()?;
    if host.is_empty()
        || origin.contains(['@', '?', '#'])
        || uri.path() != "/"
        || !(scheme == "https" || (scheme == "http" && local))
    {
        return None;
    }
    Some(format!("{scheme}://{}/api/router/observe", uri.authority()?))
}

fn proxy_from_env(get: impl Fn(&str) -> Option<String>) -> Option<ureq::Proxy> {
    let proxy =
        ["HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "HTTP_PROXY", "http_proxy"]
            .into_iter()
            .filter_map(&get)
            .find_map(|value| ureq::Proxy::new(&value).ok())?;
    let mut builder = ureq::Proxy::builder(proxy.protocol()).host(proxy.host()).port(proxy.port());
    if let Some(username) = proxy.username() {
        builder = builder.username(username);
    }
    if let Some(password) = proxy.password() {
        builder = builder.password(password);
    }
    if let Some(no_proxy) = get("NO_PROXY").or_else(|| get("no_proxy")) {
        for expression in no_proxy.split(',') {
            builder = builder.no_proxy(expression.trim());
        }
    }
    builder.build().ok()
}

impl Observer {
    fn start() -> Option<Self> {
        let url = endpoint(&std::env::var("RIG_HUB_URL").ok()?)?;
        let key = std::fs::read_to_string(std::env::var_os("RIG_HUB_OBSERVER_TOKEN_FILE")?).ok()?;
        if key.trim().is_empty() {
            return None;
        }
        let mut auth = HeaderValue::from_str(&format!("Bearer {}", key.trim())).ok()?;
        auth.set_sensitive(true);
        let state = Arc::new(State::default());
        let background = state.clone();
        let (inbox, queue) = mpsc::sync_channel(512);
        let worker =
            thread::Builder::new().spawn(move || forward(queue, background, &url, auth)).ok()?;
        Some(Self { inbox, state, worker })
    }

    fn record(&self, data: &[u8]) {
        if measurement(data).and_then(|m| self.inbox.try_send(m).ok()).is_none() {
            self.state.dropped.fetch_add(1, Relaxed);
        }
    }

    fn stop(self) {
        self.state.stopped.store(true, Relaxed);
        drop(self.inbox);
        self.worker.thread().unpark();
        let _ = self.worker.join();
    }
}

fn forward(queue: Receiver<Measurement>, state: Arc<State>, url: &str, auth: HeaderValue) {
    let tls = TlsConfig::builder()
        .root_certs(RootCerts::PlatformVerifier)
        .unversioned_rustls_crypto_provider(Arc::new(rustls::crypto::aws_lc_rs::default_provider()))
        .build();
    let remote_https = url.parse::<Uri>().is_ok_and(|uri| {
        uri.scheme_str() == Some("https")
            && !matches!(uri.host(), Some("localhost" | "127.0.0.1" | "[::1]"))
    });
    let client: ureq::Agent = ureq::Agent::config_builder()
        .tls_config(tls)
        .proxy(if remote_https { proxy_from_env(|name| std::env::var(name).ok()) } else { None })
        .max_redirects(0)
        .max_redirects_will_error(false)
        .http_status_as_error(false)
        .timeout_global(Some(Duration::from_secs(4)))
        .max_idle_age(Duration::from_secs(60))
        .build()
        .into();
    let mut heartbeat = Instant::now() + Duration::from_secs(1);
    while !state.stopped.load(Relaxed) {
        let mut records = Vec::with_capacity(64);
        match queue.recv_timeout(heartbeat.saturating_duration_since(Instant::now())) {
            Ok(m) => records.push(m),
            Err(RecvTimeoutError::Disconnected) => return,
            Err(RecvTimeoutError::Timeout) => heartbeat = Instant::now() + Duration::from_secs(20),
        }
        records.extend(queue.try_iter().take(64 - records.len()));
        let count = records.len() as u64;
        let batch = Batch { records, dropped: state.dropped.load(Relaxed) };
        let mut delivered = false;
        if let Ok(data) = serde_json::to_vec(&batch) {
            for attempt in 0..2 {
                if attempt > 0 {
                    thread::park_timeout(Duration::from_secs(1));
                }
                if state.stopped.load(Relaxed) {
                    return;
                }
                let response = client
                    .post(url)
                    .header("Authorization", auth.clone())
                    .header("Content-Type", "application/json")
                    .send(data.as_slice());
                if let Ok(response) = response {
                    delivered = response.status() == 204;
                    if !response.status().is_server_error() {
                        break;
                    }
                }
            }
        }
        if !delivered {
            state.dropped.fetch_add(count, Relaxed);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;
    use std::io::{BufRead, BufReader, Read, Write};
    use std::net::TcpListener;
    use std::thread;

    // Takes 21 seconds: ureq drops a connection after 15 idle ones by default, and heartbeats are 20 apart.
    #[test]
    fn heartbeats_share_a_connection() {
        let hub = TcpListener::bind("127.0.0.1:0").unwrap();
        let url = format!("http://{}", hub.local_addr().unwrap());
        let (_inbox, queue) = mpsc::sync_channel(1);
        let auth = HeaderValue::from_static("Bearer test");
        thread::spawn(move || forward(queue, Arc::default(), &url, auth));
        let limit = Duration::from_secs(120);
        let (accepted, first) = mpsc::channel();
        thread::spawn(move || accepted.send(hub.accept().unwrap().0));
        let mut connection = BufReader::new(first.recv_timeout(limit).expect("no heartbeat"));
        connection.get_ref().set_read_timeout(Some(limit)).unwrap();
        for _ in 0..2 {
            let mut request = Vec::new();
            connection.read_until(b'}', &mut request).unwrap();
            assert!(request.ends_with(br#"{"records":[],"dropped":0}"#), "connection closed");
            connection.get_mut().write_all(b"HTTP/1.1 204 No Content\r\n\r\n").unwrap();
        }
    }

    #[test]
    fn only_redacted_metrics_reach_the_hub() {
        let data=br#"{"RequestID":"key","SessionID":"Codex:ABCDEF00-0000-0000-0000-000000000001","Provider":"Bearer secret","Model":"alias","ResponseModel":"model-1.0","Alias":"alias","Latency":5000000,"Stream":true,"TTFT":100,"Detail":{"InputTokens":12,"OutputTokens":-1,"CachedTokens":7},"Body":"secret","Failure":{"StatusCode":500}}"#;
        let result = serde_json::to_value(measurement(data)).unwrap();
        assert_eq!(
            result,
            json!({"id":digest("key"),"session":digest("codex:abcdef00-0000-0000-0000-000000000001"),"provider":"unknown","model":"model-1.0","alias":"alias","ms":5,"first":1,"failed":false,"input":12,"output":0,"cached":7})
        );
        let failure=measurement(br#"{"SessionID":"claude:private","Failed":true,"Stream":true,"TTFT":10000,"Failure":{"StatusCode":429,"Message":"secret"}}"#).unwrap();
        assert_eq!(failure.code, Some(429));
        assert!(failure.session.is_none() && failure.first.is_none());
    }

    #[test]
    fn tokens_go_only_to_a_hub_origin() {
        for origin in ["http://localhost:8787", "http://[::1]:8080/", "https://hub.example.org"] {
            assert!(endpoint(origin).is_some(), "{origin}");
        }
        for origin in [
            "http://localhost.example.org",
            "https://token@hub.example.org",
            "https://hub.example.org/prefix",
            "https://hub.example.org?x",
            "https://hub.example.org/#test",
            "ftp://127.0.0.1",
        ] {
            assert!(endpoint(origin).is_none(), "{origin}");
        }
    }

    #[test]
    fn https_proxy_wins_over_a_generic_proxy() {
        let proxy = proxy_from_env(|name| match name {
            "HTTPS_PROXY" => Some("http://https.proxy:8080".into()),
            "ALL_PROXY" => Some("http://all.proxy:1080".into()),
            "NO_PROXY" => Some(".internal.example".into()),
            _ => None,
        })
        .unwrap();
        assert_eq!(proxy.host(), "https.proxy");
        assert_eq!(proxy.port(), 8080);
        assert!(proxy.is_no_proxy(&"https://host.internal.example".parse().unwrap()));
    }

    #[test]
    fn socks_proxy_configuration_is_supported() {
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let address = listener.local_addr().unwrap();
        let server = thread::spawn(move || {
            let (mut connection, _) = listener.accept().unwrap();
            let mut greeting = [0; 3];
            connection.read_exact(&mut greeting).unwrap();
            assert_eq!(greeting, [5, 1, 0]);
            connection.write_all(&[5, 0]).unwrap();
        });
        let proxy = proxy_from_env(|name| match name {
            "ALL_PROXY" => Some(format!("socks5h://{address}")),
            _ => None,
        })
        .unwrap();
        let client: ureq::Agent = ureq::Agent::config_builder().proxy(Some(proxy)).build().into();
        let _ = client.get("http://example.invalid/").call();
        server.join().unwrap();
    }
}
