use std::io::{self, Read, Write};
use std::net::{IpAddr, Ipv4Addr, SocketAddr};
use std::sync::Arc;
use std::sync::mpsc::{RecvTimeoutError, SyncSender, sync_channel};
use std::thread;
use std::time::Duration;

use rig_native::hex;
use sha2::{Digest, Sha256};
use ureq::config::Config;
use ureq::http::{StatusCode, Uri};
use ureq::tls::{Certificate, RootCerts, TlsConfig};
use ureq::unversioned::resolver::{DefaultResolver, ResolvedSocketAddrs, Resolver};
use ureq::unversioned::transport::{
    ConnectionDetails, Connector, DefaultConnector, NextTimeout, Transport,
};
use ureq::{Agent, Body, Proxy, ProxyProtocol};

use crate::place::{Environment, Interrupt};

const DOWNLOAD: Duration = Duration::from_mins(10);
const QUESTION: Duration = Duration::from_mins(1);
/// The most a download without a pinned size may be.
const LARGEST: u64 = 512 << 20;

/// Downloads over HTTPS alone, redirects included.
#[derive(Clone)]
pub struct Http(pub(crate) Result<Agent, UnusableProxy>);

/// The variable that names a proxy no download can go through. Its value can hold a password.
#[derive(Clone, Copy, Debug, thiserror::Error)]
#[error("{0} is not the address of a proxy, such as http://proxy.example:8080")]
pub struct UnusableProxy(&'static str);

/// What a download must be. Without a size it may be up to 512 MiB.
#[derive(Clone, Copy, Debug)]
pub struct Expected<'a> {
    pub url: &'a str,
    /// In lower case.
    pub sha256: &'a str,
    pub size: Option<u64>,
}

#[derive(Debug, thiserror::Error)]
pub enum FetchError {
    #[error("refusing to download {0}, which is not an HTTPS URL")]
    NotHttps(String),
    /// The address it led to is left out, since it can hold a signature.
    #[error("download {0}: refusing a redirect to an address that is not HTTPS")]
    Redirected(String),
    #[error("download {url}: {source}")]
    Proxy { url: String, source: UnusableProxy },
    #[error("download {url}: {status}")]
    Status { url: String, status: StatusCode },
    #[error("download {url}: {source}")]
    Failed { url: String, source: ureq::Error },
    #[error("download {url}: {source}")]
    Broken { url: String, source: io::Error },
    #[error("download of {0} exceeds 512 MiB")]
    TooLarge(String),
    #[error("the download of {url} has {found} bytes, not the pinned {pinned}")]
    Size { url: String, found: String, pinned: u64 },
    #[error("the download of {url} has SHA-256 {found}, not the pinned {pinned}")]
    Sum { url: String, found: String, pinned: String },
    #[error("save the download of {url}: {source}")]
    Save { url: String, source: io::Error },
    #[error("cancelled")]
    Interrupted,
}

impl FetchError {
    /// Whether a server answered that it has nothing at the address.
    pub fn is_not_there(&self) -> bool {
        matches!(self, Self::Status { status: StatusCode::NOT_FOUND, .. })
    }
}

impl Http {
    /// Trusts what the system trusts, and uses the proxy `environment` names. When that proxy is
    /// unusable every download fails, rather than going around it.
    pub fn new(environment: &Environment) -> Self {
        Self::trusting(RootCerts::PlatformVerifier, environment)
    }

    /// Trusts only these certificates, in DER.
    pub fn with_roots(roots: &[&[u8]], environment: &Environment) -> Self {
        let roots = roots.iter().map(|der| Certificate::from_der(der).to_owned());
        let roots: Vec<_> = roots.collect();
        Self::trusting(RootCerts::new_with_certs(&roots), environment)
    }

    /// Sends test downloads to a disposable server instead of resolving their host.
    pub fn answered_by(server: SocketAddr, root: &[u8]) -> Self {
        let agent = Self::with_roots(&[root], &Environment::default()).0;
        Self(agent.map(|agent| looking_up(agent.config().clone(), Everywhere(server))))
    }

    fn trusting(roots: RootCerts, environment: &Environment) -> Self {
        let tls = TlsConfig::builder()
            .root_certs(roots)
            .unversioned_rustls_crypto_provider(Arc::new(
                rustls::crypto::aws_lc_rs::default_provider(),
            ))
            .build();
        Self(proxy(environment).map(|proxy| {
            let config = Agent::config_builder()
                .tls_config(tls)
                .proxy(proxy)
                .https_only(true)
                .http_status_as_error(false)
                .user_agent("aqt-rig")
                .build();
            looking_up(config, DefaultResolver::default())
        }))
    }

