use std::fmt::{self, Display, Formatter};

use Tool::{Node, TypeScript, Varlock};

/// A program aqt-rig can download a pinned version of.
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub enum Tool {
    Varlock,
    TypeScript,
    Node,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Packing {
    TarGz,
    Zip,
}

/// One download of a release.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Asset {
    pub url: String,
    pub sha256: String,
    pub size: u64,
    pub packing: Packing,
    /// Where the unpacked download holds the program, with slashes.
    pub program: String,
}

/// The tool, the system it is for, how its release names that system, and the size and SHA-256 of the
/// download. The Go code has the same table until it goes, and a test compares the two.
///
/// The sums are those of each release's own checksum file: `checksums.txt` of Varlock, since its
/// `SHA256SUMS.txt` lists only the native helpers, and `SHASUMS256.txt` of Node. Those of TypeScript
/// are what GitHub lists for the release. Its Linux program is static, so it runs on musl too.
#[rustfmt::skip]
const PINS: [(Tool, &str, &str, u64, &str); 22] = [
    (Varlock, "linux/amd64", "varlock-linux-x64.tar.gz", 42_786_566, "46c8bc6bce98878afe70ec3bfe16c8b56cd48a41687ea5418c8ec88844c0d073"),
    (Varlock, "linux/arm64", "varlock-linux-arm64.tar.gz", 42_718_680, "900dfc310a8d94023bc74bfe034903fe5580ac69809740e5baf03b96998d9d71"),
    (Varlock, "linux-musl/amd64", "varlock-linux-musl-x64.tar.gz", 40_238_486, "abc643e6d53498984a8de3f4834a4526715aed4a71135eb9fa5c431ae14ab7f7"),
    (Varlock, "linux-musl/arm64", "varlock-linux-musl-arm64.tar.gz", 40_084_480, "85ec2c5e3e75582b9f55351eabc9211521f131932c41d1356801eea2971bfac3"),
    (Varlock, "darwin/amd64", "varlock-macos-x64.tar.gz", 33_871_366, "20c0615bf813b9fd546d4b846805d4b27c4175a092ad1d6e728e63c344b01791"),
    (Varlock, "darwin/arm64", "varlock-macos-arm64.tar.gz", 30_762_460, "7d75d56356537f12f7d52bc5f0a4318936e6d1699df3bc9c733825ad9de00d19"),
    (Varlock, "windows/amd64", "varlock-win-x64.zip", 42_299_246, "a53007f5840a2a2b30993688aed70f87f48e55775f9d9030c28b91cd27414759"),
    (TypeScript, "linux/amd64", "linux-x64", 11_185_715, "aebf2043dea481bfe914e5c5243c3cd988ab3b390a412340de0f96583938e866"),
    (TypeScript, "linux/arm64", "linux-arm64", 10_239_631, "4a04ab4ee5df406b2de7fa09e8c32bdb6992d759cb7d646e176e19bbd8f2d7ea"),
    (TypeScript, "linux-musl/amd64", "linux-x64", 11_185_715, "aebf2043dea481bfe914e5c5243c3cd988ab3b390a412340de0f96583938e866"),
    (TypeScript, "linux-musl/arm64", "linux-arm64", 10_239_631, "4a04ab4ee5df406b2de7fa09e8c32bdb6992d759cb7d646e176e19bbd8f2d7ea"),
    (TypeScript, "darwin/amd64", "darwin-x64", 11_622_209, "d1765962e9176fda231636bcf6e7b42ac0db538dcf52f01c93786a6cd27a1c60"),
    (TypeScript, "darwin/arm64", "darwin-arm64", 10_658_185, "2b7fe05be9042551561fe37c9e5e9056d2dd44682593e236246a99c45698e673"),
    (TypeScript, "windows/amd64", "win32-x64", 11_301_666, "8b337c0f12bdd65c6377bee8a9457e0f9ad5684d738601af0557de550f4b6b66"),
    (TypeScript, "windows/arm64", "win32-arm64", 10_252_489, "48b913856b0a9dc61c41e755db47c19b41d32b39eb07200617aee8ee173b4646"),
    (Node, "linux/amd64", "linux-x64", 63_855_950, "a7fa9204c3f21869de0e3e6658ad8fbd119ade99de373d5791c3b72a7f34341c"),
    (Node, "linux/arm64", "linux-arm64", 63_136_600, "206121672327663b8b41d73a3a72bd412f4e5d336aad55cbdb3abe4af06787c7"),
    (Node, "linux-musl/amd64", "linux-x64-musl", 62_538_603, "aa2362a7060d38d68e42eec92b6044117a447b1435053d0d7a732584520fc75f"),
    (Node, "darwin/amd64", "darwin-x64", 59_814_130, "beb83702da2b17cef03a9b714ece776ccdc4cc424c21d6403e4f5d12d9a74ce8"),
    (Node, "darwin/arm64", "darwin-arm64", 58_318_372, "1c65aaa7d4f1a86e3448f09c536ea45f6e23e2ef472390eee080e9a8deb9a1fe"),
    (Node, "windows/amd64", "win-x64", 41_097_160, "3a86e25cddbf8d669289f91130c59ba6b0d4a0f4726a5a1d85f26ea50806920c"),
    (Node, "windows/arm64", "win-arm64", 36_824_372, "0ac064b041fe012ca8f95ee97f021f1d9538bb01b891d069a26a1874d1a17c20"),
];

