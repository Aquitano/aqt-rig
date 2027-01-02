//! The profiles of a repo, as `rig.yaml` and what `rig.ts` built declare them.

use std::collections::BTreeMap;
use std::fmt::{self, Display, Formatter};

use rig_native::doc;
use rig_script::{BuildError, Built};
use rig_sync::{Contents, RepoPath};
use serde::{Deserialize, Serialize, Serializer};
use serde_json::value::RawValue;

use crate::call::{Call, CallKind, Os, RawCall, Site};
use crate::check::{at, check_calls, check_marks, check_sources, mark_of, nested};
use crate::describe::ProfilePlan;
use crate::known::{add_new, check_distro, short_hostname};
use crate::machine::{
    Assignment, MACHINES_FILE, Machine, MachinesData, read_assignments, read_machines,
};
use crate::preference::{PreferenceFile, with_preferences};
use crate::problem::{ConfigError, Problem, Problems};
use crate::rig_file::{RIG_FILE, Rig, has_rig_file};
use crate::skills::{
    RawSkills, SkillFolder, check_folder, check_names, check_source, last_name, read_skills,
    source_problem,
};
use crate::text::{clean, shell_path, suggest};
use crate::tree::{Tree, is_local};
use crate::value::Reference;
use crate::yaml::{Node, Reader};

/// The TypeScript a repo writes its profiles in.
pub const ENTRY_FILE: &str = "rig.ts";

/// What a repo declares, as far as it could be read, with every problem of reading it.
#[derive(Debug)]
pub struct Config {
    tree: Tree,
    /// What could be read of `rig.yaml`, with the default for every other setting.
    pub rig: Rig,
    /// On a machine of `hosts` that adds to its profile, that profile as it is there.
    profiles: BTreeMap<String, Profile>,
    /// What those profiles are elsewhere, which only a check needs, by what to call them.
    elsewhere: BTreeMap<String, Profile>,
    /// What `hosts` says of this machine.
    host: Option<DeclaredHost>,
    has_hosts: bool,
    defaults: BTreeMap<Os, String>,
    /// The files of the repo `rig.ts` was built from, or `None` when it did not build.
    built_from: Option<Vec<String>>,
    machines: MachinesData,
    /// What every plan was read from.
    read: Contents,
    has_rig_file: bool,
    rig_problems: Problems,
    plan_problems: Problems,
    skill_problems: Problems,
}

#[derive(Debug)]
pub(crate) struct Profile {
    pub os: Os,
    /// The one distribution of Linux it is for.
    distro: Option<String>,
    /// The names of its system modules.
    system: Vec<String>,
    pub calls: Vec<Call>,
    skills: Vec<SkillFolder>,
    pub raw_skills: Vec<RawSkills>,
}

/// A machine under `hosts`, as far as its home folder needs it.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct DeclaredHost {
    pub name: String,
    /// The profile it builds on, or `None` when aqt-rig leaves its home folder alone.
    pub profile: Option<String>,
}

/// A link in the home folder that leads into the checkout, so it shows whatever revision is there.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct RepoLink {
    /// As written, under `~/`.
    pub target: String,
    when: Vec<String>,
    /// A clean slash path.
    pub source: String,
    /// The source, the links of the commit that it leads through, and where it ends.
    way: Vec<RepoPath>,
}

impl RepoLink {
    /// Whether a change of this path changes what the link shows.
    pub fn shows(&self, changed: &RepoPath) -> bool {
        self.way.iter().any(|step| changed.is_or_is_in(step) || step.is_or_is_in(changed))
    }
}

impl Display for RepoLink {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.write_str(&self.target)?;
        if self.when.is_empty() { Ok(()) } else { write!(f, " (when {})", self.when.join(" and ")) }
    }
}

impl Serialize for RepoLink {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.collect_str(self)
    }
}

/// What a profile asks of a machine.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Plan {
    pub profile: String,
    pub os: Os,
    /// In the order apply makes them. A value that sync shares is the one the repo holds.
    pub calls: Vec<Call>,
    /// The files of the repo the plan was read from, and those its steps name, as slash paths.
    pub inputs: Vec<String>,
    /// What the inputs held that the plan was read from, which the disk may not hold any more. The files
    /// of steps are not among them.
    pub read: Contents,
}

/// Every plan that could be read, by profile, and every problem of the repo.
#[derive(Debug)]
pub struct Checked {
    pub plans: BTreeMap<String, Plan>,
    pub problems: Problems,
}

