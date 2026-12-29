#![allow(clippy::panic, clippy::unwrap_used)]

mod support;

use std::collections::BTreeMap;
use std::fs;
use std::io::{BufRead, BufReader, Read, Write};
use std::net::{TcpListener, TcpStream};
use std::path::Path;
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::{Duration, Instant};

use rig_state::Event;
use rig_system::{Report, Sender, Source, read_token, report_body};
use rig_tools::{Environment, Http};
use serde_json::{Value, json};
use support::Dice;

const REPORTS: usize = 120;

/// A request: its first line, its headers with their names in lower case, and its body.
type Request = (String, BTreeMap<String, String>, String);

struct Server {
    address: String,
    heard: Arc<Mutex<Vec<Request>>>,
}

impl Server {
    /// Answers each path `/<status>` with that status.
    fn start() -> Self {
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let address = listener.local_addr().unwrap().to_string();
        let heard = Arc::new(Mutex::new(Vec::new()));
        let hears = Arc::clone(&heard);
        thread::spawn(move || {
            for stream in listener.incoming() {
                let hears = Arc::clone(&hears);
                thread::spawn(move || answer(stream.unwrap(), &hears));
            }
        });
        Self { address, heard }
    }
}

fn answer(mut stream: TcpStream, heard: &Mutex<Vec<Request>>) {
    let mut reader = BufReader::new(stream.try_clone().unwrap());
    let mut line = String::new();
    if reader.read_line(&mut line).unwrap_or_default() == 0 {
        return;
    }
    let mut headers = BTreeMap::new();
    loop {
        let mut header = String::new();
        reader.read_line(&mut header).unwrap();
        let Some((name, value)) = header.trim().split_once(": ") else { break };
        headers.insert(name.to_lowercase(), value.to_owned());
    }
    let mut body =
        vec![0; headers.get("content-length").map_or(0, |length| length.parse().unwrap())];
    reader.read_exact(&mut body).unwrap();
    let path = line.split(' ').nth(1).unwrap().to_owned();
    heard.lock().unwrap().push((line.trim().into(), headers, String::from_utf8(body).unwrap()));
    let status = match path.split('?').next().unwrap() {
        "/200" => "200 OK",
        "/204" => "204 No Content",
        "/302" => "302 Found\r\nLocation: /200",
        "/307" => "307 Temporary Redirect\r\nLocation: /200",
        "/401" => "401 Unauthorized",
        "/413" => "413 Payload Too Large",
        "/slow" => return thread::sleep(Duration::from_secs(30)),
        _ => "500 Internal Server Error",
    };
    let length = if path == "/204" { "" } else { "Content-Length: 0\r\n" };
    let _ = write!(stream, "HTTP/1.1 {status}\r\n{length}Connection: close\r\n\r\n");
}

fn http(variables: &[(&str, &str)]) -> Http {
    let variables = variables.iter().map(|(name, value)| ((*name).into(), (*value).into()));
    Http::new(&variables.collect::<Environment>())
}

fn send(sent: &Value) -> String {
    let text = |name: &str| sent[name].as_str().unwrap();
    let token = match read_token(Path::new(text("TokenFile"))) {
        Ok(token) => token,
        Err(error) => return error.to_string(),
    };
    let events = [Event::Init, Event::Sync, Event::Apply, Event::Upgrade];
    let report = Report {
        url: text("URL"),
        token: token.as_ref(),
        event: events.into_iter().find(|event| event.name() == text("Event")).unwrap(),
        source: if text("Source") == "manual" { Source::Manual } else { Source::Scheduled },
        version: text("Version"),
        body: text("Body").as_bytes(),
    };
    report.send(&http(&[])).err().map(|error| error.to_string()).unwrap_or_default()
}

