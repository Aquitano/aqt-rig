//! Downloads from a server on this machine, and what must not reach the disk.
#![allow(clippy::unwrap_used)]

mod support;

use std::thread;
use std::time::{Duration, Instant};

use rig_tools::{Expected, FetchError, Http, Interrupt};
use support::{Server, environment, ok, proxy, socks_proxy, sum};

fn fetch(
    server: &Server,
    path: &str,
    sha256: &str,
    size: Option<u64>,
) -> (Result<(), FetchError>, Vec<u8>) {
    let (url, mut to) = (format!("{}{path}", server.url), Vec::new());
    let expected = Expected { url: &url, sha256, size };
    (server.http().fetch(expected, &Interrupt::default(), &mut to), to)
}

#[test]
fn a_download_is_right_only_with_its_size_and_sum() {
    let content = vec![7; 300_000];
    let right = sum(&content);
    let server = Server::giving(content.clone());
    let (done, saved) = fetch(&server, "/", &right, Some(300_000));
    done.unwrap();
    assert_eq!(saved, content);
    fetch(&server, "/", &right, None).0.unwrap();
    let wrong = |size, sha: &str| fetch(&server, "/", sha, size).0.unwrap_err();
    assert!(matches!(wrong(Some(299_999), &right), FetchError::Size { .. }));
    assert!(matches!(wrong(Some(300_001), &right), FetchError::Size { .. }));
    assert!(matches!(wrong(None, &"0".repeat(64)), FetchError::Sum { .. }));
}

#[test]
fn only_https_answers_with_200_count() {
    let server = Server::start(|path| {
        match path {
        "/moved" => b"HTTP/1.1 302 Found\r\nLocation: /there\r\nContent-Length: 0\r\n\r\n".into(),
        "/there" => ok(b"x"),
        "/plain" => b"HTTP/1.1 302 Found\r\nLocation: http://127.0.0.1:1/?signature=s3cret\r\nContent-Length: 0\r\n\r\n".into(),
        "/round" => b"HTTP/1.1 302 Found\r\nLocation: /round\r\nContent-Length: 0\r\n\r\n".into(),
        "/short" => b"HTTP/1.1 200 OK\r\nContent-Length: 9\r\n\r\nx".into(),
        _ => b"HTTP/1.1 404 Not Found\r\nContent-Length: 1\r\n\r\nx".into(),
    }
    });
    let ask = |path: &str| fetch(&server, path, &sum(b"x"), None).0;
    ask("/moved").unwrap();
    let refused = ask("/plain").unwrap_err();
    assert!(matches!(refused, FetchError::Redirected(_)), "{refused}");
    assert!(!format!("{refused} {refused:?}").contains("s3cret"));
    assert!(matches!(ask("/round").unwrap_err(), FetchError::Failed { .. }));
    assert!(matches!(ask("/short").unwrap_err(), FetchError::Broken { .. }));
    assert!(ask("/gone").unwrap_err().to_string().ends_with("/gone: 404 Not Found"));

    let http = server.http();
    let found = |url: &str| http.found(url, &Interrupt::default());
    found(&format!("{}/there", server.url)).unwrap();
    assert!(found(&format!("{}/gone", server.url)).is_err());
    let plain = server.url.replace("https", "http");
    assert!(matches!(found(&plain), Err(FetchError::NotHttps(_))));
    // The system does not trust the server's certificate.
    let system = Http::new(&environment(&[]));
    assert!(system.found(&format!("{}/there", server.url), &Interrupt::default()).is_err());
}

#[test]
fn an_interrupt_ends_a_download_that_hangs() {
    let server = Server::start(|_| {
        thread::sleep(Duration::from_secs(20));
        Vec::new()
    });
    let interrupt = Interrupt::default();
    let raised = interrupt.clone();
    thread::spawn(move || {
        thread::sleep(Duration::from_millis(200));
        raised.raise();
    });
    let start = Instant::now();
    assert!(matches!(server.http().found(&server.url, &interrupt), Err(FetchError::Interrupted)));
    assert!(start.elapsed() < Duration::from_secs(5));
}

#[test]
fn the_proxy_of_the_environment_is_asked_except_for_names_it_leaves_out() {
    let (address, asked) = proxy();
    let ask = |variables: &[(&str, &str)], url: &str| {
        asked.lock().unwrap().clear();
        let http = Http::with_roots(&[], &environment(variables));
        assert!(http.found(url, &Interrupt::default()).is_err());
        asked.lock().unwrap().clone()
    };
    let url = "https://tools.invalid/x";
    assert_eq!(ask(&[("HTTPS_PROXY", &address)], url), ["tools.invalid:443"]);
    // Windows has one variable for both names.
    if cfg!(unix) {
        let full = format!("http://{address}");
        assert_eq!(ask(&[("HTTPS_PROXY", ""), ("https_proxy", &full)], url), ["tools.invalid:443"]);
    }
    assert!(ask(&[("HTTP_PROXY", &address)], url).is_empty());
    for direct in ["tools.invalid", " x , invalid", ".invalid", "*", "tools.invalid:443"] {
        let variables = [("HTTPS_PROXY", address.as_str()), ("NO_PROXY", direct)];
        assert!(ask(&variables, url).is_empty(), "{direct}");
    }
    assert!(ask(&[("HTTPS_PROXY", &address)], "https://127.0.0.1:1/").is_empty());
    // No program can connect to 224.0.0.1, which fails at once.
    let variables = [("HTTPS_PROXY", address.as_str()), ("NO_PROXY", "224.0.0.0/4")];
    assert!(ask(&variables, "https://224.0.0.1:1/").is_empty());
    assert_eq!(ask(&variables, "https://192.0.2.1:1/"), ["192.0.2.1:1"]);
}

#[test]
fn a_socks_proxy_looks_up_the_names() {
    let (address, asked) = socks_proxy();
    for scheme in ["socks5", "socks5h", "socks"] {
        let variables = [("HTTPS_PROXY", &*format!("{scheme}://{address}"))];
        let http = Http::with_roots(&[], &environment(&variables));
        assert!(http.found("https://tools.invalid/x", &Interrupt::default()).is_err());
        assert_eq!(std::mem::take(&mut *asked.lock().unwrap()), ["tools.invalid"], "{scheme}");
    }
}

#[test]
fn no_download_goes_around_a_proxy_that_is_unusable() {
    let server = Server::giving(b"x".to_vec());
    let address = server.url.replace("127.0.0.1", "localhost");
    for wrong in ["http//me:s3cret@127.0.0.1:1", "ftp://me:s3cret@127.0.0.1:1"] {
        let variables = environment(&[("https_proxy", wrong)]);
        let http = Http::with_roots(&[&server.certificate], &variables);
        let error = http.found(&address, &Interrupt::default()).unwrap_err();
        assert!(matches!(error, FetchError::Proxy { .. }), "{error}");
        let shown = format!("{error} {error:?}");
        assert!(
            shown.to_lowercase().contains("https_proxy") && !shown.contains("s3cret"),
            "{shown}"
        );
    }
    assert!(server.asked().is_empty());
}
