use std::ffi::OsString;

use rig_apply::Level;
use rig_config::{PinCheck, shell_path};
use rig_status::validate::{EditorTypes, Report, run};
use rig_sync::Git;
use rig_tools::Tools;

use crate::command::Command;
use crate::commands::host;
use crate::editor;
use crate::library::{Standing, standing};
use crate::outcome::{Answer, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct Validate {
    #[arg(long, help = "exit 3 if TypeScript was skipped and no problems were found")]
    require_types: bool,
}

impl Command for Validate {
    const USAGE: &'static str = "validate";
    const ABOUT: &'static str = "Check the config and refresh editor types in a repo you chose";
    const DETAILS: &'static str = "Run rig.ts in aqt-rig's sandbox and check the config. In a repo you chose, validate also writes .rig/aqt-rig.ts and runs Varlock, git and tsc. In a repo it only found in the current folder, it skips these steps and a check without a problem ends partial with exit code 3.";
    const EXAMPLES: &'static str = "aqt-rig validate\naqt-rig --repo . validate --require-types";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let found = session.repo_to_read()?;
        let place = session.place(found.repo);
        let repo = &place.repo.path;
        let is_chosen = place.repo.is_chosen();
        let written = if is_chosen && editor::has_settings(repo) {
            editor::refresh(&place, &session.machine.mapper)
        } else {
            Ok(editor::Written::default())
        };
        session.go_on()?;
        let config = session.read_config(repo)?;
        let written = written.map_err(Failure::new)?;
        let types =
            EditorTypes { untyped: written.untyped.as_ref(), mapper: written.mapper.as_deref() };
        let checkout = Git::new(repo.clone(), config.rig.sync.branch.clone(), None);
        let checked = run(&config, &Tools::new(&place), &checkout, &types);
        session.go_on()?;
        let mut report = checked.map_err(Failure::new)?;
        report.problems.extend(host::problem(session, repo));
        let partial = if !is_chosen {
            let flag = shell_path(&repo.to_string_lossy());
            Some(format!(
                "aqt-rig only found this repo in the current folder, so Varlock, git and tsc did not run; --repo {flag} runs them"
            ))
        } else if self.require_types && report.types_unchecked.is_some() {
            Some("the required TypeScript check did not run".into())
        } else {
            None
        };
        let pin = PinCheck::new(config.rig.pin.clone(), session.release());
        let pin = pin
            .why_held()
            .map(|why| format!("this machine differs from the pin: {why}"))
            .or_else(|| pin.dev_warning());
        let copies = standing(repo, session.release_name()).unwrap_or_default();
        let stale = copies.iter().filter(|copy| match copy.state {
            Standing::Behind | Standing::Edited | Standing::EditedAndBehind => true,
            Standing::Current | Standing::Unknown => false,
        });
        let modules = stale.map(ToString::to_string).collect();
        Ok(Box::new(Validated { report, partial, pin, modules }))
    }
}

struct Validated {
    report: Report,
    /// What was left out of the check, so no problem does not say that there is none.
    partial: Option<String>,
    pin: Option<String>,
    /// The copies of library modules that are edited or behind.
    modules: Vec<String>,
}

impl Outcome for Validated {
    fn tell(&self, screen: &mut Screen) {
        let Self { report, partial, pin, modules } = self;
        let notes = [
            ("values", &report.values_unchecked),
            ("types", &report.types_unchecked),
            ("pin", pin),
        ];
        for (label, note) in notes {
            note.iter().for_each(|note| screen.note(Level::Warn, label, note));
        }
        modules.iter().for_each(|module| screen.note(Level::Warn, "modules", module));
        match partial {
            _ if !report.problems.is_empty() => {
                report.problems.iter().for_each(|problem| screen.text(format!("{problem}\n")));
            }
            Some(partial) => {
                screen.warn("partial", format!("no problems found in what ran, but {partial}"));
            }
            None => screen.ok("valid", "no problems found"),
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::document(&self.report.problems)
    }

    fn end(&self) -> Result<Exit, Failure> {
        Ok(if !self.report.problems.is_empty() {
            Exit::Failed
        } else if self.partial.is_some() {
            Exit::NeedsYou
        } else {
            Exit::Done
        })
    }
}