    /// Whether the address answers 200, asked as a download is. The body is not read.
    pub fn found(&self, url: &str, interrupt: &Interrupt) -> Result<(), FetchError> {
        self.transfer(url, QUESTION, false, interrupt, |_| Ok(()))
    }

    /// Writes the download to `to`. Only an `Ok` says that it is the expected one.
    pub fn fetch(
        &self,
        expected: Expected<'_>,
        interrupt: &Interrupt,
        to: &mut dyn Write,
    ) -> Result<(), FetchError> {
        let Expected { url, sha256, size } = expected;
        let mut sum = Sha256::new();
        let mut found = 0;
        self.transfer(url, DOWNLOAD, true, interrupt, |bytes| {
            found += bytes.len() as u64;
            match size {
                Some(pinned) if found > pinned => {
                    let found = format!("more than {pinned}");
                    return Err(FetchError::Size { url: url.into(), found, pinned });
                }
                None if found > LARGEST => return Err(FetchError::TooLarge(url.into())),
                Some(_) | None => {}
            }
            sum.update(bytes);
            to.write_all(bytes).map_err(|source| FetchError::Save { url: url.into(), source })
        })?;
        if let Some(pinned) = size.filter(|size| *size != found) {
            return Err(FetchError::Size { url: url.into(), found: found.to_string(), pinned });
        }
        let found = hex(&sum.finalize());
        if found == sha256 {
            Ok(())
        } else {
            Err(FetchError::Sum { url: url.into(), found, pinned: sha256.into() })
        }
    }

    /// Reads a script that nothing pins, within `limit` when it is shorter than that of a download.
    pub(crate) fn script(
        &self,
        url: &str,
        limit: Option<Duration>,
        interrupt: &Interrupt,
    ) -> Result<Vec<u8>, FetchError> {
        let mut script = Vec::new();
        let limit = limit.map_or(DOWNLOAD, |limit| limit.min(DOWNLOAD));
        self.transfer(url, limit, true, interrupt, |bytes| {
            script.extend_from_slice(bytes);
            if script.len() as u64 > LARGEST {
                return Err(FetchError::TooLarge(url.into()));
            }
            Ok(())
        })?;
        Ok(script)
    }

    /// Gives the body piece by piece to `take`. The network is read on another thread, so an
    /// interrupt does not wait for a server that sends nothing.
    fn transfer(
        &self,
        url: &str,
        limit: Duration,
        with_body: bool,
        interrupt: &Interrupt,
        mut take: impl FnMut(&[u8]) -> Result<(), FetchError>,
    ) -> Result<(), FetchError> {
        let (pieces, received) = sync_channel(4);
        let agent = self.0.clone();
        let agent = agent.map_err(|source| FetchError::Proxy { url: url.into(), source })?;
        let address = url.to_owned();
        thread::spawn(move || {
            let sent = get(&agent, &address, limit)
                .and_then(|body| if with_body { send(&address, body, &pieces) } else { Ok(()) });
            // Nobody listens once the download was given up.
            let _ = pieces.send(sent.map(|()| Vec::new()));
        });
        loop {
            if interrupt.is_raised() {
                return Err(FetchError::Interrupted);
            }
            match received.recv_timeout(Duration::from_millis(50)) {
                Ok(piece) => match piece? {
                    end if end.is_empty() => return Ok(()),
                    bytes => take(&bytes)?,
                },
                Err(RecvTimeoutError::Timeout) => {}
                Err(RecvTimeoutError::Disconnected) => {
                    let source = io::ErrorKind::UnexpectedEof.into();
                    return Err(FetchError::Broken { url: url.into(), source });
                }
            }
        }
    }
}

/// ureq looks a host up before it looks for an open connection to it. Here `names` is asked only for a
/// new connection, so a worker that has one to its Hub does not need the name server.
fn looking_up(config: Config, names: impl Resolver) -> Agent {
    let connector = Opening { names, connector: DefaultConnector::new() };
    Agent::with_parts(config, connector, Everywhere(UNRESOLVED))
}

