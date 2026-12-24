use std::collections::BTreeSet;
use std::ffi::OsString;
use std::panic::resume_unwind;
use std::thread;

use rig_apply::{KeyOutcome, Reason};
use rig_config::{FileFormat, Plan, Repo, Rig, facts, shell_path, user};
use rig_domain::Kept;
use rig_files::{Address, Comparison, Consent, Difference, Effect, Files, TargetFile, Why};
use rig_files::{KeyDifference, Values as Content};
use rig_native::doc::{self, Format};
use rig_native::links::own_paths;
use rig_state::load;
use rig_tools::{Tools, Values, find_unguarded};
use serde::Serialize;
use serde_json::json;

use crate::command::{Command, Operands};
use crate::outcome::{Answer, ErrorCode, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct Diff {
    #[arg(long, help = "exit with 3 when a file differs")]
    exit_code: bool,
    #[arg(
        long,
        help = "show one file's diff even if Git or npm may have added credentials. Values marked sensitive stay hidden"
    )]
    show_content: bool,
}

impl Command for Diff {
    const USAGE: &'static str = "diff [<file>]";
    const ABOUT: &'static str = "Show how generated files differ from what the profile wants";
    const EXAMPLES: &'static str = "aqt-rig diff ~/.gitconfig";
    const OPERANDS: Operands = Operands::AtMost(1);

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let Self { exit_code, show_content } = self;
        if show_content && operands.is_empty() {
            return Err(Failure::operands("--show-content needs one file to inspect"));
        }
        let only = operands.first().map(|name| name.to_string_lossy());

        let found = session.repo_to_read()?;
        session.hold_for_pin(&Rig::load(&found.repo.path).0)?;
        let place = session.place(found.repo.clone());
        // Git looks for an open values file while rig.ts and Varlock run, as it needs neither.
        let (read, unguarded) = thread::scope(|threads| {
            let unguarded =
                place.repo.is_chosen().then(|| threads.spawn(|| find_unguarded(&place)));
            let read = session.read_plan(&found).and_then(|plan| {
                refuse_unknown(&plan, only.as_deref(), session)?;
                let user = user(|name| session.machine.variable(name));
                let facts = facts(&session.home, user, plan.os);
                let values = Values::load(&Tools::new(&place), &plan, facts);
                Ok((values.map_err(Failure::new)?, plan))
            });
            let unguarded = unguarded
                .map(|unguarded| unguarded.join().unwrap_or_else(|panic| resume_unwind(panic)));
            (read, unguarded)
        });
        session.go_on()?;
        let (values, plan) = read?;
        let mut warnings = match unguarded {
            Some(Ok(files)) => files.iter().map(ToString::to_string).collect(),
            Some(Err(error)) => vec![error.to_string()],
            None => Vec::new(),
        };
        warnings.extend(values.problems.iter().cloned());

        let compared = compare(session, &found.repo, &plan, &values, only.as_deref())?;
        let differs = compared
            .into_iter()
            .filter_map(|(format, comparison)| Differing::new(format, comparison, show_content));
        Ok(Box::new(Compared { warnings, files: differs.collect(), exit_code }))
    }
}

fn refuse_unknown(plan: &Plan, only: Option<&str>, session: &Session<'_>) -> Result<(), Failure> {
    let Some(name) = only else { return Ok(()) };
    let is_known = TargetFile::named(&TargetFile::of_plan(plan), name, &session.home).is_some();
    if is_known {
        return Ok(());
    }
    let message = "no generated file is at this path; name the file by its target, as ~/.gitconfig, or by its absolute path with no .. in it";
    let failure = Failure::new(format!("{name}: {message}")).coded(ErrorCode::UnknownFile);
    Err(failure.ending(Exit::WrongUsage))
}

