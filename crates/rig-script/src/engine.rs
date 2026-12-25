//! One run of `rig.ts` in QuickJS, which gets nothing of the machine but the modules of the repo.

use std::cell::{Cell, RefCell};
use std::cmp::Ordering;
use std::path::Path;
use std::rc::Rc;
use std::sync::{Arc, atomic};
use std::time::Instant;

use icu_collator::{Collator, CollatorBorrowed, options::CollatorOptions};
use rquickjs::context::intrinsic;
use rquickjs::convert::Coerced;
use rquickjs::loader::{ImportAttributes, Loader, Resolver};
use rquickjs::module::Declared;
use rquickjs::promise::PromiseState;
use rquickjs::{
    CatchResultExt, CaughtError, Context, Ctx, Error, Exception, FromJs, Function, Module, Object,
    Persistent, Promise, Runtime, Value,
};

use crate::imports::{ENTRY, Graph, HELPER};
use crate::location::quoted;
use crate::typescript::{self, IMPORT_LINE, Position};
use crate::{BuildError, Limits, Reason, date};

/// The largest stack rquickjs limits. It takes the limit away for a larger one.
const LARGEST_STACK: usize = 16 << 20;
/// What a plain call takes of it at most on Linux and macOS.
const CALL_STACK: usize = LARGEST_STACK / 10_000;
/// What the parser and the engine's own functions need beyond the calls of JavaScript.
const SPARE_STACK: usize = typescript::STACK + (2 << 20);

/// A module of aqt-rig itself, as the build script compiled it.
struct Compiled(&'static [u8]);

macro_rules! compiled {
    ($file:literal) => {
        Compiled(include_bytes!(concat!(env!("OUT_DIR"), "/", $file)))
    };
}

const HELPER_CODE: Compiled = compiled!("helper.bin");
const OWN_PRELUDE: Compiled = compiled!("quickjs.bin");
const PRELUDE: Compiled = compiled!("prelude.bin");
const DESCRIBE: Compiled = compiled!("describe.bin");

impl Compiled {
    #[allow(unsafe_code)]
    fn declare<'js>(&self, ctx: &Ctx<'js>) -> rquickjs::Result<Module<'js, Declared>> {
        // SAFETY: only `compiled!` makes one, from what the build script wrote with this engine.
        unsafe { Module::load(ctx.clone(), self.0) }
    }
}

type Globals = (
    intrinsic::Date,
    intrinsic::Eval,
    intrinsic::RegExpCompiler,
    intrinsic::RegExp,
    intrinsic::Json,
    intrinsic::Proxy,
    intrinsic::MapSet,
    intrinsic::TypedArrays,
    intrinsic::Promise,
);

fn call_stack(limits: &Limits) -> usize {
    LARGEST_STACK.min(limits.calls as usize * CALL_STACK)
}

pub fn stack_size(limits: &Limits) -> usize {
    call_stack(limits) + SPARE_STACK
}

/// The plan as JSON, and the modules it came from.
pub struct Evaluated {
    pub plan: String,
    pub graph: Graph,
}

/// Runs `rig.ts` on a thread whose stack is `stack_size`. `print` gets each line it prints, and `answer`
/// what it gives, before the engine frees its memory.
pub fn run(
    repo: &Path,
    limits: &Limits,
    deadline: Instant,
    print: impl Fn(String) + 'static,
    answer: impl FnOnce(Result<Evaluated, BuildError>),
) {
    let shared = Shared(Rc::new(State {
        graph: RefCell::new(Graph::new(repo)),
        refusals: RefCell::default(),
        stack_of: RefCell::default(),
    }));
    let late = Rc::new(Cell::new(false));
    let (runtime, context) = match engine(limits, deadline, &late, &shared) {
        Ok(engine) => engine,
        Err(error) => return answer(Err(BuildError::engine(error))),
    };
    let plan = context.with(|ctx| {
        let run = Run { ctx: ctx.clone(), shared: shared.clone() };
        let plan = run.plan(print).map_err(|error| run.explain(error, limits));
        shared.0.refusals.borrow_mut().clear();
        shared.0.stack_of.borrow_mut().take();
        plan
    });
    let plan = if late.get() { Err(BuildError::late(limits)) } else { plan };
    let cut_off = matches!(
        plan,
        Err(BuildError { reason: Reason::Memory | Reason::Calls | Reason::Time, .. })
    );
    answer(match plan {
        Ok(plan) if plan.len() > limits.result => {
            let most = limits.result >> 20;
            let text = format!("rig.ts evaluated to more than {most} MiB, which no config needs");
            Err(BuildError::new(Reason::Result, text))
        }
        plan => plan.map(|plan| Evaluated { plan, graph: shared.0.graph.take() }),
    });
    if cut_off {
        // A run cut off in the middle can leave objects that QuickJS aborts the process over.
        std::mem::forget((context, runtime));
    }
}

