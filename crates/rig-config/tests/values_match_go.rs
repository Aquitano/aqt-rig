//! Fills in the same values with the Go code, and checks that no output can show a secret.
#![allow(clippy::unwrap_used)]

#[path = "fixtures/random.rs"]
#[allow(dead_code, reason = "the plans of this file are for the other tests")]
mod random;

use std::collections::{BTreeMap, BTreeSet};

use random::Random;
use rig_config::{
    Available, Call, CallKind, Condition, Data, Decision, Fact, File, FileFormat, Filled, Given,
    Known, Literal, Os, Plan, Secret, Site, Value, Waits, Withheld, facts, user,
};
use rig_native::doc::from_json;
use serde_json::{Value as Json, json};

const NAMES: [&str; 11] = [
    "PUBLIC",
    "NUMBER",
    "LIST",
    "OBJECT",
    "SECRET",
    "SECRET_LIST",
    "LOCKED",
    "UNSET",
    "HIDDEN_UNSET",
    "BROKEN",
    "UNDECLARED",
];
const LIST: &str = r#"["a","b\"",8.50,null]"#;
/// Varlock knows nothing of `$rig`, so the key means nothing in what it gives.
const OBJECT: &str = r#"{"b":[true],"a":{"$rig":{"env":"PUBLIC"}}}"#;

