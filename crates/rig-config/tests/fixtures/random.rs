//! Plans of calls picked at random from spellings that go wrong together.

use serde_json::{Value, json};

/// Gives the same numbers on every run.
pub struct Random(pub u64);

impl Random {
    pub fn below(&mut self, end: usize) -> usize {
        self.0 ^= self.0 << 13;
        self.0 ^= self.0 >> 7;
        self.0 ^= self.0 << 17;
        usize::try_from(self.0 % end as u64).unwrap()
    }

    pub fn pick<'a, T: ?Sized>(&mut self, from: &[&'a T]) -> &'a T {
        from[self.below(from.len())]
    }

    pub fn chance(&mut self, one_in: usize) -> bool {
        self.below(one_in) == 0
    }
}

pub const FILES: [&str; 11] = [
    "rig.yaml",
    "base/a",
    "base/b",
    "base/nvim/init.lua",
    "base/nvim/lua/x.lua",
    "git/config",
    "steps/run.sh",
    "skills/review/SKILL.md",
    "skills/group/lint/SKILL.md",
    "skills/notes.md",
    "more/skills/review/SKILL.md",
];

const TARGETS: [&str; 22] = [
    "~/.a",
    "~/.A",
    "~//.a",
    "~/./.a/",
    "~/.config",
    "~/.config/nvim",
    "~/.config/NVIM/init.lua",
    "~/.config/nvim/init.lua",
    "~/.config/nvim/lua/x.lua",
    "~/.gitconfig",
    "~/.npmrc",
    "~/.x.json",
    "~/.X.json",
    "~",
    "~/..",
    "~/a/../b",
    "~/../x",
    "~/a\\b",
    "~/.config/aqt-rig/x",
    "~/.local",
    "~/.stra\u{df}e",
    "~/\u{3c3}/x",
];
const SOURCES: [&str; 14] = [
    "base/a",
    "base/b",
    "base/c",
    "base/nvim",
    "base/nvim/",
    "base/nvim/init.lua",
    "base//nvim/lua/x.lua",
    "base/NVIM/init.lua",
    "git",
    "git/config",
    "../x",
    "steps/run.sh",
    "skills",
    "skills/review",
];
const KEYS: [&str; 9] = ["a", "A", "b", "core", "Core", "x y", "a.b", "\u{e9}\"", "<&>"];
const NAMES: [&str; 6] = ["review", "lint", "group/lint", "rewiev", "*", "l[ia-c]nt"];

fn value(random: &mut Random, depth: usize) -> Value {
    match random.below(if depth == 0 { 9 } else { 14 }) {
        0 => json!("text"),
        1 => json!("a\\b\n\u{2028}"),
        2 => json!(1),
        3 => json!(true),
        4 => json!("true"),
        5 => json!(null),
        6 => json!({"$rig": {"env": random.pick(&["ONE", "TWO"])}}),
        7 => json!({"$rig": {"env": "ONE", "or": value(random, 0)}}),
        8 => json!({"$rig": {"fmt": ["`${x}\\", {"$rig": {"fact": "home"}}, 3]}}),
        9 => json!([value(random, 0), value(random, depth - 1)]),
        10 => {
            let mode = random.pick(&["local", "enforce"]);
            json!({"$rig": {"mode": mode, "value": value(random, depth - 1)}})
        }
        11 => json!({"$rig": {"mode": "sync", "value": "on", "choices": ["on", "off"]}}),
        _ => object(random, depth - 1),
    }
}

fn object(random: &mut Random, depth: usize) -> Value {
    let members = (0..random.below(4)).map(|_| {
        let key = random.pick(&KEYS.each_ref().map(|key| *key));
        (key.to_owned(), value(random, depth))
    });
    Value::Object(members.collect::<Vec<_>>().into_iter().collect())
}

fn action(random: &mut Random) -> Value {
    let kind = random.pick(&["shell", "pwsh", "script", "unchanged", "exists", "onPath", "isLink"]);
    let text = match kind {
        "script" | "unchanged" => random.pick(&SOURCES),
        _ => random.pick(&["true", "echo \"$A\"\t\u{7f}", "x"]),
    };
    json!({kind: text})
}