const UNRESOLVED: SocketAddr = SocketAddr::new(IpAddr::V4(Ipv4Addr::UNSPECIFIED), 0);

#[derive(Debug)]
struct Opening<R> {
    names: R,
    connector: DefaultConnector,
}

impl<R: Resolver> Connector for Opening<R> {
    type Out = Box<dyn Transport>;

    fn connect(
        &self,
        details: &ConnectionDetails<'_>,
        chained: Option<()>,
    ) -> Result<Option<Self::Out>, ureq::Error> {
        let addrs = if details.addrs.first() == Some(&UNRESOLVED) {
            self.names.resolve(details.uri, details.config, details.timeout)?
        } else {
            details.addrs.clone()
        };
        let details = ConnectionDetails {
            addrs,
            resolver: &self.names,
            current_time: Arc::clone(&details.current_time),
            run_connector: Arc::clone(&details.run_connector),
            register_shutdown: Arc::clone(&details.register_shutdown),
            ..*details
        };
        self.connector.connect(&details, chained)
    }
}

#[derive(Debug)]
struct Everywhere(SocketAddr);

impl Resolver for Everywhere {
    fn resolve(
        &self,
        _: &Uri,
        _: &Config,
        _: NextTimeout,
    ) -> Result<ResolvedSocketAddrs, ureq::Error> {
        let mut addresses = self.empty();
        addresses.push(self.0);
        Ok(addresses)
    }
}

fn get(agent: &Agent, url: &str, limit: Duration) -> Result<Body, FetchError> {
    let is_https = url.get(..8).is_some_and(|scheme| scheme.eq_ignore_ascii_case("https://"));
    if !is_https {
        return Err(FetchError::NotHttps(url.into()));
    }
    let request = agent.get(url).config().timeout_global(Some(limit)).build();
    match request.call() {
        Ok(answer) if answer.status() == StatusCode::OK => Ok(answer.into_body()),
        Ok(answer) => Err(FetchError::Status { url: url.into(), status: answer.status() }),
        Err(ureq::Error::RequireHttpsOnly(_)) => Err(FetchError::Redirected(url.into())),
        Err(source) => Err(FetchError::Failed { url: url.into(), source }),
    }
}

type Piece = Result<Vec<u8>, FetchError>;

fn send(url: &str, body: Body, pieces: &SyncSender<Piece>) -> Result<(), FetchError> {
    let mut reader = body.into_reader();
    let mut buffer = vec![0; 64 * 1024];
    loop {
        let read = match reader.read(&mut buffer) {
            Ok(0) => return Ok(()),
            Ok(read) => read,
            Err(error) if error.kind() == io::ErrorKind::Interrupted => continue,
            Err(source) => return Err(FetchError::Broken { url: url.into(), source }),
        };
        let piece = buffer.get(..read).unwrap_or_default().to_vec();
        if pieces.send(Ok(piece)).is_err() {
            return Ok(());
        }
    }
}

/// The proxy for HTTPS. As for Go and curl, a name in `NO_PROXY` stands for its subdomains too, and
/// this machine is never asked through a proxy.
fn proxy(environment: &Environment) -> Result<Option<Proxy>, UnusableProxy> {
    let set = ["HTTPS_PROXY", "https_proxy"].into_iter().find_map(|name| {
        environment.get(name).filter(|value| !value.is_empty()).map(|value| (name, value))
    });
    let Some((variable, address)) = set else { return Ok(None) };
    let unusable = UnusableProxy(variable);
    let address = address.to_str().ok_or(unusable)?;
    let named = Proxy::new(address).map_err(|_| unusable)?;
    // As for Go, the proxy looks up the names, since this machine may not be able to.
    let is_socks5 = named.protocol() == ProxyProtocol::Socks5;
    let protocol = if is_socks5 { ProxyProtocol::Socks5h } else { named.protocol() };
    let mut proxy = Proxy::builder(protocol)
        .host(named.host())
        .port(named.port())
        .no_proxy("localhost")
        .no_proxy("127.*")
        .no_proxy("[::1]");
    if let Some(user) = named.username() {
        proxy = proxy.username(user);
    }
    if let Some(password) = named.password() {
        proxy = proxy.password(password);
    }
    let direct = environment.text(&["NO_PROXY", "no_proxy"]).unwrap_or_default();
    for name in direct.split(',').map(str::trim).filter(|name| !name.is_empty()) {
        let name = name.strip_suffix(":443").unwrap_or(name);
        if let Some(range) = in_range(name) {
            proxy = range.iter().fold(proxy, |proxy, part| proxy.no_proxy(part));
            continue;
        }
        proxy = proxy.no_proxy(name);
        if !name.starts_with(['.', '*']) {
            proxy = proxy.no_proxy(&format!(".{name}"));
        }
    }
    proxy.build().map(Some).map_err(|_| unusable)
}

