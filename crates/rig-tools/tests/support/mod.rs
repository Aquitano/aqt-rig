//! Folders, environments and an HTTPS server for the tests.
#![allow(dead_code, clippy::unwrap_used, reason = "every test uses a part of it")]

use std::ffi::OsString;
use std::fs;
use std::io::{Read, Write};
use std::net::{TcpListener, TcpStream};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};
use std::thread;

use rig_config::{NamedBy, Repo};
use rig_tools::{Environment, Http, Interrupt, Place};
use sha2::{Digest, Sha256};
use tempfile::TempDir;

/// Gives the same numbers on every run.
pub struct Random(pub u64);

impl Random {
    pub fn below(&mut self, end: usize) -> usize {
        self.0 ^= self.0 << 13;
        self.0 ^= self.0 >> 7;
        self.0 ^= self.0 << 17;
        usize::try_from(self.0 % end as u64).unwrap()
    }

    pub fn pick<'a, T: ?Sized>(&mut self, from: &[&'a T]) -> &'a T {
        from[self.below(from.len())]
    }

    pub fn chance(&mut self, one_in: usize) -> bool {
        self.below(one_in) == 0
    }
}

/// A home folder and a repo in a folder that goes when the test ends.
pub struct Scratch {
    pub root: TempDir,
}

impl Scratch {
    pub fn new() -> Self {
        let root = tempfile::tempdir().unwrap();
        for name in ["home", "repo"] {
            let folder = root.path().join(name);
            fs::create_dir(&folder).unwrap();
            #[cfg(unix)]
            fs::set_permissions(&folder, std::os::unix::fs::PermissionsExt::from_mode(0o755))
                .unwrap();
        }
        Self { root }
    }

    pub fn home(&self) -> PathBuf {
        self.root.path().join("home")
    }

    pub fn repo(&self) -> PathBuf {
        self.root.path().join("repo")
    }

    pub fn place(&self, env: &[(&str, &str)]) -> Place {
        Place {
            home: self.home(),
            repo: Repo { path: self.repo(), named_by: NamedBy::Flag, skipped: None },
            environment: environment(env),
            interrupt: Interrupt::default(),
        }
    }

    pub fn with_path(&self) -> Place {
        self.place(&[("PATH", &std::env::var("PATH").unwrap())])
    }

    /// Writes an executable shell script, or any other file.
    pub fn write(&self, path: &str, text: &str) -> PathBuf {
        let path = self.root.path().join(path);
        fs::create_dir_all(path.parent().unwrap()).unwrap();
        fs::write(&path, text).unwrap();
        #[cfg(unix)]
        fs::set_permissions(&path, std::os::unix::fs::PermissionsExt::from_mode(0o755)).unwrap();
        path
    }
}

pub fn environment(env: &[(&str, &str)]) -> Environment {
    env.iter().map(|(name, value)| (OsString::from(name), OsString::from(value))).collect()
}

/// An HTTPS server on 127.0.0.1 whose certificate only `http` trusts.
pub struct Server {
    pub url: String,
    pub certificate: Vec<u8>,
    asked: Arc<Mutex<Vec<String>>>,
}

impl Server {
    /// `answer` gets the path and gives the whole answer, head included.
    pub fn start(answer: impl Fn(&str) -> Vec<u8> + Send + Sync + 'static) -> Self {
        let rcgen::CertifiedKey { cert, signing_key } =
            rcgen::generate_simple_self_signed(["127.0.0.1".into(), "localhost".into()]).unwrap();
        let key = rustls::pki_types::PrivatePkcs8KeyDer::from(signing_key.serialize_der());
        let provider = Arc::new(rustls::crypto::aws_lc_rs::default_provider());
        let config = rustls::ServerConfig::builder_with_provider(provider)
            .with_safe_default_protocol_versions()
            .unwrap()
            .with_no_client_auth()
            .with_single_cert(vec![cert.der().clone()], key.into())
            .unwrap();
        let config = Arc::new(config);
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let url = format!("https://{}", listener.local_addr().unwrap());
        let asked = Arc::new(Mutex::new(Vec::new()));
        let (seen, answer) = (Arc::clone(&asked), Arc::new(answer));
        thread::spawn(move || {
            for stream in listener.incoming() {
                let connection = rustls::ServerConnection::new(Arc::clone(&config)).unwrap();
                let (seen, answer) = (Arc::clone(&seen), Arc::clone(&answer));
                thread::spawn(move || {
                    let mut stream = rustls::StreamOwned::new(connection, stream.unwrap());
                    let Some(path) = path_asked(&mut stream) else { return };
                    seen.lock().unwrap().push(path.clone());
                    // A client that has seen enough hangs up.
                    let _ = stream.write_all(&answer(&path));
                    stream.conn.send_close_notify();
                    let _ = stream.flush();
                });
            }
        });
        Self { url, certificate: cert.der().to_vec(), asked }
    }