/// Compares one file, or every file of the plan and every one that apply would give back.
fn compare(
    session: &Session<'_>,
    repo: &Repo,
    plan: &Plan,
    values: &Values,
    only: Option<&str>,
) -> Result<Vec<(FileFormat, Comparison)>, Failure> {
    let state = session.state();
    let links = load(&state).map_err(Failure::new)?.links;
    let files = Files {
        home: &session.home,
        repo: &repo.path,
        state: &state,
        profile: &plan.profile,
        known: &values.known,
        links: own_paths(&links),
        overwrite: BTreeSet::new(),
        consent: Consent::default(),
    };
    let mut targets = TargetFile::of_plan(plan);
    if let Some(name) = only {
        let named = TargetFile::named(&targets, name, &session.home).cloned();
        targets = named.into_iter().collect();
    } else {
        let unread = |error| Failure::new(format!("read the records: {error}"));
        let released = files.released(&targets).map_err(unread)?;
        if let Some(error) = released.unread.into_iter().next() {
            return Err(unread(error));
        }
        targets.extend(released.files);
    }
    Ok(targets.iter().map(|file| (file.format, files.compare(file))).collect())
}

/// How the files of this machine differ from what its profile wants.
struct Compared {
    /// What is wrong with the values, which may be why a file differs.
    warnings: Vec<String>,
    files: Vec<Differing>,
    exit_code: bool,
}

struct Differing {
    target: String,
    difference: rig_status::Difference,
    how: How,
}

enum How {
    /// The file was not compared, for this reason.
    Not {
        failed: bool,
        why: String,
    },
    Keys(Vec<Leaf>),
    Text(String),
    Hidden(Hidden),
}

/// Why no diff of a file written whole is shown.
#[derive(Clone, Copy)]
enum Hidden {
    Secret,
    /// git or npm may have written credentials into it.
    Credentials,
}

/// A key of a file, or the whole content of one, and what apply does about it.
struct Leaf {
    /// `None` in a file that holds a secret, whose keys no output names.
    key: Option<doc::Path>,
    content: Content,
    effect: Effect,
    why: Option<Why>,
}

impl Differing {
    /// `None` for a file that does not differ.
    fn new(format: FileFormat, comparison: Comparison, show_content: bool) -> Option<Self> {
        let Comparison { target, difference: found } = comparison;
        let difference = rig_status::Difference::of(&found)?;
        let not = |failed, why| How::Not { failed, why };
        let how = match found {
            Difference::Same => return None,
            Difference::NotGenerated => not(false, "not generated yet".into()),
            Difference::WaitsForValues(names) => {
                not(false, format!("waits for {}", names.join(", ")))
            }
            Difference::CannotRender(error) => {
                not(true, format!("its parts cannot render: {error}"))
            }
            Difference::CannotRead(error) => not(true, format!("cannot be read: {error}")),
            Difference::Obstructed { found, .. } => {
                let asks = "apply in a terminal asks to replace it";
                not(false, format!("{found} is in the way; {asks}"))
            }
            Difference::Keys(keys) => How::Keys(keys.into_iter().map(Leaf::from).collect()),
            Difference::GivesBack(why) => How::Keys(vec![Leaf {
                key: Some(doc::Path::default()),
                content: Content::FromRecords,
                effect: Effect::GaveBack,
                why,
            }]),
            Difference::Secret(keys) => {
                let gives_back = keys.iter().all(|key| key.effect == Effect::GaveBack);
                if format.is_edited_by_key() || gives_back {
                    let key = (!format.is_edited_by_key()).then(doc::Path::default);
                    let leaf = |Address { effect, why, .. }| Leaf {
                        key: key.clone(),
                        content: Content::Hidden,
                        effect,
                        why,
                    };
                    How::Keys(keys.into_iter().map(leaf).collect())
                } else {
                    How::Hidden(Hidden::Secret)
                }
            }
            Difference::Text(_) if !show_content && may_hold_credentials(format, &target) => {
                How::Hidden(Hidden::Credentials)
            }
            Difference::Text(mut diff) => {
                if !diff.is_empty() && !diff.ends_with('\n') {
                    diff.push('\n');
                }
                How::Text(diff)
            }
        };
        Some(Self { target, difference, how })
    }

