//! The tools of a repo that aqt-rig can download: which of them this machine lacks, and whether to
//! install them.

use std::io;

use rig_system::{NodeError, NodeSearch, has_extension};
use rig_tools::{Tool, Tools, platform};

use crate::outcome::Failure;
use crate::session::Session;

/// What `--install-tools` says to do about a missing tool.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Policy {
    /// Only at a terminal.
    Ask,
    Auto,
    Never,
}

impl Policy {
    /// Reads the value of `--install-tools`, whose default an empty one takes.
    pub fn read(text: &str) -> Result<Self, String> {
        match text {
            "" | "ask" => Ok(Self::Ask),
            "auto" => Ok(Self::Auto),
            "never" => Ok(Self::Never),
            _ => Err(format!("--install-tools: {text} is none of ask, auto, never")),
        }
    }
}

impl Session<'_> {
    /// The tools that the repo needs and this machine lacks. A machine that turned extensions off needs
    /// no Node.
    pub fn missing_tools(
        &self,
        tools: &Tools<'_>,
        extensions_off: bool,
    ) -> Result<Vec<Tool>, Failure> {
        let programs = self.programs(&self.machine.interrupt)?;
        let has_download = (self.machine.download)(Tool::Node).is_some();
        let own = has_download.then(|| tools.own(Tool::Node));
        let folder = self.state();
        let place = tools.place();
        let node = NodeSearch {
            programs: &*programs,
            folder: &folder,
            home: &self.home,
            repo: &place.repo.path,
            own: own.as_deref(),
        };
        let lacks_node = || -> Result<bool, String> {
            if extensions_off || !has_extension(&place.repo.path).map_err(|e| e.to_string())? {
                return Ok(false);
            }
            match node.find() {
                Ok(_) => Ok(false),
                Err(NodeError::None { .. }) => Ok(true),
                Err(error @ (NodeError::Interrupted | NodeError::Io { .. })) => {
                    Err(error.to_string())
                }
            }
        };
        let (varlock, typescript, node) = std::thread::scope(|threads| {
            let varlock = threads.spawn(|| tools.needs(Tool::Varlock) && !tools.has_varlock());
            let typescript =
                threads.spawn(|| tools.needs(Tool::TypeScript) && !tools.has_typescript());
            let node = lacks_node();
            (joined(varlock), joined(typescript), node)
        });
        self.go_on()?;
        let found = [
            (Tool::Varlock, varlock),
            (Tool::TypeScript, typescript),
            (Tool::Node, node.map_err(Failure::new)?),
        ];
        Ok(found.into_iter().filter_map(|(tool, lacks)| lacks.then_some(tool)).collect())
    }

    /// Installs what the policy allows and gives the tools that are still missing. One that cannot be
    /// installed is a warning, so the command goes on without it. `retry` says how to download what
    /// the policy left out.
    pub fn install_tools(
        &mut self,
        tools: &Tools<'_>,
        policy: Policy,
        needed: &[Tool],
        retry: &str,
    ) -> Result<Vec<Tool>, Failure> {
        let (mut offered, mut missing) = (Vec::new(), Vec::new());
        for tool in needed {
            match (self.machine.download)(*tool) {
                Some(asset) => offered.push((*tool, asset)),
                None => {
                    let text = format!("{tool} is not available for {}", platform());
                    self.screen.warn("tools", text);
                    missing.push(*tool);
                }
            }
        }
        if offered.is_empty() {
            return Ok(missing);
        }
        let names: Vec<_> = offered.iter().map(|(tool, _)| tool.to_string()).collect();
        let names = names.join(" and ");
        let is_wanted = match policy {
            Policy::Auto => true,
            Policy::Never => false,
            Policy::Ask => {
                let bytes = offered.iter().map(|(_, asset)| asset.size).sum::<u64>();
                self.confirm(&format!(
                    "Download {names} ({:.0} MB) into aqt-rig's state folder? [y/N] ",
                    bytes as f64 / 1e6
                ))
                .map_err(Failure::new)?
            }
        };
        if !is_wanted {
            self.screen.warn("tools", format!("{names} not found; {retry}"));
            missing.extend(offered.into_iter().map(|(tool, _)| tool));
            return Ok(missing);
        }
        for (tool, asset) in offered {
            let installed = tools.install(self.machine.http(), tool, &asset);
            self.go_on()?;
            match installed {
                Ok(()) => {
                    let text = format!("installed {tool}, SHA-256 {}", asset.sha256);
                    self.screen.ok("tools", text);
                }
                Err(error) => {
                    self.screen.warn("tools", error.to_string());
                    missing.push(tool);
                }
            }
        }
        Ok(missing)
    }

    /// Asks at a terminal, and takes no for the answer where nobody is.
    fn confirm(&mut self, question: &str) -> io::Result<bool> {
        self.machine.terminal.as_mut().map_or(Ok(false), |person| person.confirm(question))
    }
}

fn joined<T>(thread: std::thread::ScopedJoinHandle<'_, T>) -> T {
    thread.join().unwrap_or_else(|panic| std::panic::resume_unwind(panic))
}