fn engine(
    limits: &Limits,
    deadline: Instant,
    late: &Rc<Cell<bool>>,
    shared: &Shared,
) -> rquickjs::Result<(Runtime, Context)> {
    let runtime = Runtime::new()?;
    runtime.set_memory_limit(limits.memory);
    runtime.set_max_stack_size(call_stack(limits));
    let (late, stop) = (Rc::clone(late), Arc::clone(&limits.stop));
    runtime.set_interrupt_handler(Some(Box::new(move || {
        let is_over = || stop.load(atomic::Ordering::Relaxed) || Instant::now() >= deadline;
        late.set(late.get() || is_over());
        late.get()
    })));
    runtime.set_loader(shared.clone(), shared.clone());
    let context = Context::custom::<Globals>(&runtime)?;
    Ok((runtime, context))
}

fn broken(error: Error) -> BuildError {
    BuildError::engine(error)
}

struct State {
    graph: RefCell<Graph>,
    /// The errors that stand for a refused import, which rig.ts may catch.
    refusals: RefCell<Vec<(Persistent<Value<'static>>, BuildError)>>,
    /// Gives the engine's own stack of an error, which rig.ts cannot replace.
    stack_of: RefCell<Option<Persistent<Function<'static>>>>,
}

#[derive(Clone)]
struct Shared(Rc<State>);

impl Shared {
    fn refuse(&self, ctx: &Ctx<'_>, refusal: BuildError) -> Error {
        match Exception::from_message(ctx.clone(), &refusal.to_string()) {
            Ok(error) => {
                let value = error.into_object().into_value();
                self.0.refusals.borrow_mut().push((Persistent::save(ctx, value.clone()), refusal));
                ctx.throw(value)
            }
            Err(error) => error,
        }
    }
}

impl Resolver for Shared {
    fn resolve<'js>(
        &mut self,
        ctx: &Ctx<'js>,
        base: &str,
        name: &str,
        _: Option<ImportAttributes<'js>>,
    ) -> rquickjs::Result<String> {
        let (specifier, line) = match name.rsplit_once(IMPORT_LINE) {
            Some((specifier, line)) => (specifier, line.parse().ok()),
            None => (name, None),
        };
        let resolved = self.0.graph.borrow_mut().resolve(base, specifier, line);
        resolved.map_err(|refusal| self.refuse(ctx, refusal))
    }
}

impl Loader for Shared {
    fn load<'js>(
        &mut self,
        ctx: &Ctx<'js>,
        name: &str,
        _: Option<ImportAttributes<'js>>,
    ) -> rquickjs::Result<Module<'js, Declared>> {
        let loaded = self
            .0
            .graph
            .borrow_mut()
            .load(name)
            .map(|loaded| (loaded.url.clone(), loaded.path.clone(), loaded.code().to_owned()));
        // The graph is free again here, since the engine reads it for the stack of an error.
        let (url, path, code) = loaded.map_err(|refusal| self.refuse(ctx, refusal))?;
        let module = if name == HELPER {
            HELPER_CODE.declare(ctx)?
        } else {
            Module::declare(ctx.clone(), name, code)?
        };
        let meta = module.meta()?;
        meta.set("url", url)?;
        meta.set("filename", path.to_string_lossy().as_ref())?;
        meta.set("dirname", path.parent().unwrap_or(&path).to_string_lossy().as_ref())?;
        Ok(module)
    }
}

/// One frame of a stack, innermost first.
struct Frame {
    function: String,
    /// Where it stands in a file of the repo.
    place: Option<(String, Position)>,
}

impl Frame {
    fn text(&self) -> String {
        let place = match &self.place {
            Some((file, at)) => format!("{file}:{}:{}", at.line, at.column),
            None => "native".into(),
        };
        if self.function.is_empty() { place } else { format!("{} ({place})", self.function) }
    }
}

