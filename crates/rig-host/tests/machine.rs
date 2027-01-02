//! Runs the engine on a folder as the user of the test, with programs of its own in place of apt and
//! systemd, and real bash, git and ssh-keygen.
#![cfg(target_os = "linux")]
#![allow(clippy::unwrap_used, clippy::panic)]

use std::cell::Cell;
use std::fs;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::process::Command;

use rig_host::{Done, Event, Host, Hosts, How, Origin, Run, RunError, Shell, Source, Store};
use rig_script::{Limits, evaluate};

struct Machine {
    folder: tempfile::TempDir,
}

impl Machine {
    fn new() -> Self {
        let folder = tempfile::tempdir().unwrap();
        for name in ["etc", "bin", "repo", "state"] {
            fs::create_dir(folder.path().join(name)).unwrap();
        }
        Self { folder }
    }

    fn at(&self, path: &str) -> PathBuf {
        self.folder.path().join(path)
    }

    fn read(&self, path: &str) -> String {
        fs::read_to_string(self.at(path)).unwrap_or_default()
    }

    fn program(&self, name: &str, script: &str) {
        let path = self.at("bin").join(name);
        let script = script.replace("ROOT", self.folder.path().to_str().unwrap());
        fs::write(&path, format!("#!/bin/bash\n{script}\n")).unwrap();
        fs::set_permissions(&path, fs::Permissions::from_mode(0o755)).unwrap();
    }

    /// Reads rig.ts with a host of these modules, where ROOT is the folder of the machine.
    fn declare(&self, modules: &str) -> Host {
        let text = format!(
            "import {{ auto, hold, host, rig, shell }} from \"aqt-rig\";\nexport default rig({{ profiles: {{}}, hosts: {{ lab: host(\"ubuntu\", {{ user: \"dev\" }}, {modules}) }} }});\n"
        );
        // The plan may not name the folder of its own repo, so the files of the machine go by another path.
        let text = text.replace("ROOT", self.folder.path().to_str().unwrap());
        fs::write(self.at("repo/rig.ts"), text).unwrap();
        let hosts = read(&self.at("repo")).unwrap();
        hosts.machines.into_values().next().unwrap()
    }

    fn store(&self) -> Store {
        Store::open(&self.at("state")).unwrap()
    }

    fn run_until(
        &self,
        host: &Host,
        how: How,
        is_stopped: &dyn Fn() -> bool,
    ) -> Result<(Done, Vec<String>), RunError> {
        let path = format!("{}:/usr/bin:/bin:/usr/sbin", self.at("bin").display());
        let shell = Shell::new(path.into(), "dev".into(), self.at("state/work.lock"));
        let mut said = Vec::new();
        let mut say = |event: Event<'_>| said.push(format!("{event:?}"));
        let mut store = self.store();
        let done =
            Run { shell: &shell, store: &mut store, how, say: &mut say, is_stopped }.go(host)?;
        Ok((done, said))
    }

    fn run(&self, host: &Host, how: How) -> Done {
        let (done, said) = self.run_until(host, how, &|| false).unwrap();
        // Shown when the test fails.
        println!("{}", said.join("\n"));
        done
    }
}

fn read(repo: &Path) -> Result<Hosts, String> {
    let built = evaluate(repo, None, &Limits::default(), &mut |_| {});
    let built = built.map_err(|error| error.to_string())?;
    Hosts::read(repo, built).map_err(|error| error.to_string())
}

fn only(modules: &[&str]) -> How {
    How::Only(modules.iter().map(|&module| module.into()).collect())
}

fn clean(done: &Done) -> bool {
    done.changed == 0 && done.waiting.is_empty() && done.failed.is_empty()
}

const FILE: &str = r#"auto("app", (s) => s.file("ROOT/etc/app.conf", { text: "a = 1\n", mode: "640", then: "echo restarted >>ROOT/log" }))"#;

