use std::fmt;
use std::path::PathBuf;

/// One problem in a config file.
#[derive(Clone, Debug, PartialEq, Eq, PartialOrd, Ord, serde::Serialize)]
pub struct Problem {
    /// The file as a slash path in the repo, or the whole path of one outside it.
    #[serde(rename = "file")]
    pub path: String,
    /// From 1, or 0 for a problem of the whole file.
    pub line: u32,
    pub message: String,
}

impl Problem {
    pub fn new(path: impl Into<String>, line: u32, message: impl Into<String>) -> Self {
        Self { path: path.into(), line, message: message.into() }
    }
}

impl fmt::Display for Problem {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self.line {
            0 => write!(f, "{}: {}", self.path, self.message),
            line => write!(f, "{}:{line}: {}", self.path, self.message),
        }
    }
}

/// Every problem found, in the order it was found. Its text is the first one and how many follow.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Problems(pub Vec<Problem>);

impl Problems {
    pub fn is_empty(&self) -> bool {
        self.0.is_empty()
    }

    /// Adds a problem unless it is there, since every profile that calls a module finds the same.
    pub(crate) fn add_once(&mut self, problem: Problem) {
        if !self.0.contains(&problem) {
            self.0.push(problem);
        }
    }

    /// `value` when there is no problem.
    pub fn or<T>(self, value: T) -> Result<T, Self> {
        if self.is_empty() { Ok(value) } else { Err(self) }
    }
}

impl fmt::Display for Problems {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self.0.as_slice() {
            [] => Ok(()),
            [only] => only.fmt(f),
            [first, more @ ..] => {
                write!(f, "{first} (and {} more; aqt-rig validate lists them)", more.len())
            }
        }
    }
}

impl std::error::Error for Problems {}

/// Why a command cannot use the config.
#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
pub enum ConfigError {
    #[error(transparent)]
    Problems(#[from] Problems),
    /// The profile a machine should use is not declared, or no longer.
    #[error("{0}")]
    UnknownProfile(Problem),
    #[error("{} has no rig.yaml, so it is no config repository", .0.display())]
    NoRigFile(PathBuf),
    #[error("no profile is chosen, so no skills are linked")]
    NoProfileForSkills,
    #[error("profile {0} does not exist, so no skills are linked")]
    UnknownProfileForSkills(String),
}

impl From<Problem> for ConfigError {
    fn from(problem: Problem) -> Self {
        Self::Problems(Problems(vec![problem]))
    }
}