fn call(random: &mut Random) -> Value {
    let site = format!("{}:{}:3", random.pick(&["rig.ts", "base/rig.ts"]), 1 + random.below(40));
    let target = random.pick(&TARGETS);
    let mut call = match random.below(8) {
        0..=2 => {
            json!({"id": format!("link:{target}"), "kind": "link", "target": target, "source": random.pick(&SOURCES), "sync": random.chance(4)})
        }
        3..=5 => {
            let format =
                random.pick(&["json", "json", "toml", "ini", "gitconfig", "gitconfig", "text"]);
            let doc = if format == "text" || random.chance(20) {
                value(random, 1)
            } else {
                object(random, 2)
            };
            json!({"id": format!("file:{target}"), "kind": "file", "format": format, "target": target, "doc": doc})
        }
        6 => {
            let name = random.pick(&["one", "two", "three"]);
            let mut step = json!({"id": format!("step:{name}"), "kind": "step", "name": name, "check": action(random), "run": action(random)});
            if random.chance(2) {
                step["undo"] = json!({"shell": random.pick(&["rm x", "rm y"])});
                step["strictUndo"] = random.chance(2).into();
            }
            for name in ["A", "a", "PATH", "1"] {
                if random.chance(5) {
                    step["env"][name] = value(random, 0);
                }
            }
            step
        }
        _ => json!({"id": "clean:1", "kind": "clean", "folders": [target, "~/a,b"]}),
    };
    call["at"] = site.into();
    if random.chance(3) {
        call["via"] = json!(["rig.ts:1:2"]);
    }
    if random.chance(4) {
        call["when"] = json!([{"is": [{"$rig": {"env": "ONE"}}, random.pick(&["x", "y"])]}]);
    }
    call
}

fn skills(random: &mut Random) -> Value {
    let dir = random.pick(&[
        "~/.claude/skills",
        "~/.Claude/skills/x",
        "~/.agents/skills",
        "~/.config/nvim/skills",
        "~/.config/aqt-rig",
        "~/.a",
    ]);
    let from = random.pick(&[
        "skills",
        "skills",
        "skills/",
        "more/skills",
        "skils",
        "base/a",
        ".",
        "../x",
    ]);
    let mut options = json!({});
    for key in ["only", "exclude"] {
        if random.chance(3) {
            options[key] = json!([random.pick(&NAMES), random.pick(&NAMES)]);
        }
    }
    if random.chance(3) {
        options["requires"][random.pick(&NAMES)] = "gh".into();
    }
    json!({"at": format!("rig.ts:{}:1", 1 + random.below(5)), "dir": dir, "from": from, "options": options})
}

/// A plan of one to three profiles.
pub fn plan(random: &mut Random) -> Value {
    let mut plan = json!({"at": "rig.ts:9:1", "profiles": {}, "default": {}});
    for name in ["lin", "mac", "win"].into_iter().take(1 + random.below(3)) {
        let os = random.pick(&["linux", "mac", "windows"]);
        let calls: Vec<_> = (0..random.below(9)).map(|_| call(random)).collect();
        let folders: Vec<_> = (0..random.below(3)).map(|_| skills(random)).collect();
        plan["profiles"][name] =
            json!({"os": os, "at": "rig.ts:2:1", "calls": calls, "skills": folders});
        if random.chance(2) {
            plan["default"][os] = name.into();
        }
    }
    plan
}

/// The plan with some calls taken out, moved or made again.
pub fn changed(random: &mut Random, plan: &Value) -> Value {
    let mut plan = plan.clone();
    for profile in plan["profiles"].as_object_mut().unwrap().values_mut() {
        let calls = profile["calls"].as_array_mut().unwrap();
        for _ in 0..random.below(4) {
            let at = random.below(calls.len() + 1);
            match random.below(3) {
                0 if at < calls.len() => drop(calls.remove(at)),
                1 if at < calls.len() => {
                    let moved = calls.remove(at);
                    calls.insert(random.below(calls.len() + 1), moved);
                }
                _ => calls.insert(at, call(random)),
            }
        }
        if random.chance(2) {
            profile["skills"] = json!([skills(random)]);
        }
    }
    plan
}