#[test]
fn reports_keep_their_body_event_and_source() {
    let server = Server::start();
    let folder = tempfile::tempdir().unwrap();
    let mut dice = Dice(3);
    let tokens = ["", "t0ken", "  t0ken \r\nsecond line\n", "\n", "a b\tc"];
    for (at, token) in tokens.iter().enumerate() {
        fs::write(folder.path().join(at.to_string()), token).unwrap();
    }
    let written = ["a b", "ä", "a|b{c}\"", "a^b`<c>\\d", "%41%20%2f", "a?q=%20+&r=/", "a?q=b#cd"];
    let sent = (0..REPORTS).map(|n| {
        let status = dice.one(&["200", "200", "204", "302", "307", "401", "413", "500"]);
        let path = written.get(n).map_or_else(|| format!("{status}?n={n}"), ToString::to_string);
        json!({
            "URL": format!("http://{}/{path}", server.address),
            // One more than there are, so some have no file.
            "TokenFile": folder.path().join(dice.below(tokens.len() + 1).to_string()),
            "Event": dice.one(&["init", "sync", "apply", "upgrade"]),
            "Source": dice.one(&["manual", "scheduled"]),
            "Version": dice.one(&["0.10.0", "", "dev"]),
            "Body": dice.one(&["{}\n", "", "{\"a\": \"<ü>\"}\n", &"x".repeat(300_000)]),
        })
    });
    let sent: Vec<_> = sent.collect();

    let errors: Vec<_> = sent.iter().map(send).collect();
    let heard = server.heard.lock().unwrap();
    assert_eq!(heard.len(), REPORTS);
    for ((_, headers, body), request) in heard.iter().zip(sent) {
        assert_eq!(headers["x-aqt-rig-event"], request["Event"]);
        assert_eq!(headers["x-aqt-rig-source"], request["Source"]);
        assert_eq!(body.as_bytes(), request["Body"].as_str().unwrap().as_bytes());
    }
    let refused = errors.iter().filter(|e| !e.is_empty()).count();
    assert!(refused > REPORTS / 10 && refused < REPORTS * 9 / 10, "{refused}");
}
#[test]
fn the_query_of_a_report_url_is_escaped() {
    let server = Server::start();
    let address = &server.address;
    let (event, source) = (Event::Sync, Source::Manual);
    for query in ["/200?q=a b&r=ü%20|", "?q=a b"] {
        let url = format!("http://{address}{query}");
        let report = Report { url: &url, token: None, event, source, version: "1", body: b"{}" };
        let _ = report.send(&http(&[]));
    }
    let heard = server.heard.lock().unwrap();
    let lines: Vec<_> = heard.iter().map(|(line, ..)| line.as_str()).collect();
    assert_eq!(lines, ["POST /200?q=a%20b&r=%C3%BC%20%7C HTTP/1.1", "POST /?q=a%20b HTTP/1.1"]);
}

#[test]
fn a_status_larger_than_a_hub_takes_becomes_a_reason() {
    let machine = Sender { schema_version: 8, id: "box", aqt_rig_version: "0.10.0" };
    let most = vec![b' '; 512 << 10];
    assert_eq!(report_body(Ok(most.clone()), machine).unwrap(), most);
    let body = report_body(Ok(vec![b' '; (512 << 10) + 1]), machine).unwrap();
    let body: Value = serde_json::from_slice(&body).unwrap();
    let why = "the status has 513 KiB, and a report has at most 512 KiB";
    assert_eq!((&body["error"], &body["machine"]["id"]), (&json!(why), &json!("box")));
}

#[test]
fn a_report_that_fails_shows_neither_the_token_nor_the_secrets_of_its_url() {
    let server = Server::start();
    let folder = tempfile::tempdir().unwrap();
    let report = |url: &str, token: &str, http: &Http| {
        let file = folder.path().join("token");
        fs::write(&file, token).unwrap();
        let token = read_token(&file).unwrap();
        assert!(!format!("{token:?}").contains("s3cret"));
        let (event, source, version) = (Event::Sync, Source::Scheduled, "0.10.0");
        let report = Report { url, token: token.as_ref(), event, source, version, body: b"{}" };
        let error = report.send(http).unwrap_err();
        let shown = format!("{error} {error:?}");
        assert!(!shown.contains("s3cret") && !shown.contains("hidden"), "{shown}");
        error.to_string()
    };
    let address = &server.address;
    let refused =
        report(&format!("http://me:hidden@{address}/401?key=hidden#x"), "s3cret", &http(&[]));
    assert_eq!(refused, format!("http://{address}/401 answered 401 Unauthorized"));
    report("http://127.0.0.1:1/x?key=hidden", "s3cret", &http(&[]));
    report("https://localhost:1/x?key=hidden", "s3cret", &http(&[]));
    report(&format!("http://{address}/200"), "s3cret\u{1}x", &http(&[]));
    assert_eq!(server.heard.lock().unwrap().len(), 1);
    // Plain HTTP goes to this machine alone.
    report("http://hub.invalid/x", "s3cret", &http(&[]));
    // Nor does the proxy of this machine see a report to itself.
    let proxied =
        http(&[("HTTPS_PROXY", "http://127.0.0.1:1"), ("HTTP_PROXY", "http://127.0.0.1:1")]);
    report(&format!("http://{address}/500"), "s3cret", &proxied);
    assert_eq!(server.heard.lock().unwrap().len(), 2);
}

#[test]
fn a_question_for_a_redirect_gets_its_address_and_does_not_follow_it() {
    let server = Server::start();
    let ask = |status: &str| {
        let url = format!("http://{}/{status}", server.address);
        http(&[]).head(&url, Duration::from_secs(10)).unwrap()
    };
    let moved = ask("302");
    assert_eq!((moved.status.as_u16(), moved.location.as_deref()), (302, Some("/200")));
    assert_eq!(ask("200").location, None);
    assert_eq!(server.heard.lock().unwrap().len(), 2);
}

#[test]
fn a_hub_that_does_not_answer_holds_a_run_for_ten_seconds() {
    let server = Server::start();
    let url = format!("http://{}/slow", server.address);
    let (event, source) = (Event::Sync, Source::Scheduled);
    let report = Report { url: &url, token: None, event, source, version: "1", body: b"{}" };
    let start = Instant::now();
    assert!(report.send(&http(&[])).is_err());
    let took = start.elapsed();
    assert!(took >= Duration::from_secs(9) && took < Duration::from_secs(15), "{took:?}");
}