impl Tool {
    pub const ALL: [Self; 3] = [Varlock, TypeScript, Node];

    pub fn name(self) -> &'static str {
        match self {
            Varlock => "varlock",
            TypeScript => "typescript",
            Node => "node",
        }
    }

    pub fn version(self) -> &'static str {
        match self {
            Varlock => "1.25.0",
            TypeScript => "7.1.2",
            Node => "26.14.0",
        }
    }

    /// The download for a system and processor as Go names them, such as `linux-musl/arm64`.
    pub fn download_for(self, platform: &str) -> Option<Asset> {
        let pin = PINS.iter().find(|(tool, on, ..)| *tool == self && *on == platform);
        pin.map(|(_, on, name, size, sha256)| {
            self.asset(name, on.starts_with("windows/"), *size, sha256)
        })
    }

    fn asset(self, name: &str, for_windows: bool, size: u64, sha256: &str) -> Asset {
        let version = self.version();
        let exe = if for_windows { ".exe" } else { "" };
        let (url, program) = match self {
            Varlock => (
                format!(
                    "https://github.com/dmno-dev/varlock/releases/download/varlock%40{version}/{name}"
                ),
                format!("varlock{exe}"),
            ),
            TypeScript => (
                format!(
                    "https://github.com/microsoft/TypeScript/releases/download/v{version}/typescript-{name}.tgz"
                ),
                format!("package/lib/tsc{exe}"),
            ),
            Node => {
                let folder = format!("node-v{version}-{name}");
                let (ending, program) =
                    if for_windows { ("zip", "node.exe") } else { ("tar.gz", "bin/node") };
                (
                    format!("https://nodejs.org/dist/v{version}/{folder}.{ending}"),
                    format!("{folder}/{program}"),
                )
            }
        };
        let packing = if url.ends_with(".zip") { Packing::Zip } else { Packing::TarGz };
        Asset { url, sha256: sha256.into(), size, packing, program }
    }
}

impl Display for Tool {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        write!(f, "{} {}", self.name(), self.version())
    }
}

/// The system and processor this program runs on, as [`Tool::download_for`] takes them.
pub fn platform() -> String {
    let system = match std::env::consts::OS {
        "macos" => "darwin",
        "linux" if runs_on_musl() => "linux-musl",
        other => other,
    };
    let processor = match std::env::consts::ARCH {
        "x86_64" => "amd64",
        "aarch64" => "arm64",
        other => other,
    };
    format!("{system}/{processor}")
}

/// Whether the system's own programs run on musl, as on Alpine. The files of a loader alone mislead:
/// a system of glibc can have musl installed beside it. A static shell names no loader, so `ls` is
/// asked after it.
fn runs_on_musl() -> bool {
    let loader = ["/bin/sh", "/bin/ls"].into_iter().find_map(loader_of);
    loader.is_some_and(|loader| is_musl(&loader))
}

fn is_musl(loader: &str) -> bool {
    loader.rsplit('/').next().is_some_and(|name| name.contains("ld-musl"))
}

/// The loader an ELF program names.
#[cfg(target_os = "linux")]
fn loader_of(program: &str) -> Option<String> {
    use object::read::elf::{ElfFile64, ProgramHeader};

    let data = std::fs::read(program).ok()?;
    let elf = ElfFile64::<object::Endianness>::parse(&*data).ok()?;
    let headers = elf.elf_program_headers().iter();
    let loader =
        headers.flat_map(|header| header.interpreter(elf.endian(), &*data)).flatten().next()?;
    Some(String::from_utf8_lossy(loader).into_owned())
}

#[cfg(not(target_os = "linux"))]
fn loader_of(_: &str) -> Option<String> {
    None
}

#[cfg(test)]
mod tests {
    #[test]
    fn the_loader_tells_musl_from_glibc() {
        assert!(super::is_musl("/lib/ld-musl-x86_64.so.1"));
        assert!(!super::is_musl("/lib64/ld-linux-x86-64.so.2"));
        assert!(!super::is_musl("/opt/ld-musl/ld-linux-aarch64.so.1"));
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn the_shell_of_this_system_or_its_ls_names_a_loader() {
        let loader = ["/bin/sh", "/bin/ls"].into_iter().find_map(super::loader_of);
        assert!(loader.is_some_and(|loader| loader.contains("ld-")));
    }
}