/// Whether a check looks at the names of skills in `only`, `exclude` and `requires`. A push that
/// deletes a skill leaves them stale, and no apply stops on that.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum SkillNames {
    Check,
    Skip,
}

/// The paths of the repo sync commits by itself, by the calls of every profile.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Shared {
    pub skill_folders: Vec<RepoPath>,
    pub marks: Vec<RepoPath>,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Choice {
    pub profile: String,
    pub by: ChosenBy,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ChosenBy {
    /// machines.yaml assigns it to the id of the machine.
    Assignment,
    /// machine.yaml remembers it.
    Machine,
    /// `rig.ts` names it, for this machine under `hosts` or else for the OS.
    Default,
}

#[derive(Default, Deserialize)]
#[serde(default)]
pub(crate) struct RawPlan {
    at: Site,
    pub profiles: BTreeMap<String, RawProfile>,
    hosts: BTreeMap<String, RawHost>,
    pub systems: BTreeMap<String, Vec<RawSystemModule>>,
    default: Option<Box<RawValue>>,
    /// Folders of skills, which an earlier release took here.
    skills: Option<Box<RawValue>>,
}

/// A system module of a host, as far as a comparison needs it.
#[derive(Deserialize)]
pub(crate) struct RawSystemModule {
    pub name: String,
    pub changes: String,
    pub calls: Vec<serde_json::Value>,
}

#[derive(Deserialize)]
struct RawHost {
    profile: Option<String>,
    /// Its profile with what it adds to the home folder.
    home: Option<RawProfile>,
}

#[derive(Deserialize)]
pub(crate) struct RawProfile {
    pub os: Os,
    #[serde(default)]
    distro: Option<String>,
    #[serde(default)]
    system: Vec<String>,
    #[serde(default)]
    at: Site,
    #[serde(default)]
    pub calls: Vec<RawCall>,
    #[serde(default)]
    pub skills: Vec<RawSkills>,
}

impl RawPlan {
    /// Every home folder it declares, those of hosts that add to their profile included.
    pub fn homes(self) -> impl Iterator<Item = (String, RawProfile)> {
        let on_hosts = self.hosts.into_iter().filter_map(|(name, host)| {
            Some((on_host(&host.profile.unwrap_or_default(), &name), host.home?))
        });
        self.profiles.into_iter().chain(on_hosts)
    }
}

fn on_host(profile: &str, host: &str) -> String {
    format!("{profile} on {host}")
}

impl Config {
    /// Reads `rig.yaml`, and then what `build` makes of `rig.ts`, which it asks for only when
    /// `rig.yaml` has no problem. A folder without `rig.yaml` declares nothing.
    pub fn read(tree: Tree, build: impl FnOnce() -> Result<Built, BuildError>) -> Self {
        let has_rig_file = has_rig_file(tree.root());
        let (rig, rig_problems, rig_data) =
            if has_rig_file { Rig::read(tree.root()) } else { Default::default() };
        let machines = read_machines(tree.root());
        let mut read = Contents::from([(RIG_FILE.into(), rig_data)]);
        if let Ok(data) = machines.clone().transpose() {
            read.push((MACHINES_FILE.into(), data));
        }
        let mut config = Self {
            has_rig_file,
            tree,
            rig,
            profiles: BTreeMap::new(),
            elsewhere: BTreeMap::new(),
            host: None,
            has_hosts: false,
            defaults: BTreeMap::new(),
            built_from: None,
            machines,
            read,
            rig_problems,
            plan_problems: Problems::default(),
            skill_problems: Problems::default(),
        };
        if !config.has_rig_file {
            return config;
        }
        if !config.rig_problems.is_empty() {
            let message = "not run, since rig.yaml has a problem";
            config.plan_problems.0.push(Problem::new(ENTRY_FILE, 0, message));
            return config;
        }
        match build() {
            Ok(Built { plan, files }) => {
                config.built_from = Some(files.keys().cloned().collect());
                config
                    .read
                    .extend(files.into_iter().map(|(file, ran)| (file.as_str().into(), ran)));
                config.read_plan(&plan);
            }
            Err(error) => config.plan_problems.0.push(build_problem(&error)),
        }
        config
    }

    fn read_plan(&mut self, plan: &RawValue) {
        let raw: RawPlan = match serde_json::from_str(plan.get()) {
            Ok(raw) => raw,
            Err(error) => {
                let message = format!("did not build a plan: {error}");
                self.plan_problems.0.push(Problem::new(ENTRY_FILE, 0, message));
                return;
            }
        };
        for (name, raw) in raw.profiles {
            let profile = self.read_profile(&name, raw);
            self.profiles.insert(name, profile);
        }
        self.has_hosts = !raw.hosts.is_empty();
        let this = short_hostname();
        for (name, RawHost { profile, home }) in raw.hosts {
            let is_this = name == this;
            if let (Some(profile), Some(home)) = (&profile, home) {
                let mut read = self.read_profile(profile, home);
                let base = self.profiles.get_mut(profile).filter(|_| is_this);
                let (label, other) = match base {
                    Some(base) => {
                        read.system.clone_from(&base.system);
                        (format!("{profile} elsewhere"), std::mem::replace(base, read))
                    }
                    None => (on_host(profile, &name), read),
                };
                self.elsewhere.insert(label, other);
            }
            if is_this {
                self.host = Some(DeclaredHost { name, profile });
            }
        }
        let file = if raw.at.file.is_empty() { ENTRY_FILE.into() } else { clean(&raw.at.file) };
        let line = raw.at.line();
        if raw.skills.is_some() {
            self.skill_problems.0.push(Problem::new(&*file, line, "skills: rig() takes no skills now; pass them to agents(m, { skills }) from the copy aqt-rig module add agents makes, or call m.skills(dir, from, { only, exclude, requires }) in each profile that links them"));
        }
        match raw.default.map(|json| doc::from_json(json.get().as_bytes())) {
            Some(Ok(default)) => {
                self.read_defaults(&file, &Node::from_plan(&default, line));
            }
            Some(Err(error)) => {
                let message = format!("default: cannot be read: {}", error.message);
                self.plan_problems.0.push(Problem::new(file, line, message));
            }
            None => {}
        }
    }

    fn read_profile(&mut self, name: &str, raw: RawProfile) -> Profile {
        let RawProfile { os, distro, system, at: site, calls: raw_calls, skills: raw_skills } = raw;
        let mut calls = Vec::new();
        for raw in raw_calls {
            let made_at = if raw.at == Site::default() { site.clone() } else { raw.at.clone() };
            match raw.read() {
                Ok(call) => calls.push(call),
                Err(error) => {
                    at(&mut self.plan_problems, &made_at, format!("profile {name}: {error}"));
                }
            }
        }
        let mut found = Problems::default();
        let skills = read_skills(&self.tree, &raw_skills, &mut found);
        found.0.into_iter().for_each(|problem| self.skill_problems.add_once(problem));
        Profile { os, distro, system, calls, skills, raw_skills }
    }

    fn read_defaults(&mut self, file: &str, node: &Node) {
        let mut reader = Reader::new(file, &mut self.plan_problems);
        let mut reader = reader.within("default");
        for (key, value) in reader.members(Some(node)) {
            let Some(os) = Os::named(key.name()) else {
                let hint = suggest(key.name(), Os::NAMES);
                let message = format!("{} is not an OS (linux, mac, windows){hint}", key.name());
                reader.add(key.line, message);
                continue;
            };
            let mut reader = reader.within(os.name());
            let Some(name) = reader.text(Some(value)) else { continue };
            match self.profiles.get(&name).map(|profile| profile.os) {
                None => {
                    let hint = suggest(&name, self.profiles.keys().map(String::as_str));
                    reader.add(value.line, format_args!("no profile is called {name}{hint}"));
                }
                Some(other) if other != os => {
                    reader.add(value.line, format_args!("profile {name} is for {other}"));
                }
                Some(_) => {
                    self.defaults.insert(os, name);
                }
            }
        }
    }

    /// The problems that stop every command.
    pub fn problems(&self) -> Problems {
        let parts = [&self.rig_problems, &self.plan_problems, &self.skill_problems];
        Problems(parts.into_iter().flat_map(|problems| problems.0.iter().cloned()).collect())
    }

    /// Each profile by name with the OS it is for, when nothing stops every command.
    pub fn profiles(&self) -> Result<impl Iterator<Item = (&str, Os)>, ConfigError> {
        self.problems().or(())?;
        if !self.has_hosts {
            self.declared()?;
        }
        Ok(self.profiles.iter().map(|(name, profile)| (name.as_str(), profile.os)))
    }

    /// The profile `rig.ts` names for each OS.
    pub fn defaults(&self) -> &BTreeMap<Os, String> {
        &self.defaults
    }

    /// Every home folder the repo declares, with what to call it.
    fn all(&self) -> impl Iterator<Item = (&String, &Profile)> {
        self.profiles.iter().chain(&self.elsewhere)
    }

    /// What `hosts` says of this machine.
    pub fn host(&self) -> Option<&DeclaredHost> {
        self.host.as_ref()
    }

    /// The system modules of a profile, which only root applies.
    pub fn system_of(&self, profile: &str) -> &[String] {
        self.profiles.get(profile).map_or(&[], |profile| &profile.system)
    }

    pub fn check(&self, skill_names: SkillNames) -> Checked {
        let mut problems = self.problems();
        let mut plans = BTreeMap::new();
        if !self.has_rig_file {
            let message = "does not exist, and every config repository has one at its root";
            problems.0.push(Problem::new(RIG_FILE, 0, message));
        } else if self.profiles.is_empty() && !self.has_hosts && self.built_from.is_some() {
            problems.0.push(declares_none());
        }
        for (name, profile) in self.all() {
            check_calls(&self.tree, profile.os, &profile.calls, &mut problems);
            check_sources(&self.tree, &profile.calls, &mut problems);
            let plan = self.plan_of(name, profile.os, profile, &mut problems);
            profile.skills.iter().for_each(|folder| check_folder(folder, &plan, &mut problems));
            plans.insert(name.clone(), plan);
        }
        let calls = self.all().flat_map(|(_, profile)| &profile.calls);
        check_marks(calls, &self.skill_sources(), &mut problems);
        let folders = || self.all().flat_map(|(_, profile)| &profile.skills);
        folders().for_each(|folder| check_source(&self.tree, folder, &mut problems));
        if skill_names == SkillNames::Check {
            let mut known = BTreeMap::new();
            for folder in folders() {
                check_names(&self.tree, folder, &mut known, &mut problems);
            }
        }
        self.check_assignments(&mut problems);
        Checked { plans, problems }
    }

    /// The plan of a profile for a machine that runs `os`, when nothing in it is a problem.
    pub fn plan(&self, profile: &str, os: Os) -> Result<Plan, ConfigError> {
        self.problems().or(())?;
        let (for_os, found) = self.checked(profile)?;
        if for_os != os {
            let message = format!("profile {profile} is for {for_os}, not {os}");
            return Err(Problem::new(ENTRY_FILE, 0, message).into());
        }
        if let Some(distro) = &found.distro {
            check_distro(distro).map_err(|why| {
                Problem::new(ENTRY_FILE, 0, format!("profile {profile} is for {why}"))
            })?;
        }
        let mut problems = Problems::default();
        check_calls(&self.tree, found.os, &found.calls, &mut problems);
        problems.or(())?;
        let mut problems = Problems::default();
        let plan = self.plan_of(profile, os, found, &mut problems);
        Ok(problems.or(plan)?)
    }

    pub fn describe(&self, profile: &str) -> Result<ProfilePlan, ConfigError> {
        self.problems().or(())?;
        let (os, found) = self.checked(profile)?;
        let mut problems = Problems::default();
        check_calls(&self.tree, found.os, &found.calls, &mut problems);
        problems.or(())?;
        Ok(ProfilePlan::new(profile, os, found))
    }

    /// What the config was read from.
    pub fn tree(&self) -> &Tree {
        &self.tree
    }

    /// The links of a profile, and those of the skills it gives to agents.
    pub fn repo_links(&self, profile: &str) -> Result<Vec<RepoLink>, ConfigError> {
        let (_, found) = self.checked(profile)?;
        let link = |target, when, source: &str| {
            let source = clean(source);
            let mut way = self.tree.way_of(&source);
            way.push(RepoPath::new(source.as_str()));
            RepoLink { target, when, source, way }
        };
        let mut links = Vec::new();
        for call in &found.calls {
            if let CallKind::Link(made) = &call.kind {
                let when = call.when.iter().map(ToString::to_string).collect();
                links.push(link(made.target.clone(), when, &made.source));
            }
        }
        for folder in &found.skills {
            let skills = self.tree.skills(&folder.from).unwrap_or_default();
            for skill in skills.iter().map(ToString::to_string).filter(|skill| folder.gets(skill)) {
                let target = format!("{}/{}", folder.dir.trim_end_matches('/'), last_name(&skill));
                links.push(link(target, Vec::new(), &format!("{}/{skill}", folder.from)));
            }
        }
        Ok(links)
    }

    fn declared(&self) -> Result<(), ConfigError> {
        if !self.has_rig_file {
            return Err(ConfigError::NoRigFile(self.tree.root().into()));
        }
        if self.profiles.is_empty() { Err(declares_none().into()) } else { Ok(()) }
    }

    fn checked(&self, profile: &str) -> Result<(Os, &Profile), ConfigError> {
        self.declared()?;
        let found = self.profiles.get(profile).ok_or_else(|| {
            let names: Vec<_> = self.profiles.keys().map(String::as_str).collect();
            let hint = suggest(profile, names.iter().copied());
            let message =
                format!("unknown profile {profile} (available: {}){hint}", names.join(", "));
            ConfigError::UnknownProfile(Problem::new(ENTRY_FILE, 0, message))
        })?;
        Ok((found.os, found))
    }

    fn plan_of(&self, name: &str, os: Os, profile: &Profile, found: &mut Problems) -> Plan {
        let (calls, shared) = with_preferences(&self.tree, &profile.calls, found);
        let mut read = self.read.clone();
        let built_from = self.built_from.iter().flatten().cloned();
        let mut inputs: Vec<_> = std::iter::once(RIG_FILE.to_owned()).chain(built_from).collect();
        for PreferenceFile { name, data } in shared {
            read.push((name.as_str().into(), data));
            inputs.push(name);
        }
        for call in &profile.calls {
            let CallKind::Step(step) = &call.kind else { continue };
            let files = step.actions().into_iter().filter_map(|action| action.repo_file());
            add_new(&mut inputs, files.map(String::from));
        }
        Plan { profile: name.into(), os, calls, inputs, read }
    }

    /// The folders a profile links skills into. A problem of another part of the config does not
    /// matter to them, so a run that holds back still links skills.
    pub fn skills(&self, profile: Option<&str>) -> Result<&[SkillFolder], ConfigError> {
        if self.has_rig_file && self.built_from.is_none() {
            self.problems().or(())?;
        }
        self.skill_problems.clone().or(())?;
        let name = profile.ok_or(ConfigError::NoProfileForSkills)?;
        match self.profiles.get(name) {
            Some(profile) => Ok(&profile.skills),
            None => Err(ConfigError::UnknownProfileForSkills(name.into())),
        }
    }

    /// What sync may commit by itself. A `rig.ts` that did not build is an error, since nothing else
    /// tells an own skill from config.
    pub fn shared(&self) -> Result<Shared, ConfigError> {
        if self.built_from.is_none() {
            self.problems().or(())?;
        }
        let mut marks = Vec::new();
        let made = self.all().flat_map(|(_, p)| &p.calls).filter_map(mark_of);
        add_new(&mut marks, made.filter(|mark| is_local(mark) && self.tree.holds(mark)));
        // The check refuses two marks that overlap, so neither counts.
        let alone =
            |mark: &&String| marks.iter().all(|other| other == *mark || !nested(mark, other));
        Ok(Shared {
            marks: marks.iter().filter(alone).map(|mark| RepoPath::from(mark.as_str())).collect(),
            skill_folders: self.skill_sources().into_iter().map(RepoPath::new).collect(),
        })
    }

    fn skill_sources(&self) -> Vec<String> {
        let mut sources = Vec::new();
        let named = self.all().flat_map(|(_, p)| &p.skills).map(|folder| &folder.from);
        let usable = named.filter(|from| source_problem(&self.tree, from).is_none());
        add_new(&mut sources, usable.cloned());
        sources
    }

    /// Says that the source of a link does not exist, and names a close one.
    pub fn source_missing(&self, source: &str) -> String {
        self.tree.missing(source)
    }

    fn check_assignments(&self, found: &mut Problems) {
        for mut assignment in read_assignments(&self.machines, found) {
            if !assignment.problems.is_empty() {
                found.0.append(&mut assignment.problems.0);
            } else if self.built_from.is_some() {
                found.0.extend(self.unknown_assignment(&assignment));
            }
        }
    }

    fn unknown_assignment(&self, assignment: &Assignment) -> Option<Problem> {
        let Assignment { id, profile, line, .. } = assignment;
        (!self.profiles.contains_key(profile)).then(|| {
            let hint = suggest(profile, self.profiles.keys().map(String::as_str));
            let message = format!("{id}: no profile is called {profile}{hint}");
            Problem::new(MACHINES_FILE, *line, message)
        })
    }

    /// Picks the profile machines.yaml assigns to the machine's id, else the one machine.yaml
    /// remembers, else the one `hosts` has for it, else the default for the OS, which may be none. Only the machine's own entry can
    /// stop it. A profile that is not declared is an error and never a reason to fall back.
    pub fn choose_profile(&self, machine: &Machine, os: Os) -> Result<Option<Choice>, ConfigError> {
        let chosen = |profile: &str, by| Ok(Some(Choice { profile: profile.into(), by }));
        if let Some(id) = &machine.id {
            let mut problems = Problems::default();
            let assignments = read_assignments(&self.machines, &mut problems);
            problems.or(())?;
            if let Some(own) = assignments.into_iter().find(|assignment| assignment.id == *id) {
                own.problems.clone().or(())?;
                self.problems().or(())?;
                return match self.unknown_assignment(&own) {
                    Some(problem) => Err(ConfigError::UnknownProfile(problem)),
                    None => chosen(&own.profile, ChosenBy::Assignment),
                };
            }
        }
        if let Some(name) = &machine.profile {
            // What stops the profiles from being read is for the command that reads the plan to say.
            let unread = self.built_from.is_none() || !self.problems().is_empty();
            if unread || self.profiles.contains_key(name) {
                return chosen(name, ChosenBy::Machine);
            }
            if self.profiles.is_empty() {
                return Err(declares_none().into());
            }
            let message = format!(
                "no profile is called {name}, the profile machine.yaml remembers for this machine; run aqt-rig init --repo {} --profile <name> to give this machine one of these:\n{}",
                shell_path(&self.tree.root().to_string_lossy()),
                self.list_profiles()
            );
            return Err(ConfigError::UnknownProfile(Problem::new(ENTRY_FILE, 0, message)));
        }
        self.problems().or(())?;
        if let Some(name) = self.host.as_ref().and_then(|host| host.profile.as_ref()) {
            return chosen(name, ChosenBy::Default);
        }
        self.defaults.get(&os).map_or(Ok(None), |name| chosen(name, ChosenBy::Default))
    }

    pub fn no_default(&self, os: Os) -> ConfigError {
        if let Err(error) = self.declared() {
            return error;
        }
        let list = self.list_profiles();
        let message = if self.profiles_for(os).is_empty() {
            format!(
                "no profile is for {os}; the profiles are:\n{list}\nadd a profile for {os} under profiles in {ENTRY_FILE}"
            )
        } else {
            format!(
                "no profile is the default for {os}; the profiles are:\n{list}\nrun aqt-rig init --profile <name>, or add {os}: <name> under default in {ENTRY_FILE}"
            )
        };
        Problem::new(ENTRY_FILE, 0, message).into()
    }

    pub fn profiles_for(&self, os: Os) -> Vec<&str> {
        let for_os = |(_, profile): &(&String, &Profile)| profile.os == os;
        self.profiles.iter().filter(for_os).map(|(name, _)| name.as_str()).collect()
    }

    pub fn list_profiles(&self) -> String {
        let width = self.profiles.keys().map(String::len).max().unwrap_or_default();
        let line = |(name, profile): (&String, &Profile)| {
            let platform = profile.distro.as_deref().unwrap_or(profile.os.name());
            format!("  {name}{:pad$}  {platform}", "", pad = width - name.len())
        };
        self.profiles.iter().map(line).collect::<Vec<_>>().join("\n")
    }
}

impl Plan {
    /// The names of `.env.schema` its calls use, each once.
    pub fn values(&self) -> Vec<String> {
        names(self.calls.iter().flat_map(Call::references))
    }

    /// Those it uses outside the content of a file, where only a public value may go.
    pub fn public_values(&self) -> Vec<String> {
        names(self.calls.iter().flat_map(Call::public_references))
    }
}

fn names<'a>(references: impl Iterator<Item = &'a Reference>) -> Vec<String> {
    let mut names = Vec::new();
    add_new(&mut names, references.filter_map(Reference::env_name).map(String::from));
    names
}

fn declares_none() -> Problem {
    let message = format!("declares no profile; add one under profiles in {ENTRY_FILE}");
    Problem::new(ENTRY_FILE, 0, message)
}

fn build_problem(error: &BuildError) -> Problem {
    match &error.problem {
        Some(rig_script::Problem { file, line, message }) => {
            let message = if message.is_empty() {
                format!("does not build: {error}")
            } else {
                message.clone()
            };
            Problem::new(clean(file), *line, message)
        }
        None => Problem::new(ENTRY_FILE, 0, format!("does not build: {error}")),
    }
}
