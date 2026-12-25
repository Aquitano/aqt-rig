//! Small adapters for the three checked-in editing fixtures. Unsupported
//! shapes fail the experiment instead of falling back to a lossy conversion.
use jsonc_parser::cst::{CstInputValue, CstRootNode};
use serde_json::Value;
use std::{fs, path::Path};
use toml_edit::{Array, DocumentMut, Item, Table, TableLike, Value as Toml};

fn json_value(v: &Value) -> CstInputValue {
    match v {
        Value::Null => CstInputValue::Null,
        Value::Bool(b) => CstInputValue::Bool(*b),
        Value::String(s) => CstInputValue::String(s.clone()),
        Value::Number(n) => CstInputValue::Number(n.to_string()),
        Value::Array(a) => CstInputValue::Array(a.iter().map(json_value).collect()),
        Value::Object(_) => panic!("a change must name a leaf"),
    }
}

fn json(input: &str, changes: &[Value]) -> String {
    let root = CstRootNode::parse(input, &Default::default()).unwrap();
    for change in changes {
        let (key, parents) = path(change);
        let mut object = root.object_value().unwrap();
        for p in parents {
            object = object.object_value_or_create(p.as_str().unwrap()).unwrap();
        }
        match (object.get(key), change.get("value")) {
            (Some(prop), Some(v)) => prop.set_value(json_value(v)),
            (Some(prop), None) => prop.remove(),
            (None, Some(v)) => {
                object.append(key, json_value(v));
            }
            (None, None) => {}
        }
    }
    // Rig formats strict JSON after an edit. This second pass is specific
    // to the fixture and would be wrong on JSON with comments.
    let tree = serde_json::from_str::<Value>(&root.to_string()).unwrap();
    let output = serde_json::to_string_pretty(&tree).unwrap() + "\n";
    if input.contains("\r\n") {
        output.replace('\n', "\r\n")
    } else {
        output
    }
}

fn path(change: &Value) -> (&str, &[Value]) {
    let (key, parents) = change["path"].as_array().unwrap().split_last().unwrap();
    (key.as_str().unwrap(), parents)
}

fn toml_value(v: &Value) -> Toml {
    match v {
        Value::String(s) => s.as_str().into(),
        Value::Bool(b) => (*b).into(),
        Value::Number(n) => n.to_string().parse().unwrap(),
        Value::Array(a) => {
            let mut array = Array::new();
            for item in a {
                array.push(toml_value(item));
            }
            Toml::Array(array)
        }
        _ => panic!("unsupported TOML leaf"),
    }
}

fn edit(table: &mut dyn TableLike, parents: &[Value], key: &str, value: Option<&Value>) {
    if let Some((parent, rest)) = parents.split_first() {
        let name = parent.as_str().unwrap();
        if !table.contains_key(name) {
            if value.is_none() {
                return;
            }
            table.insert(name, Item::Table(Table::new()));
        }
        let nested = table.get_mut(name).unwrap().as_table_like_mut().unwrap();
        edit(nested, rest, key, value);
        if nested.is_empty() {
            table.remove(name);
        }
    } else if let Some(v) = value {
        let mut replacement = toml_value(v);
        if let Some(old) = table.get_mut(key) {
            *replacement.decor_mut() = old.as_value().unwrap().decor().clone();
            *old = Item::Value(replacement);
        } else {
            table.insert(key, Item::Value(replacement));
        }
    } else {
        table.remove(key);
    }
}

fn toml(input: &str, changes: &[Value]) -> String {
    let mut doc = input.parse::<DocumentMut>().unwrap();
    for change in changes {
        let (key, parents) = path(change);
        edit(doc.as_table_mut(), parents, key, change.get("value"));
    }
    let text = doc.to_string();
    if input.contains("\r\n") {
        text.replace("\r\n", "\n").replace('\n', "\r\n")
    } else {
        text
    }
}

pub fn compare(dir: &Path) {
    for (name, ext) in [
        ("settings", "json"),
        ("codex", "toml"),
        ("tables-only", "toml"),
    ] {
        let base = Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../../../../internal/doc/testdata")
            .join(ext);
        let read = |file| fs::read_to_string(base.join(file)).unwrap();
        let data = read(format!("{name}.in.{ext}"));
        let changes: Vec<Value> =
            serde_json::from_str(&read(format!("{name}.changes.json"))).unwrap();
        let apply = if ext == "toml" { toml } else { json };
        let output = apply(&data, &changes);
        assert_eq!(output, apply(&output, &changes), "{name}: repeated edit");
        let crlf = apply(&data.replace('\n', "\r\n"), &changes);
        assert!(!crlf.replace("\r\n", "").contains('\n'), "{name}: bare LF");
        if ext == "json" {
            assert!(output.contains("9007199254740993") && output.contains("1.50"));
        }
        if name == "codex" {
            for comment in ["# the model", "# keep this comment", "# yes"] {
                assert!(output.contains(comment));
            }
        }
        fs::write(dir.join(format!("{name}.rust.{ext}")), &output).unwrap();
        println!(
            "{name}: byte match = {}",
            output == read(format!("{name}.want.{ext}"))
        );
    }
}
