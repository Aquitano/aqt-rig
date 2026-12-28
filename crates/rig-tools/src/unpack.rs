use std::fs::{self, File};
use std::io;
use std::path::Path;

use flate2::read::GzDecoder;
use zip::ZipArchive;

use crate::pins::Packing;

#[derive(Debug, thiserror::Error)]
pub enum UnpackError {
    #[error("the download holds no {0}")]
    NoProgram(String),
    #[error("unpack the download: {0}")]
    Zip(#[from] zip::result::ZipError),
    #[error("unpack the download: {0}")]
    Io(#[from] io::Error),
}

/// Unpacks a download into the folder `into`, where it must hold `program`, a slash path.
pub fn unpack(
    download: &Path,
    packing: Packing,
    into: &Path,
    program: &str,
) -> Result<(), UnpackError> {
    let download = File::open(download)?;
    match packing {
        Packing::TarGz => tar::Archive::new(GzDecoder::new(download)).unpack(into)?,
        Packing::Zip => ZipArchive::new(download)?.extract(into)?,
    }
    let unpacked = into.join(program);
    if !fs::metadata(&unpacked).is_ok_and(|info| info.is_file()) {
        return Err(UnpackError::NoProgram(program.into()));
    }
    #[cfg(unix)]
    fs::set_permissions(&unpacked, std::os::unix::fs::PermissionsExt::from_mode(0o755))?;
    Ok(())
}
