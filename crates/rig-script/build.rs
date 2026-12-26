//! Compiles the JavaScript of aqt-rig itself, which every run of `rig.ts` starts with, to the bytecode
//! of the engine. This script and the program use one version of the engine, so the two always fit.

use std::error::Error;
use std::path::Path;
use std::{env, fs};

use rquickjs::{CatchResultExt, Context, Module, Runtime, WriteOptions, WriteOptionsEndianness};

/// A script gives one function, which makes it a module whose default export that is.
const SCRIPT: &str = "export default ";

/// The name that a stack shows, the source and what goes before it, and the file of the bytecode.
const MODULES: [(&str, &str, &str, &str); 4] = [
    (".rig/aqt-rig.ts", "src/helper.js", "", "helper.bin"),
    ("/aqt-rig/quickjs.js", "src/prelude.js", SCRIPT, "quickjs.bin"),
    ("/aqt-rig/prelude.js", "../../internal/rigts/prelude.js", SCRIPT, "prelude.bin"),
    ("/aqt-rig/describe.js", "../../internal/rigts/describe.js", SCRIPT, "describe.bin"),
];

fn main() -> Result<(), Box<dyn Error>> {
    println!("cargo::rerun-if-changed=build.rs");
    let out = env::var("OUT_DIR")?;
    let context = Context::full(&Runtime::new()?)?;
    for (name, file, before, to) in MODULES {
        println!("cargo::rerun-if-changed={file}");
        let source = fs::read_to_string(file).map_err(|error| format!("read {file}: {error}"))?;
        let source = before.to_owned() + &source.replace("\r\n", "\n");
        let bytecode = context.with(|ctx| {
            // As every system that aqt-rig is built for.
            let endianness = WriteOptionsEndianness::Little;
            let options = WriteOptions { endianness, ..WriteOptions::default() };
            let module = Module::declare(ctx.clone(), name, source);
            let written = module.and_then(|module| module.write(options)).catch(&ctx);
            written.map_err(|error| format!("compile {file}: {error}"))
        })?;
        let to = Path::new(&out).join(to);
        fs::write(&to, bytecode).map_err(|error| format!("write {}: {error}", to.display()))?;
    }
    Ok(())
}