    fn tell(&self, screen: &mut Screen) {
        let target = &self.target;
        let differs = format!("{target} differs from what the profile wants");
        match &self.how {
            How::Not { failed: false, why } => screen.warn("file", format!("{target}: {why}")),
            How::Not { failed: true, why } => screen.fail("file", format!("{target}: {why}")),
            How::Keys(leaves) => {
                screen.warn("file", format!("{differs}:"));
                leaves.iter().for_each(|leaf| screen.text(format!("  {leaf}\n")));
                if leaves.iter().any(Leaf::yields_to_overwrite) {
                    let target = shell_path(target);
                    screen.text(format!(
                        "  apply --overwrite {target} takes the profile's value for the kept leaves\n"
                    ));
                }
            }
            How::Text(diff) => {
                screen.warn("file", format!("{differs}:"));
                screen.text(diff);
            }
            How::Hidden(Hidden::Secret) => screen.warn(
                "file",
                format!("{differs}. It holds sensitive values, so the diff is hidden"),
            ),
            How::Hidden(Hidden::Credentials) => screen.warn(
                "file",
                format!(
                    "{differs}. Git or npm may have added credentials. To inspect it privately, run aqt-rig diff --show-content {}",
                    shell_path(target)
                ),
            ),
        }
    }

    fn json(&self) -> DifferingJson<'_> {
        let mut json = DifferingJson {
            target: &self.target,
            difference: self.difference,
            leaves: Vec::new(),
            hidden: false,
            diff: "",
        };
        match &self.how {
            How::Not { .. } => {}
            How::Keys(leaves) => json.leaves = leaves.iter().map(Leaf::json).collect(),
            How::Text(diff) => json.diff = diff,
            How::Hidden(Hidden::Secret | Hidden::Credentials) => json.hidden = true,
        }
        json
    }
}

/// Whether git or npm writes credentials into the file by itself.
fn may_hold_credentials(format: FileFormat, target: &str) -> bool {
    let target = target.to_lowercase();
    format == FileFormat::Keys(Format::Gitconfig)
        || [".gitconfig", "/git/config", "/.git/config"].iter().any(|end| target.ends_with(end))
        || target.rsplit('/').next() == Some(".npmrc")
}

impl From<KeyDifference> for Leaf {
    fn from(key: KeyDifference) -> Self {
        let KeyDifference { address: Address { name, effect, why }, values, .. } = key;
        Self { key: Some(name), content: values, effect, why }
    }
}

impl Leaf {
    /// What apply does about it.
    fn then(&self) -> String {
        let text = match self.effect {
            Effect::GaveBack => {
                let since = self.why.map(|why| format!(", since {why}")).unwrap_or_default();
                return format!("apply gives back what was there before aqt-rig{since}");
            }
            Effect::Wrote { reset: true } => "apply puts back the declared value",
            Effect::Kept(Kept::Blocked) => {
                "kept, the file's own keys are in the way; clear them by hand"
            }
            Effect::Kept(Kept::ChangedOutside) => "kept, an app changed what aqt-rig wrote",
            Effect::Kept(Kept::Conflict) => "kept, changed outside aqt-rig and in the config",
            Effect::Kept(Kept::InTheWay) => {
                "kept, the file holds its own value; apply in a terminal asks to replace it, and removing the line later leaves the value in place"
            }
            Effect::Wrote { reset: false }
            | Effect::FoundAsDeclared
            | Effect::Released
            | Effect::ChangedSince
            | Effect::Raced
            | Effect::NotApplied => "apply writes it",
        };
        text.into()
    }