#[test]
fn a_file_is_written_once_repaired_and_taken_back() {
    let machine = Machine::new();
    let host = machine.declare(FILE);
    assert_eq!(machine.run(&host, How::Plan).waiting.len(), 1);
    assert!(!machine.at("etc/app.conf").exists());

    assert_eq!(machine.run(&host, How::ByHand).changed, 1);
    assert_eq!(machine.read("etc/app.conf"), "a = 1\n");
    let mode = fs::metadata(machine.at("etc/app.conf")).unwrap().permissions().mode();
    assert_eq!(mode & 0o777, 0o640);
    assert!(clean(&machine.run(&host, How::Unattended)));
    assert_eq!(machine.read("log"), "restarted\n");

    fs::write(machine.at("etc/app.conf"), "a = 2\n").unwrap();
    assert_eq!(machine.run(&host, How::Unattended).changed, 1);
    assert_eq!(machine.read("etc/app.conf"), "a = 1\n");
    assert_eq!(machine.read("log"), "restarted\n".repeat(2));

    let empty = machine.declare("");
    assert_eq!(machine.run(&empty, How::Unattended).changed, 1);
    assert!(!machine.at("etc/app.conf").exists());
    assert!(clean(&machine.run(&empty, How::Unattended)));
}

#[test]
fn a_file_that_was_there_comes_back_and_one_that_someone_changed_stays() {
    let machine = Machine::new();
    fs::write(machine.at("etc/app.conf"), "mine\n").unwrap();
    let host = machine.declare(FILE);
    machine.run(&host, only(&["app"]));
    let empty = machine.declare("");
    machine.run(&empty, How::ByHand);
    assert_eq!(machine.read("etc/app.conf"), "mine\n");

    machine.run(&host, only(&["app"]));
    fs::write(machine.at("etc/app.conf"), "edited\n").unwrap();
    machine.run(&empty, How::ByHand);
    assert_eq!(machine.read("etc/app.conf"), "edited\n");
}

#[test]
fn a_file_that_was_there_is_replaced_only_when_someone_names_its_module() {
    let machine = Machine::new();
    fs::write(machine.at("etc/old"), "mine\n").unwrap();
    let host = machine.declare(
        r#"auto("app", (s) => ["first", "old", "last"].forEach((name) => s.file(`ROOT/etc/${name}`, { text: "x" }))), auto("other", (s) => s.file("ROOT/etc/other", { text: "x" }))"#,
    );
    for how in [How::ByHand, How::Unattended] {
        let done = machine.run(&host, how);
        // What follows in the module may need the file, such as the service that reads it.
        assert_eq!(done.waiting.len(), 1);
        assert_eq!(done.waiting[0].changes.len(), 2);
    }
    assert_eq!((machine.read("etc/old"), machine.read("etc/first")), ("mine\n".into(), "x".into()));
    assert!(!machine.at("etc/last").exists() && machine.at("etc/other").exists());

    assert_eq!(machine.run(&host, only(&["app"])).changed, 2);
    fs::write(machine.at("etc/old"), "edited\n").unwrap();
    assert_eq!(machine.run(&host, How::Unattended).changed, 1);
    assert_eq!(machine.read("etc/old"), "x");
}

#[test]
fn a_file_that_someone_else_wrote_after_a_failed_first_write_is_theirs() {
    let machine = Machine::new();
    let failing = FILE.replace("mode: \"640\"", "check: \"false %s\"");
    assert_eq!(machine.run(&machine.declare(&failing), How::ByHand).failed.len(), 1);
    fs::write(machine.at("etc/app.conf"), "theirs\n").unwrap();
    let host = machine.declare(FILE);
    assert_eq!(machine.run(&host, How::Unattended).waiting.len(), 1);
    assert_eq!(machine.read("etc/app.conf"), "theirs\n");
    machine.run(&host, only(&["app"]));
    machine.run(&machine.declare(""), How::Unattended);
    assert_eq!(machine.read("etc/app.conf"), "theirs\n");
}

