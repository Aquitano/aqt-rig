use std::ffi::OsStr;
use std::path::PathBuf;
use std::time::Duration;

use rig_native::process::{Failure, Sink, Streams};

use crate::pins::Tool;
use crate::place::How;
use crate::tools::{TSCONFIG, Tools};

const LIMIT: Duration = Duration::from_mins(2);

/// Whether tsc may start the content mapper that `tsconfig.json` names.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Mapper {
    Refused,
    /// The caller checked that the only one is aqt-rig's own.
    Own,
}

/// What tsc printed: its diagnostics and the files it checked.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct TypeCheck {
    pub output: String,
    /// 0 when every type is right.
    pub code: i32,
}

#[derive(Debug, thiserror::Error)]
pub enum TypeCheckError {
    #[error("no tsc {} is on the tool path or in aqt-rig's state folder", Tool::TypeScript.version())]
    NotFound,
    #[error("tsc did not finish within {} minutes", LIMIT.as_secs() / 60)]
    Stopped,
    #[error("tsc: {0}")]
    NotRun(#[source] Failure),
}

impl Tools<'_> {
    pub fn has_typescript(&self) -> bool {
        self.typescript().is_some()
    }

    /// The first tsc on the tool path of the pinned version, else aqt-rig's own copy. Another version
    /// is passed over, so every machine gives one verdict on a commit.
    fn typescript(&self) -> Option<PathBuf> {
        let want = format!("Version {}", Tool::TypeScript.version());
        let path = self.place.path_then_tools(None);
        let mut programs = std::env::split_paths(&path)
            .filter_map(|folder| self.place.find("tsc", folder.as_os_str()));
        programs
            .find(|program| self.version(program, &path).is_ok_and(|version| version == want))
            .or_else(|| self.has_own(Tool::TypeScript).then(|| self.own(Tool::TypeScript)))
    }

    /// Checks the types of the repo. It writes nothing there, whatever `tsconfig.json` says.
    pub fn type_check(&self, mapper: Mapper) -> Result<TypeCheck, TypeCheckError> {
        let program = self.typescript().ok_or(TypeCheckError::NotFound)?;
        #[rustfmt::skip]
        let mut args = vec![
            "--project", TSCONFIG, "--noEmit", "--incremental", "false",
            "--composite", "false", "--pretty", "false", "--noCheck", "false", "--listFilesOnly", "false",
            "--explainFiles", "false", "--listFiles",
        ];
        match mapper {
            Mapper::Own => args.push("--runExternalCode"),
            Mapper::Refused => {}
        }
        let args: Vec<_> = args.iter().map(OsStr::new).collect();
        // The one it was found on, since a tsc of npm starts node from there.
        let path = self.place.path_then_tools(None);
        let variables = self.place.environment.with(&[
            ("PATH", &path),
            ("AQT_RIG_HOME", self.place.home.as_os_str()),
            ("AQT_RIG_MAPPER_ONCE", "1".as_ref()),
        ]);
        let streams = Streams { output: Sink::Merged, ..Streams::default() };
        let how = How { limit: Some(LIMIT), streams, capture: true };
        let (output, code) = match self.place.run(&program, &args, variables, how) {
            Ok(output) => (output, 0),
            Err(error) => match (error.code(), error.failure) {
                (Some(code), _) => (*error.output, code),
                (None, Failure::Deadline(_)) => return Err(TypeCheckError::Stopped),
                (None, failure) => return Err(TypeCheckError::NotRun(failure)),
            },
        };
        Ok(TypeCheck { output: String::from_utf8_lossy(&output.stdout.kept).into_owned(), code })
    }
}
