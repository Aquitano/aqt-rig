use std::collections::BTreeMap;
use std::ffi::OsString;

use rig_config::{Os, SkillNames};
use rig_status::validate::{Problem, check};
use serde::Serialize;

use crate::command::Command;
use crate::outcome::{Answer, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct Profiles {}

impl Command for Profiles {
    const USAGE: &'static str = "profiles";
    const ABOUT: &'static str = "List the profiles rig.ts declares, and the default for each OS";
    const EXAMPLES: &'static str = "aqt-rig profiles";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let found = session.repo_to_read()?;
        let config = session.read_config(&found.repo.path)?;
        match config.profiles() {
            Ok(profiles) => {
                let named = profiles.map(|(name, os)| Named { name: name.into(), os });
                let default = config.defaults().clone();
                Ok(Box::new(Declared { profiles: named.collect(), default }))
            }
            Err(error) => match check(&config, SkillNames::Check) {
                problems if problems.is_empty() => Err(error.into()),
                problems => Ok(Box::new(Broken { problems })),
            },
        }
    }
}

#[derive(Serialize)]
struct Declared {
    profiles: Vec<Named>,
    default: BTreeMap<Os, String>,
}

#[derive(Serialize)]
struct Named {
    name: String,
    os: Os,
}

impl Outcome for Declared {
    fn tell(&self, screen: &mut Screen) {
        for Named { name, os } in &self.profiles {
            screen.info("profile", format!("{name}, for {os}"));
        }
        let mut defaults: Vec<_> =
            self.default.iter().map(|(os, name)| (os.name(), name)).collect();
        defaults.sort_unstable();
        for (os, name) in defaults {
            screen.info("default", format!("{name} for {os}"));
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::result(self)
    }
}

/// What is wrong with a config that gives no profiles, as `validate --json` lists it.
#[derive(Serialize)]
struct Broken {
    problems: Vec<Problem>,
}

impl Outcome for Broken {
    fn tell(&self, screen: &mut Screen) {
        self.problems.iter().for_each(|problem| screen.text(format!("{problem}\n")));
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::result(self)
    }

    fn end(&self) -> Result<Exit, Failure> {
        Ok(Exit::Failed)
    }
}