    /// Answers every path with 200 and the same content.
    pub fn giving(content: Vec<u8>) -> Self {
        Self::start(move |_| ok(&content))
    }

    pub fn http(&self) -> Http {
        Http::with_roots(&[&self.certificate], &Environment::default())
    }

    pub fn asked(&self) -> Vec<String> {
        self.asked.lock().unwrap().clone()
    }
}

pub fn ok(content: &[u8]) -> Vec<u8> {
    let head = format!("HTTP/1.1 200 OK\r\nContent-Length: {}\r\n\r\n", content.len());
    [head.as_bytes(), content].concat()
}

fn path_asked(stream: &mut impl Read) -> Option<String> {
    let mut head = Vec::new();
    while !head.ends_with(b"\r\n\r\n") {
        let mut byte = [0];
        if stream.read(&mut byte).ok()? == 0 {
            return None;
        }
        head.push(byte[0]);
    }
    Some(String::from_utf8(head).unwrap().split(' ').nth(1)?.to_owned())
}

/// A proxy that writes down what it is asked for and refuses it.
pub fn proxy() -> (String, Arc<Mutex<Vec<String>>>) {
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let address = listener.local_addr().unwrap().to_string();
    let asked = Arc::new(Mutex::new(Vec::new()));
    let seen = Arc::clone(&asked);
    thread::spawn(move || {
        for stream in listener.incoming() {
            let mut stream: TcpStream = stream.unwrap();
            if let Some(target) = path_asked(&mut stream) {
                seen.lock().unwrap().push(target);
                let _ = stream.write_all(b"HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n");
            }
        }
    });
    (address, asked)
}

/// A SOCKS5 proxy that writes down the names it is asked for and refuses them.
pub fn socks_proxy() -> (String, Arc<Mutex<Vec<String>>>) {
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let address = listener.local_addr().unwrap().to_string();
    let asked = Arc::new(Mutex::new(Vec::new()));
    let seen = Arc::clone(&asked);
    thread::spawn(move || {
        for stream in listener.incoming() {
            let mut stream: TcpStream = stream.unwrap();
            let mut read = |count: u8| {
                let mut bytes = vec![0; count.into()];
                stream.read_exact(&mut bytes).map(|()| bytes)
            };
            let methods = read(2).unwrap()[1];
            read(methods).unwrap();
            stream.write_all(&[5, 0]).unwrap();
            let mut head = [0; 5];
            stream.read_exact(&mut head).unwrap();
            assert_eq!(head[..4], [5, 1, 0, 3], "not a name to connect to");
            let mut name = vec![0; usize::from(head[4]) + 2];
            stream.read_exact(&mut name).unwrap();
            name.truncate(head[4].into());
            seen.lock().unwrap().push(String::from_utf8(name).unwrap());
            let _ = stream.write_all(&[5, 2, 0, 1, 0, 0, 0, 0, 0, 0]);
        }
    });
    (address, asked)
}

/// Every path below a folder with its kind, its mode and its content.
pub fn listing(folder: &Path) -> Vec<String> {
    fn walk(root: &Path, folder: &Path, out: &mut Vec<String>) {
        for entry in fs::read_dir(folder).unwrap() {
            let path = entry.unwrap().path();
            let name = path.strip_prefix(root).unwrap().to_string_lossy().into_owned();
            let info = fs::symlink_metadata(&path).unwrap();
            #[cfg(unix)]
            let mode = std::os::unix::fs::PermissionsExt::mode(&info.permissions()) & 0o777;
            #[cfg(windows)]
            let mode = 0;
            if info.is_symlink() {
                out.push(format!("{name} -> {}", fs::read_link(&path).unwrap().display()));
            } else if info.is_dir() {
                out.push(format!("{name}/ {mode:o}"));
                walk(root, &path, out);
            } else {
                let data = fs::read(&path).unwrap();
                out.push(format!("{name} {mode:o} {}", String::from_utf8_lossy(&data)));
            }
        }
    }
    let mut out = Vec::new();
    walk(folder, folder, &mut out);
    out.sort();
    out
}

pub fn sum(content: &[u8]) -> String {
    Sha256::digest(content).iter().map(|byte| format!("{byte:02x}")).collect()
}
