//! The JSON a worker sends and reads, compared with the Go worker.

#![allow(clippy::unwrap_used)]

use std::num::NonZeroI64;

use rig_worker::protocol::{
    Assignment, ClaimRequest, Completion, Heartbeat, Inventory, Offer, Outcome, OutputPart,
    OutputReply, Reply, Sample, Skill, inventory_digest, label,
};
use serde::Deserialize;
use serde_json::{Value, json};

#[derive(Deserialize)]
struct Answers {
    heartbeats: Vec<Value>,
    claims: Vec<Value>,
    parts: Vec<Value>,
    completions: Vec<Value>,
    digests: Vec<String>,
    replies: Vec<Option<GoReply>>,
    outputs: Vec<Option<bool>>,
    assignments: Vec<Option<Value>>,
    refused: Vec<bool>,
    labels: Vec<GoLabel>,
    errors: Vec<String>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct GoReply {
    cancel: Option<Vec<String>>,
    reserved: bool,
    queued: Option<bool>,
    inventory_digest: String,
    claim_wait: i64,
    idle: bool,
}

#[derive(Deserialize)]
struct GoLabel {
    text: String,
    fits: bool,
}

const TEXTS: [&str; 8] = [
    "",
    "plain",
    "<a href=\"x\">&amp;</a>",
    "\u{2028}\u{2029}",
    "\t\n\u{8}\u{c}\u{1}\u{7f}\\",
    "\u{1f600}\u{fffd}",
    "\u{feff}\u{85} ",
    "\u{fc}",
];
const NUMBERS: [f64; 7] = [0.0, 1.0, 20.0, 0.1, 99.95, 1e-7, 1e21];

fn heartbeats() -> Vec<Heartbeat> {
    (0..200_usize)
        .map(|i| {
            let set = |bit: usize| (i * 37) >> bit & 1 == 1;
            let text = |at: usize| TEXTS[(i + at) % TEXTS.len()].to_owned();
            let number = |at: usize| NUMBERS[(i + at) % NUMBERS.len()];
            let reading = |at: usize| set(at % 8).then(|| number(at));
            Heartbeat {
                slots: u32::try_from(i % 65).unwrap(),
                reserve: number(0),
                on_battery: set(0),
                sample: Sample {
                    os: text(0),
                    system: text(1),
                    arch: text(2),
                    chip: text(3),
                    cores: 8,
                    cpu: reading(0),
                    memory: number(1),
                    ram: number(2),
                    gpu: reading(1),
                    gpu_fan: reading(2),
                    cpu_temp: reading(3),
                    gpu_temp: reading(4),
                    battery: set(1).then(|| set(2)),
                    power: set(3).then(|| text(4)),
                    received: reading(5),
                    sent: reading(6),
                    read: reading(7),
                    write: reading(8),
                    volume: text(5),
                    free: number(3),
                    total: number(4),
                    reboot_required: set(4),
                },
                turnstash_id: set(5).then(|| text(0)),
                active: (0..i % 3).map(text).collect(),
                offers: (0..i % 4)
                    .map(|at| Offer {
                        project: text(at),
                        task: text(at + 1),
                        head: "a".repeat(40),
                        timeout: 1200,
                        fetch: set(at),
                    })
                    .collect(),
                config_head: set(6).then(|| text(1)),
                inventory: set(7).then(|| inventory(i)),
                inventory_error: set(8).then(|| text(2)),
                inventory_digest: set(9).then(|| text(3)),
                version: set(10).then(|| text(4)),
            }
        })
        .collect()
}

fn inventory(i: usize) -> Vec<Inventory> {
    (0..i % 3)
        .map(|agent| Inventory {
            agent: TEXTS[(i + agent) % TEXTS.len()].into(),
            instructions: i.is_multiple_of(2).then(|| "b".repeat(40)),
            skills: (0..i % 5)
                .map(|at| Skill {
                    name: TEXTS[(i + at) % TEXTS.len()].into(),
                    hash: "c".repeat(40),
                })
                .collect(),
        })
        .collect()
}

/// Each completion, and how to say it to Go.
fn completions() -> (Vec<Completion>, Vec<Value>) {
    let failed = |code| Outcome::Failed { exit_code: NonZeroI64::new(code) };
    let outcomes = [
        (Outcome::Succeeded, "success", 0),
        (failed(0), "failure", -1),
        (failed(1), "failure", 1),
        (failed(-1), "failure", -1),
        (failed(0xC000_0005), "failure", 0xC000_0005_i64),
        (Outcome::Cancelled, "cancel", -1),
        (Outcome::TimedOut, "timeout", -1),
    ];
    std::iter::once(None)
        .chain(TEXTS.map(Some))
        .flat_map(|error| {
            outcomes.map(|(outcome, end, code)| {
                let completion = Completion::new(outcome);
                let completion = match error {
                    Some(error) => completion.explained(error),
                    None => completion,
                };
                (completion, json!([end, code, error]))
            })
        })
        .unzip()
}

/// A heartbeat for Go: the values in the order of its fields, without the names Rust sends.
fn untagged(beat: &Heartbeat) -> Value {
    let s = &beat.sample;
    let sample = json!([
        s.os,
        s.system,
        s.arch,
        s.chip,
        s.cores,
        s.cpu,
        s.memory,
        s.ram,
        s.gpu,
        s.gpu_fan,
        s.cpu_temp,
        s.gpu_temp,
        s.battery,
        s.power,
        s.received,
        s.sent,
        s.read,
        s.write,
        s.volume,
        s.free,
        s.total,
        s.reboot_required
    ]);
    let offers: Value = beat
        .offers
        .iter()
        .map(|o| json!([o.project, o.task, o.head, o.timeout, o.fetch]))
        .collect();
    json!([
        beat.slots,
        beat.reserve,
        beat.on_battery,
        sample,
        beat.turnstash_id,
        beat.active,
        offers,
        beat.config_head,
        beat.inventory.as_deref().map(untagged_inventory),
        beat.inventory_error,
        beat.inventory_digest,
        beat.version
    ])
}

fn untagged_inventory(inventory: &[Inventory]) -> Value {
    let skills =
        |skills: &[Skill]| skills.iter().map(|s| json!([s.name, s.hash])).collect::<Value>();
    inventory.iter().map(|i| json!([i.agent, i.instructions, skills(&i.skills)])).collect()
}

fn texts() -> Vec<String> {
    let mut texts: Vec<String> = TEXTS.map(String::from).into();
    texts.extend(["\u{3000} a \u{a0}", "\u{85}a\u{85}", "\u{feff}", "\u{200b}a"].map(String::from));
    for unit in ["a", "\u{fc}", "\u{20ac}", "\u{1f600}", " "] {
        for around in [100, 200, 1024, 1366, 2048, 4096] {
            for count in around - 1..=around + 1 {
                for start in ["", "x", " x", "xy", "xyz"] {
                    texts.push(format!("{start}{}", unit.repeat(count)));
                    texts.push(format!("{start}{} end", unit.repeat(count)));
                }
            }
        }
    }
    texts
}

fn assignments() -> Vec<String> {
    let id = "0f8fad5b-d9cb-469f-a165-70867728950E";
    let job = |field: &str, value: Value| {
        let mut job = json!({ "id": id, "project": "p", "task": "t", "commit": "a".repeat(40), "patch": "aGk=" });
        job[field] = value;
        job.to_string()
    };
    let mut bodies: Vec<String> =
        ["null", "", "{}", "[]", "5", "{", "null x"].map(String::from).into();
    bodies.push(job("extra", json!([1])));
    for patch in [
        "",
        "aGk",
        "aGk=",
        "aGl=",
        "aGk==",
        "aG\nk=\r\n",
        "a Gk",
        "-_8=",
        "+/8=",
        "====",
        "a",
        "aGkh",
        "aGkhaGk=x",
    ] {
        bodies.push(job("patch", json!(patch)));
    }
    bodies.push(job("patch", Value::Null));
    bodies.push(job("patch", json!("AAAA".repeat((4 << 20) / 3) + "AA==")));
    bodies.push(job("patch", json!("AAAA".repeat((4 << 20) / 3) + "AAA=")));
    for commit in [&"F".repeat(64), &"a".repeat(41), &"g".repeat(40), "", "HEAD"] {
        bodies.push(job("commit", json!(commit)));
    }
    for id in
        [json!("../x"), json!(id.replace('-', "")), json!(format!("{id}\n")), Value::Null, json!(5)]
    {
        bodies.push(job("id", id));
    }
    for name in [json!("<&>"), json!(""), Value::Null, json!(false)] {
        bodies.push(job("project", name.clone()));
        bodies.push(job("task", name));
    }
    bodies
}

fn replies() -> Vec<String> {
    let mut bodies: Vec<String> =
        ["null", "{}", "[]", "", "{", "[[],false]", r#"{"more":{"a":1}}"#].map(String::from).into();
    for (field, values) in [
        ("cancel", vec![json!([]), json!(["a", "b"]), Value::Null, json!("a"), json!([1])]),
        ("reserved", vec![json!(true), Value::Null, json!(0)]),
        ("queued", vec![json!(true), json!(false), Value::Null, json!("no")]),
        ("inventoryDigest", vec![json!("d"), json!(""), Value::Null, json!(1)]),
        ("claimWait", vec![json!(0), json!(20), json!(-1), Value::Null, json!(1.5), json!("1")]),
    ] {
        for value in values {
            for reserved in [false, true] {
                for queued in [Value::Null, json!(false), json!(true)] {
                    let mut reply = json!({ "reserved": reserved, "queued": queued });
                    reply[field] = value.clone();
                    bodies.push(reply.to_string());
                }
            }
        }
    }
    bodies
}

/// Every number as an f64, because Go writes 20 where Rust writes 20.0.
fn plain(value: Value) -> Value {
    match value {
        Value::Number(number) => json!(number.as_f64().unwrap()),
        Value::Array(items) => items.into_iter().map(plain).collect(),
        Value::Object(fields) => fields.into_iter().map(|(name, v)| (name, plain(v))).collect(),
        Value::Null | Value::Bool(_) | Value::String(_) => value,
    }
}

fn assert_same(sent: &[impl serde::Serialize], go: Vec<Value>) {
    assert_eq!(sent.len(), go.len());
    for (sent, go) in sent.iter().zip(go) {
        assert_eq!(plain(serde_json::to_value(sent).unwrap()), plain(go));
    }
}

#[test]
fn both_workers_send_and_read_the_same_json() {
    let heartbeats = heartbeats();
    let waits = [0, 1, 20];
    let (completions, untagged_completions) = completions();
    let inventories: Vec<_> = (0..60).map(inventory).collect();
    let (replies, assignments, texts) = (replies(), assignments(), texts());
    let outputs =
        ["{}", "null", r#"{"cancel":true}"#, r#"{"cancel":null}"#, r#"{"cancel":1}"#, "[true]"];
    let question = json!({
        "heartbeats": heartbeats.iter().map(untagged).collect::<Value>(),
        "claims": waits.map(|wait| json!(["id", wait])),
        "parts": TEXTS.map(|log| json!([log, 3, log.is_empty()])),
        "completions": untagged_completions,
        "inventories": inventories.iter().map(|i| untagged_inventory(i)).collect::<Value>(),
        "replies": replies, "outputs": outputs,
        "assignments": assignments, "texts": texts,
    });
    let answers = rig_oracle::ask(
        "./internal/worker",
        "TestOracleWire",
        &serde_json::to_vec(&question).unwrap(),
    );
    let go: Answers = serde_json::from_slice(&answers).unwrap();

    assert_same(&heartbeats, go.heartbeats);
    assert_same(&waits.map(|wait| ClaimRequest { request_id: "id".into(), wait }), go.claims);
    let part = |log: &str| OutputPart { log: log.into(), sequence: 3, publishing: log.is_empty() };
    assert_same(&TEXTS.map(part), go.parts);
    assert_same(&completions, go.completions);
    let digests: Vec<_> =
        inventories.iter().map(|items| inventory_digest(items).unwrap()).collect();
    assert_eq!(digests, go.digests);

    assert_eq!(replies.len(), go.replies.len());
    for (body, go) in replies.iter().zip(go.replies) {
        let reply = Reply::decode(body.as_bytes()).ok();
        assert_eq!(reply.is_some(), go.is_some(), "{body}");
        let (Some(reply), Some(go)) = (reply, go) else { continue };
        assert_eq!(reply.idle(), go.idle, "{body}");
        let read = Reply {
            cancel: go.cancel.unwrap_or_default(),
            reserved: go.reserved,
            queued: go.queued,
            inventory_digest: Some(go.inventory_digest).filter(|digest| !digest.is_empty()),
            claim_wait: go.claim_wait,
        };
        let digest = reply.inventory_digest.clone().filter(|digest| !digest.is_empty());
        assert_eq!(Reply { inventory_digest: digest, ..reply }, read, "{body}");
    }
    for (body, go) in outputs.iter().zip(go.outputs) {
        assert_eq!(OutputReply::decode(body.as_bytes()).ok().map(|r| r.cancel), go, "{body}");
    }

    assert_eq!(assignments.len(), go.assignments.len());
    for ((body, go), refused) in assignments.iter().zip(go.assignments).zip(go.refused) {
        let start = &body[..body.len().min(300)];
        let Ok(job) = Assignment::decode(body.as_bytes()) else {
            assert!(refused, "only Rust refuses {start}");
            continue;
        };
        assert!(!refused, "only Go refuses {start}");
        assert_eq!(job.is_some(), go.is_some(), "{start}");
        let (Some(job), Some(go)) = (job, go) else { continue };
        assert_eq!(
            json!([job.id(), job.project(), job.task(), job.commit()]),
            json!([go["id"], go["project"], go["task"], go["commit"]]),
        );
        // Go's own base64 of the patch, read back.
        let mut again = go;
        again["patch"] = again["patch"].as_str().unwrap_or_default().into();
        let again = Assignment::decode(again.to_string().as_bytes()).unwrap().unwrap();
        assert_eq!(job.patch(), again.patch());
    }

    assert_eq!(texts.len(), go.labels.len());
    for ((text, go), error) in texts.iter().zip(go.labels).zip(go.errors) {
        assert_eq!((label(text).text, label(text).fits), (go.text.as_str(), go.fits), "{text:?}");
        let completion = Completion::new(Outcome::Cancelled).explained(text);
        assert_eq!(completion.error(), Some(error.as_str()), "{text:?}");
    }
}