#[test]
fn an_old_file_stays_while_the_one_that_replaces_it_waits() {
    let machine = Machine::new();
    machine.run(&machine.declare(FILE), How::ByHand);
    fs::write(machine.at("etc/new.conf"), "mine\n").unwrap();
    let moved = machine.declare(&FILE.replace("app.conf", "new.conf"));
    assert_eq!(machine.run(&moved, How::Unattended).waiting[0].changes.len(), 2);
    assert!(machine.at("etc/app.conf").exists());
    machine.run(&moved, only(&["app"]));
    assert!(!machine.at("etc/app.conf").exists());
}

#[test]
fn what_waits_is_still_named_after_a_failure() {
    let machine = Machine::new();
    let broken =
        r#"auto("broken", (s) => s.step("a", { check: shell`false`, run: shell`true` })), "#;
    let host = machine.declare(&(broken.to_owned() + &TWO.replace("VALUE", "1")));
    let done = machine.run(&host, How::ByHand);
    assert_eq!((done.changed, done.failed.len(), done.waiting.len()), (0, 1, 1));
    assert_eq!(done.waiting[0].module, "ssh");
}

/// The record of a write comes before the write, so a power cut in between leaves the older content.
#[test]
fn what_an_interrupted_write_left_still_counts_as_its_own() {
    let machine = Machine::new();
    machine.run(&machine.declare(FILE), How::ByHand);
    let failing = FILE.replace("a = 1", "a = 2").replace("mode: \"640\"", "check: \"false %s\"");
    assert_eq!(machine.run(&machine.declare(&failing), How::ByHand).failed.len(), 1);
    assert_eq!(machine.read("etc/app.conf"), "a = 1\n");
    machine.run(&machine.declare(""), How::ByHand);
    assert!(!machine.at("etc/app.conf").exists());
}

/// The command after a change is what an interrupted run would lose: the next run finds the file as it
/// should be.
#[test]
fn a_run_cut_off_before_the_restart_makes_up_for_it() {
    let machine = Machine::new();
    let host = machine.declare(
        r#"auto("app", (s) => s.file("ROOT/etc/app.conf", { text: "a = 1\n", then: "if [ -e ROOT/broken ]; then kill -9 $$; fi; echo restarted >>ROOT/log" }))"#,
    );
    fs::write(machine.at("broken"), "").unwrap();
    assert_eq!(machine.run(&host, How::ByHand).failed.len(), 1);
    assert_eq!(machine.read("etc/app.conf"), "a = 1\n");
    fs::remove_file(machine.at("broken")).unwrap();
    assert_eq!(machine.run(&host, How::Unattended).changed, 1);
    assert_eq!(machine.read("log"), "restarted\n");
    assert!(clean(&machine.run(&host, How::Unattended)));
}

#[test]
fn a_file_that_fails_its_check_never_replaces_the_old_one() {
    let machine = Machine::new();
    fs::write(machine.at("etc/app.conf"), "good\n").unwrap();
    let host = machine.declare(
        r#"auto("app", (s) => { s.file("ROOT/etc/app.conf", { text: "bad\n", check: "grep -q good %s" }); s.file("ROOT/etc/after", { text: "x" }); }), auto("other", (s) => s.file("ROOT/etc/other", { text: "x" }))"#,
    );
    let done = machine.run(&host, only(&["app", "other"]));
    assert_eq!(done.failed.len(), 1);
    assert_eq!(machine.read("etc/app.conf"), "good\n");
    // What follows may need the file, in another module too.
    assert!(!machine.at("etc/after").exists() && !machine.at("etc/other").exists());
}

const TWO: &str = r#"auto("app", (s) => s.file("ROOT/etc/app", { text: "VALUE" })), hold("ssh", (s) => s.file("ROOT/etc/ssh", { text: "VALUE" }))"#;