    fn yields_to_overwrite(&self) -> bool {
        match self.effect {
            Effect::Kept(Kept::InTheWay | Kept::ChangedOutside | Kept::Conflict) => true,
            Effect::Kept(Kept::Blocked)
            | Effect::Wrote { .. }
            | Effect::GaveBack
            | Effect::FoundAsDeclared
            | Effect::Released
            | Effect::ChangedSince
            | Effect::Raced
            | Effect::NotApplied => false,
        }
    }

    fn json(&self) -> LeafJson<'_> {
        let value = |value: &Option<doc::Value>| {
            let json = doc::to_json(value.as_ref()?).ok()?;
            serde_json::from_str(&json).ok()
        };
        let (want, holds, hidden) = match &self.content {
            Content::Shown { wants, holds } => (value(wants), value(holds), false),
            Content::Hidden => (None, None, true),
            Content::FromRecords => (None, None, false),
        };
        LeafJson {
            path: self.key.as_ref().map(ToString::to_string).unwrap_or_default(),
            segments: self.key.as_ref().map(|key| &key.0[..]),
            withheld: self.key.is_none(),
            want,
            holds,
            hidden,
            then: self.then(),
            then_code: self.effect.into(),
            reason: (self.effect == Effect::Wrote { reset: true }).then_some(Reason::Reset),
        }
    }
}

impl std::fmt::Display for Leaf {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        let name = match &self.key {
            None => "a key".into(),
            Some(key) if key.0.is_empty() => "its content".into(),
            Some(key) => key.to_string(),
        };
        let then = self.then();
        if self.effect == Effect::GaveBack {
            return write!(f, "{name}: {then}");
        }
        let shown = |value: &Option<doc::Value>| match value {
            None => "nothing".into(),
            Some(value) => {
                doc::to_json(value).unwrap_or_else(|_| "a value that cannot be shown".into())
            }
        };
        let (wants, holds) = match &self.content {
            Content::Shown { wants, holds } => (shown(wants), shown(holds)),
            Content::Hidden | Content::FromRecords => {
                ("a value not shown".into(), "a value not shown".into())
            }
        };
        write!(f, "{name}: the profile wants {wants}, the file holds {holds}; {then}")
    }
}

#[derive(Serialize)]
struct DifferingJson<'a> {
    target: &'a str,
    difference: rig_status::Difference,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    leaves: Vec<LeafJson<'a>>,
    /// The diff of a file written whole is withheld.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    hidden: bool,
    #[serde(skip_serializing_if = "str::is_empty")]
    diff: &'a str,
}

/// `want` and `holds` are null where `hidden` says that either may be sensitive, and where apply gives
/// back a value of the records.
#[derive(Serialize)]
struct LeafJson<'a> {
    path: String,
    #[serde(skip_serializing_if = "Option::is_none", serialize_with = "null_for_whole")]
    segments: Option<&'a [String]>,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    withheld: bool,
    want: Option<serde_json::Value>,
    holds: Option<serde_json::Value>,
    hidden: bool,
    then: String,
    then_code: KeyOutcome,
    #[serde(skip_serializing_if = "Option::is_none")]
    reason: Option<Reason>,
}

/// Writes null for the whole content of a file, as programs know it.
fn null_for_whole<S: serde::Serializer>(
    keys: &Option<&[String]>,
    to: S,
) -> Result<S::Ok, S::Error> {
    keys.filter(|keys| !keys.is_empty()).serialize(to)
}

impl Outcome for Compared {
    fn tell(&self, screen: &mut Screen) {
        self.warnings.iter().for_each(|warning| screen.warn("values", warning));
        self.files.iter().for_each(|file| file.tell(screen));
        if self.files.is_empty() {
            screen.ok("files", "all generated files hold what the profile wants");
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        let files: Vec<_> = self.files.iter().map(Differing::json).collect();
        Ok(Json::Result(json!({ "files": files })))
    }

    fn end(&self) -> Result<Exit, Failure> {
        let differs = self.exit_code && !self.files.is_empty();
        Ok(if differs { Exit::NeedsYou } else { Exit::Done })
    }
}
