use std::path::Path;
use std::time::Duration;

use rig_config::PinVerdict;
use rig_native::links::{clean, display};
use rig_state::{ExtensionFailure, Moment, Remembered, UpgradeOutcome};
use rig_sync::{Held, Setting, SettingState, State, list};

use crate::document::{
    Agent, Apply, ApplyState, Difference, Extensions, Facts, FileDifference, Machine, NotLinked,
    NotLinkedWhy, Repo, Rollback, Sync, SyncState, Timer, TimerState, Upgrade, UpgradeState,
    WaitCounts,
};
use crate::health::{count, extension_name};

/// Who reads a status, and when.
#[derive(Clone, Copy, Debug)]
pub struct Reader<'a> {
    pub home: &'a Path,
    /// The account the timer is for.
    pub user: &'a str,
    /// What to do about a job that is off or outdated.
    pub timer_advice: &'a str,
    pub now: Moment,
}

const COLUMN: usize = 10;

/// Writes a status for people, with one labelled line for each part.
pub fn render(facts: &Facts, reader: &Reader<'_>) -> String {
    let mut text = Text { reader, repo: &facts.repo.path, out: String::new() };
    let Machine { name, profile, os, .. } = &facts.machine;
    let profile = profile.as_deref().unwrap_or_default();
    text.line("machine", &format!("{name} (profile {profile}, {os})"));
    text.pin(&facts.machine);
    if let Some(failed) = &facts.self_upgrade {
        let when = text.ago(Some(failed.at));
        text.more(&format!(
            "the timer's sync could not install {}, {when}, and tries again a day after that: {}",
            failed.release, failed.error
        ));
    }
    text.line("repo", &text.repo(&facts.repo));
    text.sync(&facts.sync);
    match &facts.waiting.0 {
        Ok(counts) => text.waiting(counts, facts.repo.head.is_some()),
        Err(error) => text.line("waiting", &format!("unknown: {error}")),
    }
    match &facts.rollback {
        None => {}
        Some(Rollback::Held { target, profile, branch }) => {
            let text_of = format!(
                "holds this machine at {target} with profile {profile}, so sync and apply wait"
            );
            text.line("rollback", &text_of);
            text.more(&format!("aqt-rig resume follows {branch} again"));
        }
        Some(Rollback::Unreadable { error }) => {
            text.line("rollback", &format!("unknown, so sync and apply wait: {error}"));
        }
    }
    text.line("apply", &text.apply(&facts.apply));
    match &facts.files.0 {
        Ok(files) => text.files(files),
        Err(error) => text.line("files", &format!("unknown: {error}")),
    }
    match &facts.skills.0 {
        Ok(agents) => text.skills(agents),
        Err(error) => text.line("skills", &format!("unknown: {error}")),
    }
    text.line("upgrade", &text.upgrade(&facts.upgrade));
    text.line("timer", &text.timer(&facts.timer));
    if let Some((report, error)) = facts.report.as_ref().and_then(|r| Some((r, r.error.as_ref()?)))
    {
        let when = text.ago(Some(report.at).filter(|at| !at.is_never()));
        text.line("report", &format!("failed, {when}: {error}"));
    }
    text.extensions(&facts.extensions);
    text.line("logs", &text.path(&facts.logs.sync));
    text.out
}

struct Text<'a> {
    reader: &'a Reader<'a>,
    repo: &'a Path,
    out: String,
}

