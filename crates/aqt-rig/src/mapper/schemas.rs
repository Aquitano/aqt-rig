//! The settings schemas of the coding agents, newer than those in the agents module. The module knows
//! both already, so this only adds to them, and only what was checked. The addresses are fixed here: no
//! answer and no file of a repo ever names one.

use std::fs;
use std::path::{Path, PathBuf};
use std::sync::mpsc::{self, RecvTimeoutError, Sender};
use std::thread;
use std::time::{Duration, SystemTime};

use rig_native::atomic::{make_private_folder, write_private};
use rig_native::records::StateFolder;
use rig_tools::Http;
use serde_json::Value;

use super::slashed;
use crate::machine::Machine;

const LARGEST: u64 = 1 << 20;
const LIMIT: Duration = Duration::from_secs(8);
const FRESH: Duration = Duration::from_hours(24);
/// `tsc --watch` misses a watched file that changes while it compiles for the first time.
const FIRST: Duration = Duration::from_secs(10);
const AGAIN: Duration = Duration::from_hours(1);

struct Agent {
    name: &'static str,
    url: &'static str,
    /// A setting that only its schema has.
    key: &'static str,
}

const AGENTS: [Agent; 2] = [
    Agent {
        name: "claude",
        url: "https://www.schemastore.org/claude-code-settings.json",
        key: "cleanupPeriodDays",
    },
    Agent {
        name: "codex",
        url: "https://learn.chatgpt.com/docs/config-schema.json",
        key: "model_provider",
    },
];

/// A schema as the last download left it on this machine.
struct Saved {
    agent: &'static Agent,
    file: PathBuf,
    saved: Option<SystemTime>,
    schema: Option<Value>,
}

/// Schemas that are downloaded again once a day. It ends when it is dropped, or after the download that
/// runs then.
pub struct AgentSchemas {
    _until: Sender<()>,
}

/// The schemas that a repo uses.
pub struct Schemas(Vec<Saved>);

impl AgentSchemas {
    /// The schemas of the agents module in the repo. `AQT_RIG_AGENT_SCHEMAS=pinned` keeps to the ones in
    /// the module, and so does CI, where the types must not depend on the day.
    pub fn of_repo(machine: &Machine, home: &Path, files: &[String]) -> Schemas {
        let is_pinned = machine.variable("AQT_RIG_AGENT_SCHEMAS").is_some_and(|is| is == "pinned");
        if is_pinned || machine.variable("CI").is_some() || !home.is_absolute() {
            return Schemas(Vec::new());
        }
        let folder = StateFolder::of(home).path().join("schemas");
        let used = AGENTS.iter().filter(|agent| {
            let module = format!("lib/agents/schemas/{}.ts", agent.name);
            files.contains(&module)
        });
        let load = |agent| Saved::load(agent, folder.join(format!("{}.json", agent.name)));
        Schemas(used.map(load).collect())
    }
}

impl Schemas {
    /// Each file with what it adds to the types.
    pub fn installed(&self) -> impl Iterator<Item = (String, String)> {
        self.0.iter().map(|saved| {
            let types = saved.schema.as_ref().map(|schema| {
                let name = saved.agent.name;
                format!("declare module \"aqt-rig\" {{ interface AgentSchemas {{ {name}: {schema} }} }}\n")
            });
            (slashed(&saved.file.to_string_lossy()), types.unwrap_or_default())
        })
    }

    pub fn keep_fresh(mut self, machine: &Machine) -> Option<AgentSchemas> {
        // TypeScript never sees a watched file whose folder is made later.
        make_private_folder(self.0.first()?.file.parent()?).ok()?;
        let http = (machine.make_http)(&machine.environment);
        let (until, is_over) = mpsc::channel();
        thread::spawn(move || {
            let mut wait = FIRST;
            while is_over.recv_timeout(wait) == Err(RecvTimeoutError::Timeout) {
                self.0.iter_mut().for_each(|saved| saved.refresh(&http));
                wait = AGAIN;
            }
        });
        Some(AgentSchemas { _until: until })
    }
}

impl Saved {
    fn load(agent: &'static Agent, file: PathBuf) -> Self {
        let found = file.symlink_metadata().ok();
        let found = found.filter(|found| found.is_file() && found.len() <= LARGEST);
        let schema = found.as_ref().and_then(|_| agent.checked(&fs::read(&file).ok()?));
        let saved = found.filter(|_| schema.is_some()).and_then(|found| found.modified().ok());
        Self { agent, file, saved, schema }
    }

    /// Downloads the schema when the saved one is old. Without an answer the types stay as they are.
    fn refresh(&mut self, http: &Http) {
        let age = self.saved.and_then(|saved| saved.elapsed().ok());
        if age.is_some_and(|age| age < FRESH) {
            return;
        }
        let answer = http.read(self.agent.url, LIMIT, LARGEST).ok();
        let answer = answer.filter(|answer| answer.status.as_u16() == 200);
        let Some(schema) = answer.and_then(|answer| self.agent.checked(&answer.body)) else {
            return;
        };
        if write_private(&self.file, schema.to_string().as_bytes()).is_ok() {
            self.saved = Some(SystemTime::now());
        }
    }
}

impl Agent {
    /// The schema, when it is the one of this agent.
    fn checked(&self, data: &[u8]) -> Option<Value> {
        let schema: Value = serde_json::from_slice(data).ok()?;
        let has = |key| schema["properties"][key].is_object();
        (schema["type"] == "object" && has(self.key) && has("model")).then_some(schema)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::library;
    use std::collections::BTreeMap;

    #[test]
    #[allow(clippy::unwrap_used)]
    fn bundled_agent_schemas() {
        let root = Path::new(env!("CARGO_MANIFEST_DIR")).join("../../examples/config-repo");
        let lib = root.join("lib/agents");
        let updating = std::env::var_os("AQT_RIG_UPDATE_SCHEMAS").as_deref()
            == Some(std::ffi::OsStr::new("1"));
        let mut updates = BTreeMap::new();
        for agent in &AGENTS {
            let path = lib.join(format!("schemas/{}.ts", agent.name));
            let original = fs::read_to_string(&path).unwrap();
            let prefix = "export type Schema = ";
            let (header, body) = original.split_once(prefix).unwrap();
            let literal = body.trim().strip_suffix(';').unwrap().as_bytes();
            assert!(agent.checked(literal).is_some(), "{}", agent.name);
            if updating {
                let http = Http::new(&rig_tools::Environment::default());
                let response = http.read(agent.url, LIMIT, LARGEST).unwrap();
                assert_eq!(response.status.as_u16(), 200);
                assert!(agent.checked(&response.body).is_some(), "{}", agent.name);
                let text = std::str::from_utf8(&response.body).unwrap().trim();
                updates.insert(path, format!("{header}{prefix}{text};\n"));
            }
        }
        let manifest = root.join(library::MANIFEST);
        let mut document: Value = serde_json::from_slice(&fs::read(&manifest).unwrap()).unwrap();
        let module = document["modules"]
            .as_array_mut()
            .unwrap()
            .iter_mut()
            .find(|m| m["name"] == "agents")
            .unwrap();
        let hash = || library::hash(&library::files_in(&lib).unwrap());
        assert_eq!(module["hash"], hash(), "agents module manifest is stale");
        if updating {
            for (file, text) in updates {
                fs::write(file, text).unwrap();
            }
            module["hash"] = hash().into();
            fs::write(manifest, serde_json::to_string_pretty(&document).unwrap() + "\n").unwrap();
        }
    }
}