#[test]
fn a_module_on_hold_waits_for_someone() {
    let machine = Machine::new();
    let first = machine.declare(&TWO.replace("VALUE", "1"));
    // Nobody looked at this machine yet, so nothing at all happens.
    assert_eq!(machine.run(&first, How::Unattended).waiting.len(), 2);
    assert!(!machine.at("etc/app").exists());
    // Nobody named ssh.
    let done = machine.run(&first, How::ByHand);
    assert_eq!((done.changed, done.waiting[0].module.as_str()), (1, "ssh"));
    machine.run(&first, only(&["ssh"]));

    let second = machine.declare(&TWO.replace("VALUE", "2"));
    let done = machine.run(&second, How::Unattended);
    assert_eq!((done.changed, done.waiting[0].module.as_str()), (1, "ssh"));
    assert_eq!((machine.read("etc/app"), machine.read("etc/ssh")), ("2".into(), "1".into()));
    assert!(matches!(
        machine.run_until(&second, only(&["nope"]), &|| false),
        Err(RunError::NoModule { .. })
    ));
    assert_eq!(machine.run(&second, only(&["ssh"])).changed, 1);
    assert_eq!(machine.read("etc/ssh"), "2");

    // A module that goes keeps its choice.
    let gone = machine.declare("");
    let done = machine.run(&gone, How::Unattended);
    assert_eq!((done.changed, done.waiting[0].module.as_str()), (1, "ssh"));
    assert!(!machine.at("etc/app").exists() && machine.at("etc/ssh").exists());
}

#[test]
fn a_module_that_goes_is_taken_back_as_it_last_chose() {
    let machine = Machine::new();
    let auto = TWO.replace("VALUE", "1").replace("hold(", "auto(");
    machine.run(&machine.declare(&auto), How::ByHand);
    // The change of the file waits, and with it nothing but the choice is new.
    assert_eq!(
        machine.run(&machine.declare(&TWO.replace("VALUE", "2")), How::Unattended).changed,
        1
    );
    let done = machine.run(&machine.declare(""), How::Unattended);
    assert_eq!(done.waiting[0].module, "ssh");
    assert!(machine.at("etc/ssh").exists());
}

