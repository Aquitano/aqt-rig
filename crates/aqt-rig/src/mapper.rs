//! Answers tsc and an editor, which ask this program for the types of the repo and of the data files
//! that `rig.ts` imports. They speak TypeScript 7.1's content mapper protocol: JSON-RPC, each message
//! after a header with its length.

mod names;
mod project;
mod schemas;

use std::collections::HashMap;
use std::ffi::OsStr;
use std::fmt::Write as _;
use std::io::{self, BufRead, BufReader, ErrorKind, Read, Write};
use std::process::ExitCode;

use rig_config::assigned_profiles;
use rig_script::{Refused, is_data_file, to_json};
use serde::Deserialize;
use serde_json::value::RawValue;
use serde_json::{Value, json};
use sha2::{Digest, Sha256};

use crate::editor::MAPPER_ARGUMENT;
use crate::machine::Machine;
use project::Project;

/// The most one message may be.
const LARGEST: usize = 32 << 20;
const UNKNOWN_METHOD: i32 = -32601;

#[derive(Debug, thiserror::Error)]
enum ServeError {
    #[error("read content mapper request: {0}")]
    Read(#[source] io::Error),
    #[error("decode content mapper request: {0}")]
    Decode(#[source] serde_json::Error),
    #[error("send content mapper response: {0}")]
    Send(#[source] io::Error),
}

#[derive(Deserialize)]
struct Request {
    id: Option<Box<RawValue>>,
    method: String,
    #[serde(default)]
    params: Params,
}

#[derive(Default, Deserialize)]
#[serde(default, rename_all = "camelCase")]
struct Params {
    project_handle: String,
    config_file_name: String,
    file_name: String,
    content: String,
}

/// Answers on standard output until standard input ends, when tsc started this program. It returns
/// `None` for every other command line.
pub fn answer_typescript(machine: &Machine) -> Option<ExitCode> {
    let mut args = std::env::args_os().skip(1);
    if args.next().as_deref() != Some(OsStr::new(MAPPER_ARGUMENT)) || args.next().is_some() {
        return None;
    }
    Some(match serve(machine, io::stdin(), io::stdout()) {
        Ok(()) => ExitCode::SUCCESS,
        Err(error) => {
            eprintln!("aqt-rig: {error}");
            ExitCode::FAILURE
        }
    })
}

fn serve(machine: &Machine, input: impl Read, mut output: impl Write) -> Result<(), ServeError> {
    let mut input = BufReader::new(input);
    let mut projects = HashMap::new();
    while let Some(message) = read_message(&mut input).map_err(ServeError::Read)? {
        let request: Request = serde_json::from_slice(&message).map_err(ServeError::Decode)?;
        let Some(id) = request.id else { continue };
        let (kind, answer) = match answer(machine, &mut projects, &request.method, request.params) {
            Some(result) => ("result", result),
            None => {
                let message = "unknown content mapper method";
                ("error", json!({ "code": UNKNOWN_METHOD, "message": message }))
            }
        };
        let body = format!(r#"{{"jsonrpc":"2.0","id":{id},"{kind}":{answer}}}"#);
        write!(output, "Content-Length: {}\r\n\r\n{body}", body.len())
            .and_then(|()| output.flush())
            .map_err(ServeError::Send)?;
    }
    Ok(())
}

/// The next message, or `None` when no other one starts.
fn read_message(input: &mut impl BufRead) -> io::Result<Option<Vec<u8>>> {
    let (mut size, mut is_first) = (0, true);
    loop {
        let mut header = String::new();
        // A header line that never ends is not kept whole.
        let read = input.by_ref().take(4096).read_line(&mut header)?;
        if read == 0 && is_first {
            return Ok(None);
        }
        if !header.ends_with('\n') {
            return Err(ErrorKind::UnexpectedEof.into());
        }
        is_first = false;
        let header = header.trim();
        if header.is_empty() {
            break;
        }
        if let Some((name, value)) = header.split_once(':')
            && name.eq_ignore_ascii_case("Content-Length")
        {
            size = value.trim().parse().map_err(io::Error::other)?;
        }
    }
    if size == 0 || size > LARGEST {
        return Err(io::Error::other(format!("invalid content length {size}")));
    }
    let mut body = vec![0; size];
    input.read_exact(&mut body)?;
    Ok(Some(body))
}

/// The answer to a method, or `None` when there is no such method.
fn answer(
    machine: &Machine,
    projects: &mut HashMap<String, Project>,
    method: &str,
    params: Params,
) -> Option<Value> {
    let handle = params.project_handle;
    Some(match method {
        "initialize" => {
            json!({ "protocolVersion": 1, "positionEncoding": "utf-8", "diagnosticSource": "RIG" })
        }
        "openProject" => {
            // The threads of the old one end before the new one starts its own.
            projects.remove(&handle);
            let project = Project::open(machine, params.config_file_name.as_ref());
            let text = project.types.as_ref().map_or_else(ToString::to_string, Clone::clone);
            let identity: String =
                Sha256::digest(text).iter().map(|byte| format!("{byte:02x}")).collect();
            let answer = json!({ "configIdentity": identity, "watchedFiles": project.watched });
            projects.insert(handle, project);
            answer
        }
        "transform" => {
            let project = projects.get(&handle);
            if params.file_name.ends_with(".aqt") {
                match project.map(|project| &project.types) {
                    Some(Ok(types)) => module(types),
                    Some(Err(error)) => problem(&params.content, 1, &error.to_string()),
                    None => problem(&params.content, 1, &project::OpenError::NotSetUp.to_string()),
                }
            } else {
                let machines = project.and_then(|project| project.machines.as_ref());
                let assigns = machines.is_some_and(|name| *name == slashed(&params.file_name));
                transform(&params.file_name, &params.content, assigns)
            }
        }
        "closeProject" => {
            projects.remove(&handle);
            Value::Null
        }
        _ => return None,
    })
}

fn module(text: &str) -> Value {
    json!({ "extension": ".ts", "text": text })
}

/// A path as TypeScript writes it.
fn slashed(path: &str) -> String {
    if cfg!(windows) { path.replace('\\', "/") } else { path.into() }
}

/// The data of a file as a module. The profiles that machines.yaml assigns are checked too.
fn transform(name: &str, content: &str, assigns: bool) -> Value {
    let read = if is_data_file(name) {
        to_json(name, content.as_bytes())
    } else {
        Err(Refused { line: 1, message: format!("unsupported data file {name}") })
    };
    let profiles = if assigns { assigned_profiles(content.as_bytes()).ok() } else { None };
    match (read, profiles) {
        (Err(_), Some(None)) => module("export default undefined;"),
        (Err(Refused { line, message }), Some(Some(_)) | None) => problem(content, line, &message),
        (Ok(data), profiles) => {
            let text =
                format!("const data = {{ value: {data} }} as const; export default data.value;");
            match profiles.flatten() {
                Some(profiles) => check_profiles(text, content, &profiles),
                None => module(&text),
            }
        }
    }
}

/// Has TypeScript compare each profile with those of `rig.ts`. A mapping shows what it finds on the line
/// of the entry, and for problems alone: a quick fix over the line would remove the machine id too.
fn check_profiles(mut text: String, content: &str, profiles: &[(u32, String)]) -> Value {
    text.push_str(
        "\ntype Name = import(\"aqt-rig\").ProfileNames<typeof import(\"./rig.ts\").default>;\n[",
    );
    let mut mappings = Vec::new();
    for (line, profile) in profiles {
        let name = Value::from(profile.as_str()).to_string();
        let (start, length) = line_of(content, *line);
        mappings.push([text.len(), name.len(), start, length, 1, 0]);
        let _ = write!(text, "{name},");
    }
    text.push_str("] satisfies readonly Name[];");
    json!({ "extension": ".ts", "text": text, "mappings": mappings })
}

fn problem(content: &str, line: u32, message: &str) -> Value {
    let (start, length) = line_of(content, line);
    json!({
        "extension": ".ts",
        "text": "declare const data: any; export default data;",
        "diagnostics": [{ "start": start, "length": length, "messageText": message, "code": 1 }],
    })
}

/// Where a line starts and how long it is, in bytes. A file that ends before it gives its last line.
fn line_of(content: &str, number: u32) -> (usize, usize) {
    let end_of = |start: usize| content[start..].find(['\r', '\n']).map(|at| start + at);
    let mut start = 0;
    for _ in 1..number {
        let Some(end) = end_of(start) else { break };
        start = end + if content[end..].starts_with("\r\n") { 2 } else { 1 };
    }
    (start, end_of(start).unwrap_or(content.len()) - start)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn lines_are_found_after_every_line_ending() {
        let content = "a\r\n\u{e9}\rb\nlast";
        let lines = [1, 2, 3, 4, 9].map(|number| line_of(content, number));
        assert_eq!(lines, [(0, 1), (3, 2), (6, 1), (8, 4), (8, 4)]);
    }

    #[test]
    fn a_broken_frame_is_an_error_and_not_the_end() {
        for frame in [
            "Content-L",
            "Content-Length: 42\r\n\r\n",
            "Content-Length: -1\r\n\r\n",
            "Content-Length: 999999999\r\n\r\n",
        ] {
            assert!(read_message(&mut frame.as_bytes()).is_err(), "{frame}");
        }
        assert!(read_message(&mut &b""[..]).is_ok_and(|message| message.is_none()));
    }
}