impl Text<'_> {
    fn line(&mut self, label: &str, text: &str) {
        let text = text.replace('\n', &format!("\n{:COLUMN$}", ""));
        self.out.push_str(&format!("{label:COLUMN$}{text}\n"));
    }

    fn more(&mut self, text: &str) {
        self.line("", text);
    }

    fn path(&self, path: &Path) -> String {
        display(path, self.reader.home)
    }

    /// The paths of files in the repo, from its root.
    fn in_repo<'p>(&self, paths: impl IntoIterator<Item = &'p std::path::PathBuf>) -> String {
        let repo = clean(self.repo);
        let shown: Vec<_> = paths
            .into_iter()
            .map(|path| {
                let below = path.strip_prefix(&repo).unwrap_or(path);
                let shown = below.to_string_lossy().into_owned();
                if cfg!(windows) && below != path { shown.replace('\\', "/") } else { shown }
            })
            .collect();
        list(&shown)
    }

    fn ago(&self, at: Option<Moment>) -> String {
        const HOUR: Duration = Duration::from_hours(1);
        let Some(at) = at else { return "never".into() };
        let past = self.reader.now.since(at);
        let (length, unit) = if past < Duration::from_mins(1) {
            return "just now".into();
        } else if past < HOUR {
            (60, "minute")
        } else if past < 48 * HOUR {
            (60 * 60, "hour")
        } else {
            (24 * 60 * 60, "day")
        };
        let units = usize::try_from(past.as_secs() / length).unwrap_or(usize::MAX);
        format!("{} ago", count(units, unit))
    }

    fn pin(&mut self, machine: &Machine) {
        let (version, Some(pin)) = (&machine.version, &machine.pin.want) else { return };
        match machine.pin.verdict {
            PinVerdict::Unpinned => {}
            PinVerdict::Matches => {
                self.line("aqt-rig", &format!("{version}, the release the repo pins"));
            }
            PinVerdict::Satisfied => self.line(
                "aqt-rig",
                &format!("{version}, which meets the minimum the repo pins, {pin}"),
            ),
            PinVerdict::Dev => {
                self.line("aqt-rig", &format!("{version}, a dev build, and the repo pins {pin}"));
            }
            PinVerdict::Mismatch | PinVerdict::TooOld => {
                let held =
                    format!("{version}, and the repo pins {pin}, so sync and apply hold back");
                self.line("aqt-rig", &held);
                if let Some(how) = pin.how_to_install() {
                    self.more(&how);
                }
            }
        }
    }

    fn repo(&self, repo: &Repo) -> String {
        let at = self.path(&repo.path);
        if let Some(error) = &repo.error {
            return format!("{at}: {error}");
        }
        if repo.head.is_none() {
            let local = if repo.local_only { ", local only, no remote" } else { "" };
            return format!("{at}: no commit{local}");
        }
        let Some(branch) = &repo.branch else { return format!("{at}, HEAD detached") };
        if repo.local_only {
            return format!("{at} on {branch}, local only, no remote");
        }
        if repo.upstream.is_none() {
            return format!("{at} on {branch}, no upstream");
        }
        let push = match repo.distance.ahead {
            0 => "nothing to push".into(),
            ahead => {
                let why = if repo.unpushed_own_skills_only {
                    "all skills, the next sync pushes them"
                } else {
                    "they change files outside own skills, push them yourself"
                };
                format!("{} not pushed ({why})", count(ahead, "commit"))
            }
        };
        let take = match repo.distance.behind {
            0 => String::new(),
            behind => format!(", {} to take in as of the last fetch", count(behind, "commit")),
        };
        format!("{at} on {branch}, {push}{take}")
    }

    fn sync(&mut self, sync: &Sync) {
        let SyncState::Ended(state) = sync.state else {
            return self.line("sync", "never ran here");
        };
        let mut line = format!("{}, {}", state_name(state), self.ago(sync.last_attempt_at));
        if let Some(reason) = &sync.reason {
            line.push_str(&format!(": {}", reason.message));
            if !reason.files.is_empty() {
                line.push_str(&format!(" ({})", self.in_repo(&reason.files)));
            }
        }
        self.line("sync", &line);
        if state != State::Ok {
            self.more(&format!("last ok: {}", self.ago(sync.last_ok_at)));
        }
        if let Some(hint) = sync.hint {
            self.more(hint);
        }
        self.shared(&sync.shared);
    }

    /// Names the keys that the last sync did not share, and why, without their values.
    fn shared(&mut self, settings: &[Setting]) {
        let mut conflicts = Vec::new();
        let mut held: Vec<(Held, Vec<String>)> = Vec::new();
        for Setting { file, key, state } in settings {
            let name = format!("{key} in {file}");
            match state {
                SettingState::Shared => {}
                SettingState::Conflict => conflicts.push(name),
                SettingState::Held(why) => match held.iter_mut().find(|(known, _)| known == why) {
                    Some((_, names)) => names.push(name),
                    None => held.push((*why, vec![name])),
                },
            }
        }
        if !conflicts.is_empty() {
            let line = format!(
                "{}: kept here, the repo's value changed too; aqt-rig apply --overwrite <file> takes the repo's",
                list(&conflicts)
            );
            self.line("shared", &line);
        }
        for (why, names) in held {
            self.line("shared", &format!("{}: not shared yet, {}", list(&names), held_text(why)));
        }
    }

    fn waiting(&mut self, waiting: &WaitCounts, has_commit: bool) {
        let then = |then: &'static str| if has_commit { then } else { "" };
        let quiet = then(", the next sync after it commits them");
        let nested = then(", which sync commits once its .git is removed");
        let counted = [
            (waiting.copied_skills, "in skills copied from other repos".into()),
            (waiting.outside_skills, "outside skills".into()),
            (waiting.own_skills_staged, "in own skills with staged changes".into()),
            (waiting.marked_files_staged, "marked sync: true with staged changes".into()),
            (
                waiting.own_skills_nested_repo,
                format!("in own skills that hold a git repository of their own{nested}"),
            ),
            (
                waiting.own_skills_quiet,
                format!("in own skills changed within the quiet period{quiet}"),
            ),
            (
                waiting.marked_files_nested_repo,
                format!(
                    "marked sync: true in a folder that holds a git repository of its own{nested}"
                ),
            ),
            (
                waiting.marked_files_quiet,
                format!("marked sync: true and changed within the quiet period{quiet}"),
            ),
        ];
        let counted = counted.into_iter().filter(|(files, _)| *files > 0);
        let mut parts: Vec<String> =
            counted.map(|(files, what)| format!("{} {what}", count(files, "file"))).collect();
        let ready = &waiting.own_skills_ready;
        if !ready.is_empty() {
            let them = if ready.len() == 1 { "it" } else { "them" };
            let next =
                if has_commit { format!(", the next sync commits {them}") } else { String::new() };
            parts.push(format!("{} ready{next}", list(ready)));
        }
        if parts.is_empty() {
            return self.line("waiting", "nothing");
        }
        self.line("waiting", &parts.join(", "));
        if waiting.copied_skills + waiting.outside_skills + waiting.own_skills_staged > 0 {
            self.more("sync never commits these, commit them yourself");
        }
        if !has_commit {
            self.more("sync commits nothing before the first commit, which is yours");
        }
    }

    fn apply(&self, apply: &Apply) -> String {
        let when = self.ago(apply.at);
        let state = match apply.state {
            ApplyState::Never => "never ran here".into(),
            ApplyState::Ok => format!("ok, {when}"),
            ApplyState::Failed => format!("failed, {when}: {}", list(&apply.failed)),
            ApplyState::HeldBack => format!(
                "held back, {when}: {} not as HEAD holds; sync applies again once each matches HEAD",
                self.in_repo(&apply.held_back)
            ),
            ApplyState::Error => {
                format!("stopped, {when}: {}", apply.error.as_deref().unwrap_or_default())
            }
        };
        let state = if apply.in_the_way.is_empty() {
            state
        } else {
            let paths: Vec<_> = apply.in_the_way.iter().map(|path| self.path(path)).collect();
            format!("{state}; in the way of a link or file: {}", list(&paths))
        };
        match apply.undo_waiting.len() {
            0 => state,
            1 => format!("{state}; 1 undo waits for aqt-rig apply run by hand"),
            n => format!("{state}; {n} undos wait for aqt-rig apply run by hand"),
        }
    }

    fn files(&mut self, files: &[FileDifference]) {
        if files.is_empty() {
            return self.line("files", "all generated files hold what the profile wants");
        }
        let (waiting, differ): (Vec<_>, Vec<_>) =
            files.iter().partition(|file| file.difference == Difference::WaitsForValues);
        let mut label = "files";
        if !differ.is_empty() {
            let names: Vec<_> = differ
                .iter()
                .map(|file| format!("{} ({})", file.name, file.difference.name()))
                .collect();
            let line =
                format!("{} differ from what the profile wants: {}", names.len(), list(&names));
            self.line(label, &line);
            self.more("aqt-rig diff shows how");
            label = "";
        }
        if !waiting.is_empty() {
            let names: Vec<_> = waiting.iter().map(|file| &file.name).collect();
            self.line(label, &format!("{} wait for values: {}", names.len(), list(&names)));
        }
    }

    fn skills(&mut self, agents: &[Agent]) {
        if agents.is_empty() {
            return self.line("skills", "no agents");
        }
        let mut counts = Vec::new();
        let mut not_linked: Vec<String> = Vec::new();
        for (at, agent) in agents.iter().enumerate() {
            let into = if at == 0 { "linked into" } else { "into" };
            let Agent { name, linked, .. } = agent;
            counts.push(if agent.blocked {
                format!("none {into} {name} (its folder links somewhere else)")
            } else {
                format!("{linked} {into} {name}")
            });
            for skill in &agent.not_linked {
                let line = not_linked_text(name, skill);
                if !not_linked.contains(&line) {
                    not_linked.push(line);
                }
            }
        }
        self.line("skills", &counts.join(", "));
        if !not_linked.is_empty() {
            self.more(&format!("not linked: {}", list(&not_linked)));
        }
    }

    fn upgrade(&self, upgrade: &Upgrade) -> String {
        let when = self.ago(upgrade.at);
        let state = match (upgrade.state, &upgrade.error) {
            (UpgradeState::Never, Some(error)) => return format!("unknown: {error}"),
            (UpgradeState::Never, None) => return "never ran here".into(),
            (UpgradeState::Ok, _) => format!("ok, {when}"),
            (UpgradeState::Failed, _) => {
                let failed: Vec<_> = upgrade.failed.iter().map(|manager| manager.name()).collect();
                format!("failed, {when}: {}", failed.join(", "))
            }
        };
        let changed = upgrade.managers.iter().map(|run| run.changed.len()).sum();
        let skipped =
            upgrade.managers.iter().filter(|run| run.outcome == UpgradeOutcome::Skipped).map(
                |run| {
                    let why = run.message.as_deref().unwrap_or_default();
                    format!("{} skipped ({why})", run.manager.name())
                },
            );
        let parts = [state, format!("{} changed", count(changed, "tool"))].into_iter();
        parts.chain(skipped).collect::<Vec<_>>().join("; ")
    }

    fn timer(&self, timer: &Timer) -> String {
        let advice = self.reader.timer_advice;
        let state = match (timer.state, &timer.error) {
            (TimerState::On, _) => "on".into(),
            (TimerState::Outdated, _) => format!("outdated: {advice}"),
            (TimerState::Off, _) => format!("off: {advice}"),
            (TimerState::Unknown, Some(error)) => format!("unknown: {error}"),
            (TimerState::Unknown, None) => "unknown".into(),
        };
        if timer.linger == Some(false) {
            format!("{state}; {}", linger_hint(self.reader.user))
        } else {
            state
        }
    }

    /// Says which extensions failed in their last run, and why when it is one.
    fn extensions(&mut self, extensions: &Extensions) {
        if extensions.off {
            self.line("extension", "off in machine.yaml");
        }
        let failed = &extensions.failed;
        let Some(first) = failed.first() else { return };
        let read = |failure: &Remembered<ExtensionFailure>| failure.read().cloned();
        let when = self.ago(read(first).map(|failure| failure.at));
        let line = match (failed.as_slice(), read(first)) {
            ([_], Some(ExtensionFailure { name, event, error, .. })) => {
                format!("{name} failed after {}, {when}: {error}", event.name())
            }
            (all, first) => {
                let event = first.map(|first| first.event).filter(|event| {
                    all.iter().all(|one| one.read().is_some_and(|one| one.event == *event))
                });
                let after = event.map(|event| format!(" after {}", event.name()));
                let names: Vec<_> = all.iter().map(extension_name).collect();
                let why = if all.iter().all(|one| one.read().is_some()) {
                    "status --json says why"
                } else {
                    "a later aqt-rig release wrote down why"
                };
                format!("{} failed{}, {when}; {why}", list(&names), after.unwrap_or_default())
            }
        };
        self.line("extension", &line);
    }
}

