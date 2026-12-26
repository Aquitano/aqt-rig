use rquickjs::{
    CatchResultExt, Context, Function, Module, Object, Runtime,
    loader::{BuiltinLoader, BuiltinResolver},
};
use serde::Deserialize;
use std::{
    collections::BTreeMap,
    fs,
    path::Path,
    time::{Duration, Instant},
};

#[derive(Deserialize)]
struct Program {
    modules: BTreeMap<String, String>,
    prelude: String,
    describe: String,
}

pub fn compare(dir: &Path, sample: &str) {
    let source = fs::read(dir.join(format!("{sample}.json"))).unwrap();
    let program: Program = serde_json::from_slice(&source).unwrap();
    let rt = Runtime::new().unwrap();
    rt.set_memory_limit(64 << 20);
    let deadline = Instant::now() + Duration::from_secs(5);
    rt.set_interrupt_handler(Some(Box::new(move || Instant::now() >= deadline)));
    let mut resolver = BuiltinResolver::default();
    let mut loader = BuiltinLoader::default();
    for (name, code) in program.modules {
        resolver.add_module(name.clone());
        loader.add_module(name, code);
    }
    rt.set_loader(resolver, loader);
    let context = Context::full(&rt).unwrap();
    let plan = context.with(|ctx| {
        let start = ctx
            .eval::<Function, _>(program.prelude)
            .catch(&ctx)
            .unwrap();
        let silent: Function = ctx.eval("() => {}").unwrap();
        let sites: Function = ctx
            .eval(
                r#"() => new Error().stack.split("\n")
            .map(line => line.match(/\(([^()]+\.ts:\d+:\d+)\)$/)?.[1]).filter(Boolean)"#,
            )
            .unwrap();
        start
            .call::<_, ()>((silent, sites.clone()))
            .catch(&ctx)
            .unwrap();
        for denied in ["Date.now()", "new Date()", "Math.random()"] {
            assert!(ctx.eval::<rquickjs::Value, _>(denied).catch(&ctx).is_err(), "{denied}");
        }
        for name in ["process", "fetch", "require", "XMLHttpRequest", "WebSocket"] {
            assert!(!ctx.globals().contains_key(name).unwrap(), "{name}");
        }
        let denied = Module::import(&ctx, "node:fs").catch(&ctx).unwrap();
        assert!(denied.finish::<Object>().catch(&ctx).is_err());
        if sample == "example" {
            let values: String = ctx.eval(r#"JSON.stringify([
                new Date(0).getTimezoneOffset(), new Date(0).toString(),
                new Date(0).toLocaleString(), new Date(0).getHours(),
                Date.parse("2026-01-02T03:04:05"), (1234.5).toLocaleString(),
                (1234.5).toLocaleString("de-DE"), "a".localeCompare("B"), "straße".toLocaleUpperCase()
            ])"#).catch(&ctx).unwrap();
            fs::write(dir.join("locale.json"), values).unwrap();
        }
        let entry = Module::import(&ctx, "rig.ts")
            .catch(&ctx)
            .unwrap()
            .finish::<Object>()
            .catch(&ctx)
            .unwrap();
        let describe = ctx
            .eval::<Function, _>(program.describe)
            .catch(&ctx)
            .unwrap();
        let finish = describe
            .call::<_, Function>((entry, sites))
            .catch(&ctx)
            .unwrap();
        ctx.drain_jobs().unwrap();
        let result = finish.call::<_, Object>(()).catch(&ctx).unwrap();
        ctx.json_stringify(result)
            .unwrap()
            .unwrap()
            .to_string()
            .unwrap()
    });
    fs::write(dir.join(format!("{sample}-quickjs.json")), plan).unwrap();
}