/// A change goes on when its run is killed, so the next run waits for it.
#[test]
fn a_run_waits_for_what_a_killed_one_left_at_work() {
    let machine = Machine::new();
    let lock = machine.at("state/work.lock");
    fs::write(&lock, "").unwrap();
    let mut left = Command::new("bash")
        .args(["-c", r#"exec 9>"$1"; flock 9; echo; sleep 0.5; touch "$2""#, "x"])
        .args([&lock, &machine.at("left")])
        .stdout(std::process::Stdio::piped())
        .spawn()
        .unwrap();
    std::io::Read::read(left.stdout.as_mut().unwrap(), &mut [0]).unwrap();
    machine.run(&machine.declare(FILE), How::ByHand);
    assert!(machine.at("left").exists());
    left.wait().unwrap();
}

#[test]
fn the_config_repo_can_override_what_a_module_chose() {
    let machine = Machine::new();
    let modules = TWO.replace("VALUE", "1").replace("hold(\"ssh\"", "auto(hold(\"ssh\"") + ")";
    machine.run(&machine.declare(&modules), How::ByHand);
    let second = machine.declare(&modules.replace("\"1\"", "\"2\""));
    assert_eq!(machine.run(&second, How::Unattended).changed, 2);
}

#[test]
fn a_step_runs_while_its_check_fails_and_only_its_own_work_is_undone() {
    let machine = Machine::new();
    let host = machine.declare(
        r#"auto("app", (s) => ["a", "b"].forEach((name) => s.step(name, { check: shell`test -e ROOT/${name}`, run: shell`touch ROOT/${name}`, undo: shell`rm ROOT/${name}` })), )"#,
    );
    fs::write(machine.at("a"), "").unwrap();
    assert_eq!(machine.run(&host, How::ByHand).changed, 1);
    assert!(clean(&machine.run(&host, How::Unattended)));
    machine.run(&machine.declare(""), How::ByHand);
    assert!(machine.at("a").exists() && !machine.at("b").exists());

    let wrong = machine
        .declare(r#"auto("app", (s) => s.step("c", { check: shell`false`, run: shell`true` }))"#);
    assert!(machine.run(&wrong, How::ByHand).failed[0].why.contains("its check still fails"));
}

#[test]
fn packages_are_installed_once_and_dpkg_is_finished_after_an_interruption() {
    let machine = Machine::new();
    machine.program(
        "dpkg-query",
        r#"code=0; shift 3; for name; do if [ -e "ROOT/installed-$name" ]; then echo "installed $name $(cat "ROOT/installed-$name")"; else code=1; fi; done; exit $code"#,
    );
    machine.program(
        "apt-get",
        r#"[ "$2" != update ] || exit 0
echo "$*" >>ROOT/log; if [ -e ROOT/broken ]; then kill -9 $PPID; exit 1; fi
while [ "$1" != -- ]; do shift; done; shift
for item; do name=${item%%=*}; version=${item#"$name"}; echo "${version#=}" >"ROOT/installed-$name"; done"#,
    );
    machine.program("dpkg", r#"echo "dpkg $*" >>ROOT/log"#);
    let host = machine.declare(r#"auto("tools", (s) => s.apt("jq", { zip: "2.0" }))"#);
    assert_eq!(machine.run(&host, How::ByHand).changed, 1);
    assert!(clean(&machine.run(&host, How::Unattended)));
    assert!(machine.read("log").contains("-- jq zip=2.0"));
    let newer = machine.declare(r#"auto("tools", (s) => s.apt("jq", { zip: "3.0" }))"#);
    assert_eq!(machine.run(&newer, How::Unattended).changed, 1);
    assert_eq!(machine.read("installed-zip"), "3.0\n");

    // Cut off while apt is at work.
    fs::write(machine.at("broken"), "").unwrap();
    let more = machine.declare(r#"auto("tools", (s) => s.apt("jq", "htop"))"#);
    assert_eq!(machine.run(&more, How::Unattended).failed.len(), 1);
    fs::remove_file(machine.at("broken")).unwrap();
    machine.run(&newer, How::Unattended);
    assert!(machine.read("log").ends_with("dpkg --configure -a\n"));
    assert!(!machine.store().state.is_installing);
}

#[test]
fn another_user_gets_nothing_that_was_made_for_the_first() {
    let machine = Machine::new();
    let host = machine.declare(r#"auto("a", (s) => s.step("b", { check: shell`test -e ROOT/b`, run: shell`touch ROOT/b`, undo: shell`rm ROOT/b` }))"#);
    machine.run(&host, How::ByHand);
    let other = |host: &Host| Host { user: "other".into(), ..host.clone() };
    assert!(clean(&machine.run(&other(&host), How::Unattended)));
    // As a file or a service of the user leaves it.
    let mut store = machine.store();
    if let rig_host::Made::Step { user, .. } = &mut store.state.records[0].made {
        *user = true;
    }
    store.save().unwrap();
    let error = machine.run_until(&host, How::Unattended, &|| false).unwrap_err();
    assert!(matches!(error, RunError::OtherUser { was } if was == "other"));
}

#[test]
fn a_run_that_is_told_to_stop_ends_between_two_changes() {
    let machine = Machine::new();
    let host = machine.declare(
        r#"auto("app", (s) => ["a", "b"].forEach((name) => s.file(`ROOT/etc/${name}`, { text: "x" })))"#,
    );
    let asked = Cell::new(0);
    let stop = || asked.replace(asked.get() + 1) == 1;
    assert!(matches!(machine.run_until(&host, How::ByHand, &stop), Err(RunError::Interrupted)));
    assert!(machine.at("etc/a").exists() && !machine.at("etc/b").exists());
    assert_eq!(machine.run(&host, How::Unattended).changed, 1);
}

#[test]
fn root_writes_only_plain_files() {
    let machine = Machine::new();
    fs::write(machine.at("secret"), "secret").unwrap();
    std::os::unix::fs::symlink(machine.at("secret"), machine.at("etc/app.conf")).unwrap();
    let done = machine.run(&machine.declare(FILE), How::ByHand);
    assert!(done.failed[0].why.contains("is no plain file"));
    assert_eq!(machine.read("secret"), "secret");
}

/// A mistake in rig.ts, with what the message has to say.
#[test]
fn a_mistake_in_a_system_module_names_itself() {
    for (modules, says) in [
        (r#"(s) => s.apt("jq")"#, "has modules for the home folder, so it takes a profile"),
        (
            r#"hold("gpu", { on: "debian" }, () => {})"#,
            "gpu sets up the system of debian, and this is for ubuntu",
        ),
        (
            r#"auto("apt", (s) => s.apt({ jq: "1" })), auto("b", (s) => s.apt({ jq: "2" }))"#,
            "wants jq at 2, and module apt at 1",
        ),
        (
            r#"auto("apt", (s) => s.apt({ jq: "1" }, { jq: "2" }))"#,
            "s.apt() wants jq at 1 and at 2",
        ),
        (r#"auto("a", () => {}), auto("a", () => {})"#, "two system modules named a"),
        (r#"auto("a", (s) => s.file("etc/a", { text: "" }))"#, "takes a whole path from / or ~/"),
        (
            r#"auto("a", (s) => s.file("/etc/../a", { text: "" }))"#,
            "takes a whole path from / or ~/",
        ),
        (r#"auto("a", (s) => s.file("/etc/a", { from: "../a" }))"#, "names a file inside the repo"),
        (
            r#"auto("a", (s) => s.file("/etc/a", { from: "a", values: {} }))"#,
            "holds {{name}}, which values does not give",
        ),
        (
            r#"auto("a", (s) => s.file("/etc/a", { from: "a", values: { name: 1, other: 2 } }))"#,
            "holds no {{other}}",
        ),
        (r#"auto("a", (s) => s.apt("--option"))"#, "takes names of packages"),
        (r#"auto("a", (s) => s.service("a b.service"))"#, "takes a plain name"),
        (
            r#"auto("a", (s) => s.file("/etc/a", { text: "" })), auto("b", (s) => s.file("/etc/a", { text: "" }))"#,
            "as module a does",
        ),
    ] {
        let repo = tempfile::tempdir().unwrap();
        fs::write(repo.path().join("a"), "{{name}} {{.Names}}").unwrap();
        fs::write(
            repo.path().join("rig.ts"),
            format!("import {{ auto, hold, host, rig }} from \"aqt-rig\";\nexport default rig({{ profiles: {{}}, hosts: {{ lab: host(\"ubuntu\", {{ user: \"dev\" }}, {modules}) }} }});\n"),
        )
        .unwrap();
        let error = read(repo.path()).unwrap_err();
        assert!(error.contains(says), "{modules}: {error}");
    }
}

fn run_in(folder: &Path, program: &str, args: &[&str]) -> String {
    let output = Command::new(program)
        .current_dir(folder)
        .args(args)
        .envs([("GIT_CONFIG_GLOBAL", "/dev/null"), ("GIT_CONFIG_SYSTEM", "/dev/null")])
        .output()
        .unwrap();
    assert!(output.status.success(), "{args:?}: {}", String::from_utf8_lossy(&output.stderr));
    String::from_utf8_lossy(&output.stdout).trim().to_owned()
}

#[test]
fn a_host_has_the_modules_of_its_profile_and_replaces_those_of_the_same_name() {
    let repo = tempfile::tempdir().unwrap();
    let text = r#"import { auto, hold, host, profile, rig } from "aqt-rig";
const file = (name, text) => hold(name, (s) => s.file(`/etc/${name}`, { text }));
const apt = (...names) => auto("apt", (s) => s.apt(...names));
const server = profile("debian", () => {}, [apt("git"), [file("ssh", "profile")]], file("last", ""));
export default rig({ profiles: { server }, hosts: {
  plain: host(server, { user: "dev" }),
  own: host(server, { user: "dev" }, apt("jq", { git: "2" }, "git"), auto(file("ssh", "host")), file("more", "")),
} });
"#;
    fs::write(repo.path().join("rig.ts"), text).unwrap();
    let hosts = read(repo.path()).unwrap();
    let modules = |name: &str| {
        let host = &hosts.machines[name];
        assert_eq!((host.distro.as_str(), host.profile.as_deref()), ("debian", Some("server")));
        let shown = host.modules.iter().map(|module| {
            let text = match &module.resources[0] {
                rig_host::Resource::File(file) => file.body.clone(),
                rig_host::Resource::Packages(packages) => packages
                    .iter()
                    .map(|(name, version)| name.clone() + version.as_deref().unwrap_or_default())
                    .collect(),
                rig_host::Resource::Step(_) => String::new(),
            };
            format!("{:?} {} {text}", module.changes, module.name).trim_end().to_owned()
        });
        shown.collect::<Vec<_>>()
    };
    assert_eq!(modules("plain"), ["Auto apt git", "Hold ssh profile", "Hold last"]);
    assert_eq!(
        modules("own"),
        // git is pinned before the first module installs it.
        ["Auto apt git2", "Auto ssh host", "Hold last", "Auto apt git2jq", "Hold more"]
    );
}

/// On the machine itself the whole path of a home folder is that of whoever runs aqt-rig.
#[test]
fn a_system_module_may_name_the_home_folder_it_runs_in() {
    let repo = tempfile::tempdir().unwrap();
    let build = |home_part: &str| {
        let text = format!(
            r#"import {{ auto, host, profile, rig }} from "aqt-rig";
const server = profile("ubuntu", (m) => m.text("~/.x", "{home_part}"), auto("x", (s) => s.file("/etc/x", {{ text: s.home }})));
export default rig({{ profiles: {{ server }}, hosts: {{ lab: host(server, {{ user: "dev" }}) }} }});
"#
        );
        fs::write(repo.path().join("rig.ts"), text).unwrap();
        evaluate(repo.path(), Some(Path::new("/home/dev")), &Limits::default(), &mut |_| {})
    };
    let hosts = Hosts::read(repo.path(), build("fine").unwrap()).unwrap();
    assert_eq!(hosts.machines["lab"].modules.len(), 1);
    assert!(build("/home/dev/x").unwrap_err().to_string().contains("a path of this machine"));
}

/// A remote, and a machine that follows it and trusts the key `trusted`.
struct Remote {
    folder: tempfile::TempDir,
}

impl Remote {
    fn new() -> Self {
        let folder = tempfile::tempdir().unwrap();
        for key in ["trusted", "other"] {
            run_in(folder.path(), "ssh-keygen", &["-q", "-t", "ed25519", "-N", "", "-f", key]);
        }
        let key = fs::read_to_string(folder.path().join("trusted.pub")).unwrap();
        fs::write(folder.path().join("signers"), format!("me@example.com {key}")).unwrap();
        run_in(folder.path(), "git", &["init", "-q", "-b", "main", "remote"]);
        Self { folder }
    }

    fn commit(&self, file: &str, key: Option<&str>) -> String {
        let repo = self.folder.path().join("remote");
        fs::write(repo.join(file), format!("{key:?} {}", fs::read_dir(&repo).unwrap().count()))
            .unwrap();
        run_in(&repo, "git", &["add", "-A"]);
        let signing =
            key.map(|key| format!("user.signingKey={}", self.folder.path().join(key).display()));
        let mut args = vec!["-c", "user.name=me", "-c", "user.email=me@example.com"];
        if let Some(signing) = &signing {
            args.extend(["-c", "gpg.format=ssh", "-c", signing]);
        }
        args.extend(["commit", "-q", "--allow-empty", "-m", file]);
        args.push(if key.is_some() { "-S" } else { "--no-gpg-sign" });
        run_in(&repo, "git", &args);
        run_in(&repo, "git", &["rev-parse", "HEAD"])
    }

    fn choose(&self, followed: Option<&str>) -> Result<Option<String>, rig_host::SourceError> {
        self.choose_with(Some(&self.folder.path().join("signers")), followed)
    }

    fn choose_with(
        &self,
        signers: Option<&Path>,
        followed: Option<&str>,
    ) -> Result<Option<String>, rig_host::SourceError> {
        let url = self.folder.path().join("remote").display().to_string();
        let origin = Origin { url, branch: "main".into() };
        let checkout = self.folder.path().join("checkout");
        let source = Source { checkout, origin: &origin, signers };
        source.fetch()?;
        let chosen = source.choose(followed)?;
        if let Some(commit) = &chosen {
            source.check_out(commit)?;
            let unsigned = source.unsigned(commit, &["rig.ts".to_owned()].into())?;
            let tip =
                run_in(&self.folder.path().join("remote"), "git", &["log", "-1", "--format=%s"]);
            assert_eq!(unsigned.is_some(), tip == "rig.ts" && *commit != self.head());
        }
        Ok(chosen)
    }

    fn head(&self) -> String {
        run_in(&self.folder.path().join("remote"), "git", &["rev-parse", "HEAD"])
    }
}

#[test]
fn a_machine_follows_only_commits_its_own_signers_signed() {
    let remote = Remote::new();
    remote.commit("rig.ts", None);
    assert_eq!(remote.choose(None).unwrap(), None);
    let first = remote.commit("rig.ts", Some("trusted"));
    assert_eq!(remote.choose(None).unwrap(), Some(first.clone()));
    // Unsigned, and signed by a key the machine does not know.
    remote.commit("rig.ts", None);
    remote.commit("rig.ts", Some("other"));
    assert_eq!(remote.choose(Some(&first)).unwrap(), Some(first.clone()));
    let second = remote.commit("empty", Some("trusted"));
    remote.commit("notes", None);
    assert_eq!(remote.choose(Some(&first)).unwrap(), Some(second.clone()));
    assert_eq!(remote.choose(Some(&second)).unwrap(), Some(second));
}

#[test]
fn a_machine_without_signers_follows_the_branch() {
    let remote = Remote::new();
    let first = remote.commit("rig.ts", None);
    assert_eq!(remote.choose_with(None, None).unwrap(), Some(first.clone()));
    let second = remote.commit("rig.ts", Some("other"));
    assert_eq!(remote.choose_with(None, Some(&first)).unwrap(), Some(second.clone()));
    run_in(&remote.folder.path().join("remote"), "git", &["reset", "-q", "--hard", &first]);
    assert_eq!(remote.choose_with(None, Some(&second)).unwrap(), Some(first));
}

#[test]
fn a_machine_never_goes_back_to_an_older_signed_commit() {
    let remote = Remote::new();
    let first = remote.commit("rig.ts", Some("trusted"));
    let second = remote.commit("rig.ts", Some("trusted"));
    remote.choose(None).unwrap();
    run_in(&remote.folder.path().join("remote"), "git", &["reset", "-q", "--hard", &first]);
    let error = remote.choose(Some(&second)).unwrap_err();
    assert!(error.to_string().contains("no longer holds"), "{error}");
}

/// As a power cut leaves an object that git wrote and did not flush.
#[test]
fn a_damaged_checkout_is_fetched_afresh() {
    let remote = Remote::new();
    let first = remote.commit("rig.ts", Some("trusted"));
    remote.choose(None).unwrap();
    let object =
        remote.folder.path().join("checkout/.git/objects").join(&first[..2]).join(&first[2..]);
    fs::remove_file(&object).unwrap();
    fs::write(&object, "").unwrap();
    // And as a killed git leaves the ref it was about to move.
    fs::write(remote.folder.path().join("checkout/.git/refs/aqt-rig/tip.lock"), "").unwrap();
    let second = remote.commit("rig.ts", Some("trusted"));
    assert_eq!(remote.choose(Some(&first)).unwrap(), Some(second));
}