fn frames(graph: &Graph, stack: &str) -> Vec<Frame> {
    stack
        .lines()
        .filter_map(|line| line.trim_start().strip_prefix("at "))
        .map(|line| {
            // A file or a function may have a parenthesis in its name, so a place is one only for a known file.
            let place = |text: &str| {
                let mut parts = text.rsplitn(3, ':');
                let (column, line, file) =
                    (parts.next()?.parse().ok()?, parts.next()?.parse().ok()?, parts.next()?);
                Some((file.to_owned(), graph.own(file)?.source_position(line, column)?))
            };
            let inside = line.strip_suffix(')').unwrap_or(line);
            let starts = line.match_indices(" (").map(|(at, _)| (at, at + 2));
            let found = std::iter::once((0, 0)).chain(starts).find_map(|(end, start)| {
                place(inside.get(start..)?).map(|place| (line[..end].to_owned(), place))
            });
            let (function, place) = match found {
                Some((function, place)) => (function, Some(place)),
                None => {
                    (line.rsplit_once(" (").map_or(line, |(function, _)| function).to_owned(), None)
                }
            };
            Frame {
                function: if function.starts_with(['<', '[']) { String::new() } else { function },
                place,
            }
        })
        .collect()
}

struct Run<'js> {
    ctx: Ctx<'js>,
    shared: Shared,
}

/// Why the run ended early: a value rig.ts threw, or something that is already explained.
enum Stop<'js> {
    Thrown(Value<'js>),
    Explained(BuildError),
}

type Step<'js, T> = Result<T, Stop<'js>>;