fn known() -> Known {
    let text = |text: &str| Literal::Text(text.into());
    let public = |json: &str| Available::Public(Given::Value(from_json(json.as_bytes()).unwrap()));
    let secret = |json: &str, name: &str| {
        let value = from_json(json.as_bytes()).unwrap();
        Available::Sensitive(Given::Value(Secret::new(vec![name.into()], value)))
    };
    let values = [
        ("PUBLIC", public(r#""x\"y""#)),
        ("NUMBER", public("8.50")),
        ("LIST", public(LIST)),
        ("OBJECT", public(OBJECT)),
        ("SECRET", secret(r#""hunter2""#, "SECRET")),
        ("SECRET_LIST", secret(r#"["hunter2"]"#, "SECRET_LIST")),
        ("LOCKED", Available::Sensitive(Given::Unusable)),
        ("UNSET", Available::Public(Given::Unset)),
        ("HIDDEN_UNSET", Available::Sensitive(Given::Unset)),
        ("BROKEN", Available::Public(Given::Unusable)),
    ];
    Known {
        values: values.map(|(name, value)| (name.into(), value)).into(),
        facts: [
            (Fact::Home, text("/home/me")),
            (Fact::User, text("me")),
            (Fact::Wsl, Literal::Bool(false)),
        ]
        .into(),
        hidden: Vec::new(),
    }
}

fn items() -> Json {
    let raw = |name: &str, json: &str, sensitive: bool| json!({"Name": name, "Text": json, "Raw": serde_json::from_str::<Json>(json).unwrap(), "Sensitive": sensitive});
    json!([
        {"Name": "PUBLIC", "Text": "x\"y"}, raw("NUMBER", "8.50", false),
        raw("LIST", LIST, false), raw("OBJECT", OBJECT, false), raw("SECRET_LIST", r#"["hunter2"]"#, true),
        {"Name": "SECRET", "Text": "hunter2", "Sensitive": true}, {"Name": "LOCKED", "Sensitive": true, "Unavailable": true},
        {"Name": "UNSET", "Unset": true}, {"Name": "HIDDEN_UNSET", "Sensitive": true, "Unset": true},
        {"Name": "BROKEN", "Unavailable": true},
    ])
}

fn reference(random: &mut Random, depth: usize) -> Json {
    match random.below(if depth == 0 { 6 } else { 10 }) {
        0..=3 => json!({"$rig": {"env": random.pick(&NAMES)}}),
        4 | 5 => {
            json!({"$rig": {"fact": random.pick(&["home", "user", "hostname", "arch", "wsl"])}})
        }
        6 | 7 => json!({"$rig": {"env": random.pick(&NAMES), "or": value(random, depth - 1)}}),
        _ => json!({"$rig": {"fmt": ["a ", value(random, depth - 1), value(random, 0)]}}),
    }
}

fn value(random: &mut Random, depth: usize) -> Json {
    match random.below(if depth == 0 { 5 } else { 8 }) {
        0 => json!("text"),
        1 => json!(8.50),
        2 => json!(false),
        5 => json!([value(random, depth - 1), value(random, depth - 1)]),
        6 => {
            json!({"k": value(random, depth - 1), "<": {"$rig": {"mode": "local", "value": value(random, depth - 1)}}})
        }
        _ => reference(random, depth),
    }
}

/// One plan with its values, asked and answered.
fn case(random: &mut Random) -> Json {
    let calls = (0..1 + random.below(4)).map(|_| {
        let conditions = (0..random.below(3)).map(|_| {
            let is = random.pick(&["x\"y", "text", "me", "a text8.50", "false", LIST]);
            let is = match random.below(3) {
                0 => json!(8.50),
                1 => json!(false),
                _ => json!(is),
            };
            json!([reference(random, 1), is])
        });
        let conditions: Vec<_> = conditions.collect();
        if random.chance(2) {
            json!({"When": conditions, "Doc": value(random, 2)})
        } else {
            json!({"When": conditions, "Env": {"A": value(random, 1), "B": reference(random, 1)}})
        }
    });
    let calls: Vec<_> = calls.collect();
    let values: Vec<_> = (0..6).map(|_| value(random, 3)).collect();
    json!({
        "Calls": calls, "Values": values, "Items": items(),
        "Facts": {"home": "/home/me", "user": "me", "wsl": "false"},
    })
}

fn read(json: &Json) -> Value {
    Value::from_plan(&json.to_string()).unwrap()
}

fn call(json: &Json) -> Call {
    let when = json["When"].as_array().unwrap().iter().map(|condition| {
        let (Data::Reference(on), Data::Literal(is)) =
            (read(&condition[0]).data, read(&condition[1]).data)
        else {
            unreachable!()
        };
        Condition { on, is }
    });
    let action = || rig_config::Action::OnPath("x".into());
    let kind = match json.get("Doc") {
        Some(doc) => CallKind::File(File {
            target: "~/x".into(),
            format: FileFormat::Text,
            content: read(doc),
        }),
        None => CallKind::Step(rig_config::Step {
            name: "x".into(),
            env: json["Env"]
                .as_object()
                .unwrap()
                .iter()
                .map(|(name, value)| (name.clone(), read(value)))
                .collect(),
            check: action(),
            run: action(),
            undo: None,
        }),
    };
    Call { id: "x".into(), at: Site::default(), via: Vec::new(), when: when.collect(), kind }
}

fn sorted(names: &Json) -> BTreeSet<String> {
    names.as_array().into_iter().flatten().map(|name| name.as_str().unwrap().into()).collect()
}

fn names(list: &[String]) -> BTreeSet<String> {
    list.iter().cloned().collect()
}

/// Checks one value in each of its three forms, and gives how it came out.
fn check_value(known: &Known, json: &Json, go: &Json) -> &'static str {
    let value = read(json);
    let (missing, sensitive) = (sorted(&go["Missing"]), sorted(&go["Sensitive"]));
    let public = known.public_text(&value);
    if !sensitive.is_empty() {
        assert!(
            matches!(&public, Err(Withheld::Exposes(exposed)) if names(&exposed.0) == sensitive),
            "{json}: {public:?}"
        );
    }
    if !missing.is_empty() {
        for waits in [known.text(&value).unwrap_err(), known.document(&value).unwrap_err()] {
            assert_eq!(names(&waits.0), missing, "{json}");
        }
        if sensitive.is_empty() {
            assert!(
                matches!(public, Err(Withheld::Waits(Waits(waits))) if names(&waits) == missing),
                "{json}"
            );
        }
        return "waits";
    }
    let (text, document) = (known.text(&value).unwrap(), known.document(&value).unwrap());
    let (text, document, how) = match (&text, &document) {
        (Filled::Public(text), Filled::Public(document)) => {
            assert_eq!(public.as_ref(), Ok(text), "{json}");
            (text, document, "public")
        }
        (Filled::Secret(text), Filled::Secret(document)) => {
            assert_eq!(names(text.names()), sensitive, "{json}");
            (text.expose(), document.expose(), "secret")
        }
        (Filled::Public(_), Filled::Secret(_)) | (Filled::Secret(_), Filled::Public(_)) => {
            unreachable!("{json}: only one form is a secret")
        }
    };
    assert_eq!(how == "secret", !sensitive.is_empty(), "{json}");
    assert_eq!(text, go["Text"].as_str().unwrap(), "{json}");
    let go_document = from_json(go["JSON"].as_str().unwrap().as_bytes()).unwrap();
    assert_eq!(*document, go_document, "{json}");
    how
}

fn check_decision(known: &Known, call: &Call, go: &Json) -> &'static str {
    let named = sorted(&go["Names"]);
    match known.decide(&call.when) {
        Decision::Holds => {
            assert_eq!(go["Decision"], 0, "{:?}", call.when);
            "holds"
        }
        Decision::DoesNotHold(condition) => {
            assert_eq!(
                (&go["Decision"], go["Failed"].as_str().unwrap()),
                (&json!(1), condition.to_string().as_str())
            );
            "does not hold"
        }
        Decision::Undecided(waits) => {
            assert_eq!((&go["Decision"], named), (&json!(2), names(&waits.0)), "{:?}", call.when);
            "undecided"
        }
        Decision::Exposes(exposed) => {
            assert_eq!(go["Decision"], 3, "{:?}", call.when);
            assert_eq!(go["Exposed"].as_str().unwrap(), exposed.to_string());
            "exposes"
        }
    }
}

#[test]
fn every_value_and_condition_comes_out_as_in_go() {
    let mut random = Random(3);
    let cases: Vec<_> = (0..2000).map(|_| case(&mut random)).collect();
    let question = serde_json::to_vec(&cases).unwrap();
    let answers = rig_oracle::ask("./internal/values", "TestOracleResolve", &question);
    let answers: Vec<Json> = serde_json::from_slice(&answers).unwrap();
    assert_eq!(answers.len(), cases.len());
    let known = known();
    let mut seen: BTreeMap<&str, usize> = BTreeMap::new();
    for (case, go) in cases.iter().zip(&answers) {
        for (value, go) in
            case["Values"].as_array().unwrap().iter().zip(go["Values"].as_array().unwrap())
        {
            *seen.entry(check_value(&known, value, go)).or_default() += 1;
        }
        let calls: Vec<_> = case["Calls"].as_array().unwrap().iter().map(call).collect();
        for (call, go) in calls.iter().zip(go["Decisions"].as_array().unwrap()) {
            *seen.entry(check_decision(&known, call, go)).or_default() += 1;
        }
        let plan = Plan {
            profile: "p".into(),
            os: Os::Linux,
            calls,
            inputs: Vec::new(),
            read: Default::default(),
        };
        assert_eq!(
            json!(plan.values()),
            if go["Names"].is_null() { json!([]) } else { go["Names"].clone() }
        );
        assert_eq!(
            json!(plan.public_values()),
            if go["Public"].is_null() { json!([]) } else { go["Public"].clone() }
        );
        let mut waited = sorted(&go["Waited"]);
        // Go names a fact inside a joined text too, and drops it only when it asks for the values.
        waited.retain(|name| !name.starts_with("m."));
        assert_eq!(names(&known.waited_for(&plan)), waited, "{case}");
    }
    println!("compared {} plans with Go: {seen:?}", cases.len());
    for how in ["public", "secret", "waits", "holds", "does not hold", "undecided", "exposes"] {
        assert!(
            seen.get(how).is_some_and(|count| *count > 100),
            "too few cases that are {how}: {seen:?}"
        );
    }
}

#[test]
fn a_secret_shows_its_name_and_nothing_it_holds() {
    let known = known();
    let value =
        read(&json!({"token": {"$rig": {"fmt": ["Bearer ", {"$rig": {"env": "SECRET"}}]}}}));
    let filled = known.document(&value).unwrap();
    assert_eq!(format!("{filled:?}"), "Secret(Secret(SECRET))");
    assert!(!format!("{known:?}").contains("hunter2"));
}

#[test]
fn the_facts_of_this_machine_are_those_go_finds() {
    let named = |wanted: &'static str| move |name: &str| (name == wanted).then(|| "me".to_owned());
    assert_eq!(user(named("USERNAME")), Some("me".into()));
    let facts = facts(std::path::Path::new("/home/me"), Some("me".into()), Os::current());
    let facts: BTreeMap<_, _> =
        facts.into_iter().map(|(fact, value)| (fact.name(), Value::from(value).plain())).collect();
    let question = json!([{"Facts": {"home": "/home/me", "user": "me"}, "OS": Os::current()}]);
    let go =
        rig_oracle::ask("./internal/values", "TestOracleResolve", question.to_string().as_bytes());
    let go: Json = serde_json::from_slice(&go).unwrap();
    assert_eq!(json!(facts), go[0]["Facts"]);
    assert!(user(|_| None).is_some_and(|name| !name.is_empty()));
}
