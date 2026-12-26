use std::fs::{self, File, OpenOptions};
use std::io::{self, Read};
use std::path::Path;

use flate2::read::GzDecoder;
use zip::ZipArchive;

use crate::pins::Packing;

#[derive(Debug, thiserror::Error)]
pub enum UnpackError {
    #[error("the download holds {0:?}, which is outside its folder")]
    Outside(String),
    #[error("the download holds {0:?}, which is neither a file nor a folder")]
    Special(String),
    #[error("the download holds no {0}")]
    NoProgram(String),
    #[error("unpack the download: {0}")]
    Zip(#[from] zip::result::ZipError),
    #[error("unpack the download: {0}")]
    Io(#[from] io::Error),
}

/// Unpacks a download into the folder `into`, where it must hold `program`, a slash path. Links, such
/// as `bin/npm` of Node, are passed over, so none can point outside the folder.
pub fn unpack(
    download: &Path,
    packing: Packing,
    into: &Path,
    program: &str,
) -> Result<(), UnpackError> {
    let download = File::open(download)?;
    match packing {
        Packing::TarGz => untar(download, into)?,
        Packing::Zip => unzip(download, into)?,
    }
    let unpacked = into.join(program);
    if !fs::metadata(&unpacked).is_ok_and(|info| info.is_file()) {
        return Err(UnpackError::NoProgram(program.into()));
    }
    #[cfg(unix)]
    fs::set_permissions(&unpacked, std::os::unix::fs::PermissionsExt::from_mode(0o755))?;
    Ok(())
}

fn untar(download: File, into: &Path) -> Result<(), UnpackError> {
    let mut archive = tar::Archive::new(GzDecoder::new(download));
    for entry in archive.entries()? {
        let mut entry = entry?;
        let name = entry.path_bytes().into_owned();
        let mode = entry.header().mode()?;
        let kind = entry.header().entry_type();
        if kind.is_dir() {
            place(into, &name, None, mode)?;
        } else if kind.is_file() {
            place(into, &name, Some(&mut entry), mode)?;
        } else if !kind.is_symlink() && !kind.is_hard_link() {
            return Err(UnpackError::Special(String::from_utf8_lossy(&name).into()));
        }
    }
    Ok(())
}

fn unzip(download: File, into: &Path) -> Result<(), UnpackError> {
    const KIND: u32 = 0o170_000;
    const REGULAR: u32 = 0o100_000;
    const FOLDER: u32 = 0o040_000;
    let mut archive = ZipArchive::new(download)?;
    for index in 0..archive.len() {
        let mut entry = archive.by_index(index)?;
        let name = entry.name_raw().to_vec();
        let mode = entry.unix_mode().unwrap_or(0o644);
        if entry.is_symlink() {
            continue;
        }
        if entry.is_dir() || mode & KIND == FOLDER {
            place(into, &name, None, mode)?;
        } else if [0, REGULAR].contains(&(mode & KIND)) {
            place(into, &name, Some(&mut entry), mode)?;
        } else {
            return Err(UnpackError::Special(String::from_utf8_lossy(&name).into()));
        }
    }
    Ok(())
}

/// Writes one entry with its permissions, which an app bundle of macOS needs. Without `from` it is a
/// folder.
fn place(
    into: &Path,
    name: &[u8],
    from: Option<&mut dyn Read>,
    mode: u32,
) -> Result<(), UnpackError> {
    let outside = || UnpackError::Outside(String::from_utf8_lossy(name).into());
    let inside = inside(name).ok_or_else(outside)?;
    if inside.is_empty() {
        return Ok(());
    }
    let target = into.join(inside.join("/"));
    let Some(from) = from else { return Ok(make_folder(&target)?) };
    make_folder(target.parent().unwrap_or(into))?;
    let mut options = OpenOptions::new();
    options.write(true).create_new(true);
    #[cfg(unix)]
    std::os::unix::fs::OpenOptionsExt::mode(&mut options, mode & 0o777);
    #[cfg(windows)]
    let _ = mode;
    io::copy(from, &mut options.open(target)?)?;
    Ok(())
}

fn make_folder(folder: &Path) -> io::Result<()> {
    let mut builder = fs::DirBuilder::new();
    builder.recursive(true);
    #[cfg(unix)]
    std::os::unix::fs::DirBuilderExt::mode(&mut builder, 0o750);
    builder.create(folder)
}

/// The names of a slash path that stays in the folder it is taken from, on every system.
fn inside(name: &[u8]) -> Option<Vec<&str>> {
    let name = std::str::from_utf8(name).ok()?;
    if name.starts_with('/') {
        return None;
    }
    let mut names = Vec::new();
    for part in name.split('/') {
        match part {
            "" | "." => {}
            ".." => {
                names.pop()?;
            }
            part => names.push(part),
        }
    }
    let plain = names.iter().all(|name| !name.contains(['\\', ':', '\0']));
    plain.then_some(names)
}