fn state_name(state: State) -> &'static str {
    match state {
        State::Ok => "ok",
        State::Offline => "offline",
        State::Conflict => "conflict",
        State::Blocked => "blocked",
        State::PushFailed => "push-failed",
        State::Error => "error",
    }
}

fn not_linked_text(agent: &str, NotLinked { skill, why }: &NotLinked) -> String {
    match why {
        NotLinkedWhy::CommandMissing(command) => {
            format!("{skill} (command {command} not on PATH)")
        }
        NotLinkedWhy::InTheWay => format!("{skill} for {agent} (something else is in the way)"),
        NotLinkedWhy::NotLinkedYet => format!("{skill} for {agent} (the next apply links it)"),
    }
}

/// What to do when the timer runs only while `user` is logged in.
pub fn linger_hint(user: &str) -> String {
    format!(
        "runs only while you are logged in; to run it at boot: sudo loginctl enable-linger {user}"
    )
}

/// Why sync did not share a value an app changed.
pub fn held_text(why: Held) -> &'static str {
    match why {
        Held::ConfigUnpushed => {
            "this machine has config commits that sync does not push, and a shared value goes out after them"
        }
        Held::NoPush => "--no-push",
        Held::PushFailed => "the push failed",
        Held::NoCommit => "the repo has no commit yet",
        Held::NotAllowed => "the app's value is not one sync() allows",
        Held::SignFailed => "git could not sign the commit, which commit.gpgSign asks for",
        Held::SignByHand => {
            "the timer signs only with an SSH key file that needs no passphrase or agent; a sync you start at a terminal signs it"
        }
    }
}
