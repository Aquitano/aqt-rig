//! Commands for the machine below the home folder, which `hosts.ts` declares.

use std::ffi::OsString;
use std::path::Path;
use std::sync::Arc;

use rig_config::Problem;
use rig_host::{Changes, Hosts, HostsError, Resource};
use rig_script::{HOSTS, Limits};
use serde_json::json;

use crate::command::{Command, Operands};
use crate::outcome::{Answer, Failure, Json, Outcome};
use crate::screen::{Screen, print};
use crate::session::Session;

#[cfg(target_os = "linux")]
mod machine;
#[cfg(target_os = "linux")]
pub use machine::{json as status_json, summary};

/// Reads the machines of a repo.
pub fn read(session: &Session<'_>, repo: &Path) -> Result<Hosts, HostsError> {
    let limits = Limits { stop: Arc::clone(session.machine.interrupt.flag()), ..Limits::default() };
    let errors = &session.machine.streams.err;
    Hosts::read(repo, &limits, &mut |line| print(errors, &format!("{line}\n")))
}

/// What is wrong with the machines of a repo, if it declares any.
pub fn problem(session: &Session<'_>, repo: &Path) -> Option<Problem> {
    if !Hosts::are_in(repo) {
        return None;
    }
    let error = read(session, repo).err()?;
    if let HostsError::Build(error) = &error
        && let Some(problem) = &error.problem
        && !problem.message.is_empty()
    {
        return Some(Problem::new(&problem.file, problem.line, &problem.message));
    }
    Some(Problem::new(HOSTS, 0, error.to_string()))
}

#[derive(clap::Args)]
pub struct List {}

impl Command for List {
    const USAGE: &'static str = "list";
    const ABOUT: &'static str =
        "Show the machines of hosts.ts, their modules and which changes wait";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let repo = session.repo_to_read()?.repo.path;
        if !Hosts::are_in(&repo) {
            return Err(Failure::new(format!(
                "{} declares no machine: it has no {HOSTS}",
                repo.display()
            )));
        }
        let hosts = read(session, &repo).map_err(Failure::new)?;
        Ok(Box::new(Listed(hosts)))
    }
}

struct Listed(Hosts);

fn described(resource: &Resource) -> String {
    match resource {
        Resource::Packages(packages) => {
            format!("install {}", packages.keys().map(String::as_str).collect::<Vec<_>>().join(" "))
        }
        Resource::File(file) => format!("write {}", file.path),
        Resource::Step(step) => step.name.clone(),
    }
}

fn named(changes: Changes) -> &'static str {
    match changes {
        Changes::Auto => "auto",
        Changes::Hold => "hold",
    }
}

impl Outcome for Listed {
    fn tell(&self, screen: &mut Screen) {
        for (name, host) in &self.0.machines {
            screen.text(format!("{name} (user {})\n", host.user));
            for module in &host.modules {
                screen.text(format!("  {}  {}\n", named(module.changes), module.name));
                for resource in &module.resources {
                    screen.text(format!("          {}\n", described(resource)));
                }
            }
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        let machines = self.0.machines.iter().map(|(name, host)| {
            let modules = host.modules.iter().map(|module| {
                let resources: Vec<_> = module.resources.iter().map(described).collect();
                json!({ "name": module.name, "changes": module.changes, "resources": resources })
            });
            json!({ "name": name, "user": host.user, "modules": modules.collect::<Vec<_>>() })
        });
        Ok(Json::Result(json!({ "machines": machines.collect::<Vec<_>>() })))
    }
}

/// What a command of the machine itself needs.
#[cfg_attr(not(target_os = "linux"), expect(dead_code, reason = "only Linux runs them"))]
enum Task {
    Setup { url: Option<String>, branch: Option<String>, signers: Option<std::path::PathBuf> },
    Plan,
    Sync,
    Apply(Vec<String>),
    Status,
}

fn on_machine(session: &mut Session<'_>, task: Task) -> Answer {
    #[cfg(target_os = "linux")]
    return machine::run(session, task)
        .map(|exit| Box::new(crate::outcome::Told(exit)) as Box<dyn Outcome>);
    #[cfg(not(target_os = "linux"))]
    {
        let (_, _) = (session, task);
        Err(Failure::usage("only a Linux machine runs this, for itself"))
    }
}

fn texts(operands: Vec<OsString>) -> Result<Vec<String>, Failure> {
    let text = |operand: OsString| {
        operand.into_string().map_err(|operand| {
            Failure::usage(format!("{} is no plain text", operand.to_string_lossy()))
        })
    };
    operands.into_iter().map(text).collect()
}

#[derive(clap::Args)]
pub struct Setup {
    #[arg(
        long,
        value_name = "file",
        help = "take in only commits that an SSH key in this allowed signers file signed; it is copied to /etc/aqt-rig/allowed_signers"
    )]
    signers: Option<std::path::PathBuf>,
    #[arg(long, value_name = "name", help = "the branch to follow (default: main)")]
    branch: Option<String>,
}

impl Command for Setup {
    const USAGE: &'static str = "setup [<url>]";
    const ABOUT: &'static str = "Have this Linux machine follow its entry in hosts.ts";
    const DETAILS: &'static str = "Installs this aqt-rig as /usr/local/bin/aqt-rig, takes in the newest commit of the branch, and turns on an hourly check. Nothing else of the machine changes until you run aqt-rig host apply. Run it again without a URL to install a newer aqt-rig.";
    const EXAMPLES: &'static str = "sudo aqt-rig host setup https://github.com/you/dotfiles";
    const OPERANDS: Operands = Operands::AtMost(1);

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let url = texts(operands)?.pop();
        on_machine(session, Task::Setup { url, branch: self.branch, signers: self.signers })
    }
}

#[derive(clap::Args)]
pub struct Plan {}

impl Command for Plan {
    const USAGE: &'static str = "plan";
    const ABOUT: &'static str = "Show what differs on this machine, and change nothing";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        on_machine(session, Task::Plan)
    }
}

#[derive(clap::Args)]
pub struct Sync {}

impl Command for Sync {
    const USAGE: &'static str = "sync";
    const ABOUT: &'static str =
        "Take in the newest commit and apply what need not wait, as the hourly check does";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        on_machine(session, Task::Sync)
    }
}

#[derive(clap::Args)]
pub struct Apply {}

impl Command for Apply {
    const USAGE: &'static str = "apply [<module>...]";
    const ABOUT: &'static str =
        "Apply what need not wait to this machine, or the modules you name with what waits in them";
    const DETAILS: &'static str = "Without a module, it applies what the hourly check may apply, and from the first time on that check does so by itself. What waits is applied only when you name its module. It works on the commit this machine follows already; run aqt-rig host sync first to take in a newer one.";
    const EXAMPLES: &'static str = "sudo aqt-rig host apply docker";
    const OPERANDS: Operands = Operands::Any;

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        on_machine(session, Task::Apply(texts(operands)?))
    }
}

#[derive(clap::Args)]
pub struct Status {}

impl Command for Status {
    const USAGE: &'static str = "status";
    const ABOUT: &'static str =
        "Show which commit this machine follows, what waits and what failed";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        on_machine(session, Task::Status)
    }
}