impl<'js> Run<'js> {
    fn caught<T>(&self, result: rquickjs::Result<T>) -> Step<'js, T> {
        result.catch(&self.ctx).map_err(|error| match error {
            CaughtError::Exception(exception) => Stop::Thrown(exception.into_object().into_value()),
            CaughtError::Value(value) => Stop::Thrown(value),
            CaughtError::Error(error) => Stop::Explained(broken(error)),
        })
    }

    /// Runs one of aqt-rig's own scripts, and gives its function.
    fn script(&self, script: &Compiled) -> Step<'js, Function<'js>> {
        let (module, done) = self.caught(script.declare(&self.ctx).and_then(Module::eval))?;
        self.settled(&done)?;
        self.caught(module.get("default"))
    }

    fn jobs(&self) -> Step<'js, ()> {
        self.ctx.drain_jobs().or_else(|error| {
            let value = self.caught(error.into_value(&self.ctx))?;
            Err(Stop::Thrown(value))
        })
    }

    fn plan(&self, print: impl Fn(String) + 'static) -> Step<'js, String> {
        let host = self.caught(self.host())?;
        let own: Object = self.caught(self.script(&OWN_PRELUDE)?.call((host,)))?;
        let stack_of: Function = self.caught(own.get("stackOf"))?;
        self.shared.0.stack_of.replace(Some(Persistent::save(&self.ctx, stack_of)));
        let sites: Function = self.caught(own.get("sites"))?;
        let print = self
            .caught(Function::new(self.ctx.clone(), move |line: Coerced<String>| print(line.0)))?;
        self.caught(self.script(&PRELUDE)?.call::<_, ()>((print, sites.clone())))?;

        let entry =
            self.caught(self.shared.clone().resolve(&self.ctx, "", &format!("./{ENTRY}"), None))?;
        let entry = self.caught(self.shared.clone().load(&self.ctx, &entry, None))?;
        let (entry, done) = self.caught(entry.eval())?;
        self.jobs()?;
        self.settled(&done)?;

        let describe = self.script(&DESCRIBE)?;
        let plan: Value = self.caught(describe.call((self.caught(entry.namespace())?, sites)))?;
        self.jobs()?;
        let Some(plan) = plan.into_function() else {
            return Err(Stop::Explained(BuildError::config(
                "aqt-rig: rig.ts must export default rig({ profiles: ... })",
            )));
        };
        let plan: Value = self.caught(plan.call(()))?;
        let text = self.caught(self.ctx.json_stringify(plan))?;
        self.caught(text.map_or(Ok("null".into()), |text| text.to_string()))
    }

    fn settled(&self, promise: &Promise<'js>) -> Step<'js, ()> {
        match promise.state() {
            PromiseState::Resolved => Ok(()),
            PromiseState::Pending => Err(Stop::Explained(BuildError::config(format!(
                "{ENTRY} waits for something that never happens"
            )))),
            PromiseState::Rejected => {
                self.caught(promise.result::<Value>().unwrap_or(Err(Error::Unknown))).map(|_| ())
            }
        }
    }

    /// The functions that src/prelude.js calls.
    fn host(&self) -> rquickjs::Result<Object<'js>> {
        let host = Object::new(self.ctx.clone())?;
        let shared = self.shared.clone();
        host.set(
            "sites",
            Function::new(self.ctx.clone(), move |stack: String| -> Vec<String> {
                let own = frames(&shared.0.graph.borrow(), &stack).into_iter();
                own.filter(|frame| frame.place.is_some())
                    .map(|frame| Frame { function: String::new(), ..frame }.text())
                    .collect()
            })?,
        )?;
        let shared = self.shared.clone();
        host.set(
            "readable",
            Function::new(self.ctx.clone(), move |stack: String| -> String {
                frames(&shared.0.graph.borrow(), &stack)
                    .iter()
                    .map(|frame| format!("\tat {}\n", frame.text()))
                    .collect()
            })?,
        )?;
        host.set(
            "parseDate",
            Function::new(self.ctx.clone(), |text: String| date::parse(&text).unwrap_or(f64::NAN))?,
        )?;
        let collator: RefCell<Option<CollatorBorrowed<'static>>> = RefCell::default();
        host.set(
            "compare",
            Function::new(
                self.ctx.clone(),
                move |a: String, b: String| -> rquickjs::Result<i32> {
                    let mut collator = collator.borrow_mut();
                    if collator.is_none() {
                        *collator = Some(
                            Collator::try_new(Default::default(), CollatorOptions::default())
                                .map_err(|_| Error::Unknown)?,
                        );
                    }
                    Ok(
                        match collator
                            .as_ref()
                            .map_or(Ordering::Equal, |collator| collator.compare(&a, &b))
                        {
                            Ordering::Less => -1,
                            Ordering::Equal => 0,
                            Ordering::Greater => 1,
                        },
                    )
                },
            )?,
        )?;
        Ok(host)
    }

    fn explain(&self, stop: Stop<'js>, limits: &Limits) -> BuildError {
        let value = match stop {
            Stop::Explained(error) => return error,
            Stop::Thrown(value) => value,
        };
        for (error, refusal) in self.shared.0.refusals.borrow().iter() {
            if error.clone().restore(&self.ctx).is_ok_and(|error| error == value) {
                return refusal.clone();
            }
        }
        let said = Coerced::<String>::from_js(&self.ctx, value.clone())
            .map_or_else(|_| "an object without a text".into(), |text| text.0);
        // The engine throws null when nothing is left for an error either.
        if said == "InternalError: out of memory" || value.is_null() && self.is_full() {
            return BuildError::new(
                Reason::Memory,
                format!(
                    "aqt-rig: rig.ts used more than {} MiB of memory, which no config needs",
                    limits.memory >> 20
                ),
            );
        }
        let said = shortened(said, limits.printed);
        let graph = self.shared.0.graph.borrow();
        let first = self.stack(&value).and_then(|stack| {
            // The first frame is the class then, which did not run.
            let class = said == "TypeError: class constructors must be invoked with 'new'";
            frames(&graph, &stack)
                .into_iter()
                .skip(usize::from(class))
                .find(|frame| frame.place.is_some())
        });
        if said == "RangeError: Maximum call stack size exceeded" {
            let at = first.map_or_else(String::new, |frame| format!("\n at {}", frame.text()));
            return BuildError::new(
                Reason::Calls,
                format!("{said}, at about {} calls{at}", limits.calls),
            );
        }
        if let Some((text, file, line)) = missing_export(&graph, &said) {
            return BuildError::located(text, &file, line);
        }
        match first.map(|frame| (frame.text(), frame.place)) {
            Some((at, Some((file, position)))) => {
                BuildError::located(format!("{said} at {at}"), &file, position.line)
            }
            _ => BuildError::config(said),
        }
    }

    fn is_full(&self) -> bool {
        let full = rquickjs::String::from_str(self.ctx.clone(), &"x".repeat(1 << 20)).is_err();
        if full {
            self.ctx.catch();
        }
        full
    }

    fn stack(&self, value: &Value<'js>) -> Option<String> {
        let stack_of = self.shared.0.stack_of.borrow().clone()?.restore(&self.ctx).ok()?;
        let stack: rquickjs::Result<String> = stack_of.call((value.clone(),));
        // A value that is no error has no stack, and asking for one throws.
        if stack.is_err() {
            self.ctx.catch();
        }
        stack.ok()
    }
}

fn shortened(mut text: String, most: usize) -> String {
    let whole = text.len();
    if whole > most {
        text.truncate(text.floor_char_boundary(most));
        text.push_str(&format!("... and {} bytes more", whole - most));
    }
    text
}

/// Go's words for an import of a name its module does not export, and where the import stands.
fn missing_export(graph: &Graph, said: &str) -> Option<(String, String, u32)> {
    let (_, rest) = said.strip_prefix("SyntaxError: ")?.split_once("export '")?;
    let (export, rest) = rest.split_once("' in module '")?;
    let (file, import) = graph.importer(rest.rsplit_once('\'')?.0, export)?;
    let text = format!(
        "SyntaxError: The requested module {} does not provide an export named {} at {file}:{}:1",
        quoted(&import.specifier),
        quoted(export),
        import.statement
    );
    Some((text, file.into(), import.statement))
}
