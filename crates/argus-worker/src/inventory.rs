//! Which instructions and skills the agents of this machine have, by their Git blob hashes.

use std::collections::BTreeMap;
use std::fs::{self, File};
use std::io::{self, Read};
use std::path::{Path, PathBuf};

use rig_worker::Agent;
use rig_worker::protocol::{Inventory, Skill, label};
use sha1::{Digest, Sha1};

use crate::Log;
use crate::host::Allowed;

const MOST_SKILLS: usize = 2500;

#[derive(Debug, thiserror::Error)]
pub enum InventoryError {
    #[error("read {path}: {source}")]
    Read { path: PathBuf, source: io::Error },
    #[error("{0} is not a regular file")]
    NotAFile(PathBuf),
    #[error("more than {MOST_SKILLS} skills for {0}")]
    TooMany(String),
    #[error("reading the agent files took too long")]
    OutOfTime,
}

pub fn observe(
    agents: &BTreeMap<String, Agent>,
    allowed: &Allowed,
    log: &Log,
) -> Result<Vec<Inventory>, InventoryError> {
    let of = |(id, agent): (&String, &Agent)| {
        Ok(Inventory {
            agent: id.clone(),
            instructions: blob(&agent.instructions, allowed)?,
            skills: skills(id, &agent.skills, allowed, log)?,
        })
    };
    agents.iter().map(of).collect()
}

fn skills(
    agent: &str,
    folder: &Path,
    allowed: &Allowed,
    log: &Log,
) -> Result<Vec<Skill>, InventoryError> {
    let failed = |source| InventoryError::Read { path: folder.into(), source };
    let entries = match fs::read_dir(folder) {
        Err(error) if error.kind() == io::ErrorKind::NotFound => return Ok(Vec::new()),
        entries => entries.map_err(failed)?,
    };
    let mut skills = Vec::new();
    for entry in entries {
        let entry = entry.map_err(failed)?;
        let kind = entry.file_type().map_err(failed)?;
        if !kind.is_dir() && !kind.is_symlink() {
            continue;
        }
        let Some(hash) = blob(&entry.path().join("SKILL.md"), allowed)? else { continue };
        let name = entry.file_name().to_string_lossy().into_owned();
        if !label(&name).fits {
            log(&format!(
                "skip skill {name:?} of {agent}: the hub takes a name of 1 to 200 characters"
            ));
            continue;
        }
        skills.push(Skill { name, hash });
        if skills.len() > MOST_SKILLS {
            return Err(InventoryError::TooMany(agent.into()));
        }
    }
    skills.sort_unstable_by(|a, b| a.name.cmp(&b.name));
    Ok(skills)
}

/// What `git hash-object` says of a file, `None` when it is missing.
fn blob(path: &Path, allowed: &Allowed) -> Result<Option<String>, InventoryError> {
    let failed = |source| InventoryError::Read { path: path.into(), source };
    let info = match fs::metadata(path) {
        Err(error) if error.kind() == io::ErrorKind::NotFound => return Ok(None),
        info => info.map_err(failed)?,
    };
    // Opening a pipe would wait for someone who writes to it.
    if !info.is_file() {
        return Err(InventoryError::NotAFile(path.into()));
    }
    let mut sum = Sha1::new_with_prefix(format!("blob {}\0", info.len()));
    let mut file = File::open(path).map_err(failed)?.take(info.len());
    let mut buffer = [0; 32 << 10];
    let mut read = 0;
    loop {
        if allowed.left().is_zero() || allowed.interrupt.is_raised() {
            return Err(InventoryError::OutOfTime);
        }
        match file.read(&mut buffer) {
            Ok(0) if read == info.len() => break,
            Ok(0) => return Err(failed(io::ErrorKind::UnexpectedEof.into())),
            Ok(more) => {
                sum.update(&buffer[..more]);
                read += more as u64;
            }
            Err(error) if error.kind() == io::ErrorKind::Interrupted => {}
            Err(error) => return Err(failed(error)),
        }
    }
    Ok(Some(sum.finalize().iter().map(|byte| format!("{byte:02x}")).collect()))
}