/// The patterns of an IPv4 range such as `172.16.0.0/12`, since ureq compares the text of a host.
fn in_range(name: &str) -> Option<Vec<String>> {
    let (address, bits) = name.split_once('/')?;
    let (address, bits): (Ipv4Addr, u32) = (address.parse().ok()?, bits.parse().ok()?);
    let last = bits.saturating_sub(1) / 8;
    let octets = address.octets();
    let (known, rest) = octets.split_at_checked(last as usize)?;
    let free = 8 * (last + 1) - bits;
    let first = u32::from(*rest.first()?) >> free << free;
    let known = known.iter().map(|octet| format!("{octet}.")).collect::<String>();
    let end = if rest.len() == 1 { "" } else { ".*" };
    Some((first..first + (1 << free)).map(|octet| format!("{known}{octet}{end}")).collect())
}

#[cfg(test)]
mod tests {
    #![allow(clippy::unwrap_used)]

    use std::io::{BufRead, BufReader, Write};
    use std::net::{SocketAddr, TcpListener};
    use std::sync::Mutex;
    use std::sync::mpsc::{Receiver, channel};
    use std::thread;
    use std::time::Duration;

    use ureq::Agent;
    use ureq::config::Config;
    use ureq::http::Uri;
    use ureq::unversioned::resolver::{ResolvedSocketAddrs, Resolver};
    use ureq::unversioned::transport::NextTimeout;

    use super::{Http, in_range, looking_up};

    /// Answers a lookup with the next address, and fails without one.
    #[derive(Debug)]
    struct Names(Mutex<Receiver<SocketAddr>>);

    impl Resolver for Names {
        fn resolve(
            &self,
            _: &Uri,
            _: &Config,
            _: NextTimeout,
        ) -> Result<ResolvedSocketAddrs, ureq::Error> {
            let mut addresses = self.empty();
            let next = self.0.lock().unwrap().try_recv();
            addresses.push(next.map_err(|_| ureq::Error::HostNotFound)?);
            Ok(addresses)
        }
    }

    #[test]
    fn a_host_is_looked_up_only_for_a_new_connection() {
        let (names, asked) = channel();
        let config = Agent::config_builder().proxy(None).build();
        let http = Http(Ok(looking_up(config, Names(Mutex::new(asked)))));
        // The second server is where the host moved to.
        for _ in 0..2 {
            let listener = TcpListener::bind("127.0.0.1:0").unwrap();
            names.send(listener.local_addr().unwrap()).unwrap();
            let server = thread::spawn(move || {
                let mut stream = BufReader::new(listener.accept().unwrap().0);
                for _ in 0..3 {
                    while stream.read_line(&mut String::new()).unwrap() > "\r\n".len() {}
                    stream.get_mut().write_all(b"HTTP/1.1 200 OK\r\n\r\n").unwrap();
                }
            });
            for _ in 0..3 {
                http.head("http://localhost/", Duration::from_secs(10)).unwrap();
            }
            server.join().unwrap();
        }
    }

    #[test]
    fn a_range_becomes_the_beginnings_of_its_addresses() {
        assert_eq!(in_range("10.1.2.3/8").unwrap(), ["10.*"]);
        assert_eq!(
            in_range("172.16.0.0/14").unwrap(),
            ["172.16.*", "172.17.*", "172.18.*", "172.19.*"]
        );
        assert_eq!(in_range("192.168.7.0/24").unwrap(), ["192.168.7.*"]);
        assert_eq!(in_range("192.0.2.6/31").unwrap(), ["192.0.2.6", "192.0.2.7"]);
        assert_eq!(in_range("192.0.2.7/32").unwrap(), ["192.0.2.7"]);
        assert_eq!(in_range("0.0.0.0/0").unwrap().len(), 256);
        assert!(
            ["10.0.0.0/33", "10.0.0.0", "fd00::/8", "x/8"].iter().all(|no| in_range(no).is_none())
        );
    }
}
