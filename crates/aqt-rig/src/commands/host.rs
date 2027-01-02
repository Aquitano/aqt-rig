//! Commands for the machine below the home folder, which the `hosts` of `rig.ts` declare.

use std::ffi::OsString;
use std::path::Path;

use rig_config::{Config, DeclaredHost, ENTRY_FILE, Problem};
use rig_host::{Changes, Host, Hosts, Resource};
use serde_json::json;

use crate::command::{Command, Operands};
use crate::outcome::{Answer, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[cfg(target_os = "linux")]
mod machine;
#[cfg(target_os = "linux")]
pub use machine::{json as status_json, summary};

/// Reads the hosts of a repo.
pub fn read(session: &Session<'_>, repo: &Path) -> Result<Hosts, Failure> {
    let built = session.build_plan(repo).map_err(Failure::new)?;
    Hosts::read(repo, built).map_err(Failure::new)
}

/// What is wrong with the hosts of a repo whose `rig.ts` builds.
pub fn problem(session: &Session<'_>, repo: &Path) -> Option<Problem> {
    let error = Hosts::read(repo, session.build_plan(repo).ok()?).err()?;
    Some(Problem::new(ENTRY_FILE, 0, error.to_string()))
}

/// What a home folder's run has to say about the part of this machine that only root sets up.
pub fn note(config: &Config, profile: &str) -> Option<String> {
    let needs_root = || config.system_of(profile).join(", ");
    match config.host() {
        Some(DeclaredHost { name, profile: Some(own) }) if own != profile => Some(format!(
            "{ENTRY_FILE} builds {name} on profile {own}, and this home folder uses {profile}; root goes by {own}"
        )),
        Some(DeclaredHost { name, .. }) if !is_set_up() => Some(format!(
            "{ENTRY_FILE} has system modules for {name} too; sudo aqt-rig host setup <url of the repo> starts them"
        )),
        None if !config.system_of(profile).is_empty() => Some(format!(
            "profile {profile} also has system modules ({}), which apply only to a machine under hosts in {ENTRY_FILE}",
            needs_root()
        )),
        Some(_) | None => None,
    }
}

fn is_set_up() -> bool {
    #[cfg(target_os = "linux")]
    return summary().is_some();
    #[cfg(not(target_os = "linux"))]
    false
}

#[derive(clap::Args)]
pub struct List {}

impl Command for List {
    const USAGE: &'static str = "list";
    const ABOUT: &'static str =
        "Show the hosts of rig.ts, their system modules and which changes wait";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let repo = session.repo_to_read()?.repo.path;
        let hosts = read(session, &repo)?;
        if hosts.machines.is_empty() {
            return Err(Failure::new(format!("{ENTRY_FILE} declares no hosts")));
        }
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
            let Host { user, distro, profile, modules } = host;
            let on = profile.as_ref().map(|profile| format!(", profile {profile}"));
            screen.text(format!("{name} ({distro}, user {user}{})\n", on.unwrap_or_default()));
            for module in modules {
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
            json!({ "name": name, "distro": host.distro, "user": host.user, "profile": host.profile, "modules": modules.collect::<Vec<_>>() })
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
    const ABOUT: &'static str = "Have this Linux machine follow its entry under hosts in rig.ts";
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
