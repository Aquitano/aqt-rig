// aqt-rig runs this with Node, reading it from standard input as an ES module:
//   node --permission --allow-fs-read=<repo> --input-type=module - <repo URL> <entry URL>
// It evaluates rig.ts and writes what its default export describes, and the files it loaded, to
// standard output as JSON. Anything rig.ts prints goes to standard error.

import { existsSync } from "node:fs";
import { registerHooks, stripTypeScriptTypes } from "node:module";

// Node loads its type stripper on first use, and the stripper needs the globals the loader
// takes away below, so it runs once first.
stripTypeScriptTypes("const loaded: boolean = true;");

const [repo, entryURL] = process.argv.slice(2);
const stdout = process.stdout;
const RealBuffer = Buffer;
const MODULE = Symbol.for("aqt-rig.module");
const RIG = Symbol.for("aqt-rig.rig");

function refuse(what, hint = "") {
  return function refused() {
    throw new Error(`aqt-rig: rig.ts must give the same result on every machine and every run, so it cannot ${what}${hint}`);
  };
}

// The helpers rig.ts imports from .rig/aqt-rig.ts come from aqt-rig itself, in HELPER, which
// aqt-rig puts before this loader. The file on disk is for an editor and tsc only.
const helperURL = repo + ".rig/aqt-rig.ts";
const helperSource = stripTypeScriptTypes(HELPER);
// ./$rig.ts is the same helpers, typed by .rig/types/<folder>/$rig.ts with the sources of the
// folder it is in, so only a file of that folder may import it.
const folderHelper = /\/\$rig\.ts$/;
const folderHelperSource = `export * from ${JSON.stringify(helperURL)};`;

// Every file rig.ts loads, which the lock file hashes. Only TypeScript and JavaScript files and
// JSON inside the repo load; a package, a URL, a built-in module and anything else is refused.
// The bytes of each file as Node evaluated them, so the lock file hashes what ran, not what is
// on disk after a save during the build.
const loaded = new Map();
const allowed = /\.(ts|mts|js|mjs|json)$/;
registerHooks({
  resolve(specifier, context, nextResolve) {
    if (specifier.startsWith("node:") || !/^(\.{0,2}\/|file:)/.test(specifier)) {
      throw new Error(`aqt-rig: rig.ts may import only files inside the repo, not ${specifier}`);
    }
    const inside = (url) => url.startsWith(repo) && !url.includes("/node_modules/") && allowed.test(new URL(url).pathname);
    const refused = (url) => new Error(`aqt-rig: rig.ts may import only .ts, .js and .json files inside the repo, not ${url}`);
    const wanted = new URL(specifier, context.parentURL ?? repo).href;
    if (/[?#]/.test(wanted)) {
      throw new Error(`aqt-rig: rig.ts may import a file only by its path, without a query or fragment, not ${specifier}`);
    }
    if (wanted === helperURL) return { url: helperURL, format: "module", shortCircuit: true };
    if (folderHelper.test(wanted) && wanted.startsWith(repo)) {
      if (new URL(".", wanted).href !== new URL(".", context.parentURL).href) {
        throw new Error(`aqt-rig: import $rig.ts only from the folder it is in, as ./$rig.ts, not ${specifier} from ${relative(context.parentURL)}`);
      }
      // tsc resolves ./$rig.ts to any of these before it looks in .rig/types.
      for (const name of ["$rig.ts", "$rig.tsx", "$rig.d.ts"]) {
        const real = new URL(name, wanted).href;
        if (existsSync(new URL(real))) {
          throw new Error(`aqt-rig: ${relative(real)} is a file of the repo, but ${name} is aqt-rig's name for the helpers of a folder; rename the file`);
        }
      }
      return { url: wanted, format: "module", shortCircuit: true };
    }
    if (!inside(wanted)) throw refused(wanted);
    const resolved = nextResolve(specifier, context);
    if (!inside(resolved.url)) throw refused(resolved.url);
    // Node names a module by its real path, so a resolved URL other than the one asked for went
    // through a link, whose target a merge could change without changing any hashed file.
    if (resolved.url !== wanted) throw new Error(`aqt-rig: rig.ts may not import through a link, as ${wanted} does`);
    return resolved;
  },
  load(url, context, nextLoad) {
    if (url === helperURL) return { format: "module", source: helperSource, shortCircuit: true };
    if (folderHelper.test(url) && url.startsWith(repo)) return { format: "module", source: folderHelperSource, shortCircuit: true };
    // The format follows the file's extension alone, so a package.json's type, which the lock
    // file does not hash, cannot change how an unchanged file runs.
    const path = new URL(url).pathname;
    const format = /\.(ts|mts)$/.test(path) ? "module-typescript" : /\.(js|mjs)$/.test(path) ? "module" : context.format;
    const result = nextLoad(url, { ...context, format });
    loaded.set(url, result.source == null ? null : RealBuffer.from(result.source).toString("base64"));
    return result;
  },
});

// A replaced constructor shares the real one's prototype, and that prototype's constructor points
// at the replacement, so neither Object.getPrototypeOf nor .constructor leads back to the real one.
function replaceConstructor(Real, Replacement) {
  Replacement.prototype = Real.prototype;
  Object.defineProperty(Real.prototype, "constructor", { value: Replacement, writable: true, configurable: true });
  return Replacement;
}
const RealDate = Date;
globalThis.Date = replaceConstructor(RealDate, function Date(...args) {
  if (!new.target) refuse("read the clock (Date())")();
  if (args.length === 0) refuse("read the clock (new Date())", "; write the date as a literal")();
  return Reflect.construct(RealDate, args, new.target);
});
Date.now = refuse("read the clock (Date.now())");
Date.parse = RealDate.parse;
Date.UTC = RealDate.UTC;
Math.random = refuse("use Math.random()");

// Intl and the toLocale methods default to the machine's locale and time zone, which Node on
// Windows reads from the system rather than the environment. en-US ends every list of locales, so
// it is the fallback when rig.ts names none or none that Node supports, and UTC is the time zone.
const LOCALE = "en-US";
const ZONE = "UTC";
const Locale = Intl.Locale;
const pinned = (locales) => [
  ...(locales === undefined ? [] : typeof locales === "string" || locales instanceof Locale ? [locales] : Array.from(locales)),
  LOCALE,
];
for (const name of ["DateTimeFormat", "NumberFormat", "Collator", "PluralRules", "RelativeTimeFormat", "ListFormat", "DisplayNames", "Segmenter", "DurationFormat"]) {
  const Real = Intl[name];
  if (!Real) continue;
  const zoned = name === "DateTimeFormat";
  const Pinned = function (locales, options) {
    const opts = zoned ? { timeZone: ZONE, ...options } : options;
    return new Real(pinned(locales), opts);
  };
  replaceConstructor(Real, Pinned);
  Pinned.supportedLocalesOf = Real.supportedLocalesOf;
  Intl[name] = Pinned;
}
// A DateTimeFormat formats the current time when it gets no date.
const formats = Intl.DateTimeFormat.prototype;
const undated = refuse("read the clock (Intl.DateTimeFormat without a date)", "; pass the date to format");
const realFormat = Object.getOwnPropertyDescriptor(formats, "format").get;
Object.defineProperty(formats, "format", {
  get() {
    const format = realFormat.call(this);
    return (date) => (date === undefined ? undated() : format(date));
  },
  configurable: true,
});
const realParts = formats.formatToParts;
formats.formatToParts = function formatToParts(date) {
  return date === undefined ? undated() : realParts.call(this, date);
};
const localeMethods = [
  [Date.prototype, ["toLocaleString", "toLocaleDateString", "toLocaleTimeString"], true],
  [Number.prototype, ["toLocaleString"], false],
  [BigInt.prototype, ["toLocaleString"], false],
  [Array.prototype, ["toLocaleString"], false],
  [String.prototype, ["localeCompare"], false, 1],
  [String.prototype, ["toLocaleUpperCase", "toLocaleLowerCase"], false, 0],
];
for (const [proto, names, zoned, at = 0] of localeMethods) {
  for (const name of names) {
    const real = proto[name];
    proto[name] = function (...args) {
      args[at] = pinned(args[at]);
      if (zoned) args[at + 1] = { timeZone: ZONE, ...args[at + 1] };
      return real.apply(this, args);
    };
  }
}
// What rig.ts prints goes to standard error. The real console also measures time (console.time)
// and prints through its own log, which a config could replace to read it, so only these stay.
const say = console.error.bind(console);
globalThis.console = Object.freeze({ log: say, info: say, debug: say, warn: say, error: say });

// A list of what to refuse is never complete: an Event carries a timestamp, a Buffer can hold
// memory nobody wrote, and Node adds globals with every release. So everything on the global
// object that is not plain JavaScript from this list is taken away, the known ones with the
// reason.
const PLAIN = new Set([
  "globalThis", "Infinity", "NaN", "undefined", "eval", "isFinite", "isNaN", "parseFloat", "parseInt",
  "decodeURI", "decodeURIComponent", "encodeURI", "encodeURIComponent", "escape", "unescape",
  "Object", "Function", "Boolean", "Symbol", "Number", "BigInt", "Math", "Date", "String", "RegExp", "JSON",
  "Error", "AggregateError", "EvalError", "RangeError", "ReferenceError", "SyntaxError", "TypeError", "URIError",
  "SuppressedError", "DisposableStack", "AsyncDisposableStack",
  "Array", "Int8Array", "Uint8Array", "Uint8ClampedArray", "Int16Array", "Uint16Array", "Int32Array", "Uint32Array",
  "Float16Array", "Float32Array", "Float64Array", "BigInt64Array", "BigUint64Array", "ArrayBuffer", "DataView",
  "Map", "Set", "WeakMap", "WeakSet", "Promise", "Proxy", "Reflect", "Iterator", "Intl",
  "console", "structuredClone", "queueMicrotask", "TextEncoder", "TextDecoder", "URL", "URLSearchParams", "atob", "btoa",
]);
const machine = ["read the environment or the machine", "; declare a value that differs per machine in .env.schema and use it in a template"];
const KNOWN = {
  process: machine,
  navigator: machine,
  performance: ["read the clock (performance)"],
  Atomics: ["wait for time to pass (Atomics)"],
  crypto: ["use crypto"],
  fetch: ["use the network"],
  WebSocket: ["use the network"],
  EventSource: ["use the network"],
  setTimeout: ["wait for time to pass (setTimeout)"],
  setInterval: ["wait for time to pass (setInterval)"],
  setImmediate: ["wait for time to pass (setImmediate)"],
  WeakRef: ["depend on when memory is collected (WeakRef)"],
  FinalizationRegistry: ["depend on when memory is collected (FinalizationRegistry)"],
};
const others = Object.getOwnPropertyNames(globalThis).filter((name) => !PLAIN.has(name));
// Node loads some globals when they are first touched, and they need other globals while they
// load, so each is touched once before any is taken away.
for (const name of others) {
  try {
    void globalThis[name];
  } catch {}
}
for (const name of others) {
  const [what, hint] = KNOWN[name] ?? [`use ${name}`, ", which is not part of the plain JavaScript a config needs"];
  Object.defineProperty(globalThis, name, { get: refuse(what, hint), configurable: true });
}
// Loading them leaves entries under symbols, such as the network dispatcher, which cannot be
// deleted but can be emptied.
for (const key of Object.getOwnPropertySymbols(globalThis)) {
  if (!Reflect.deleteProperty(globalThis, key)) globalThis[key] = undefined;
}

function relative(url) {
  return decodeURIComponent(url.slice(repo.length));
}

function folder(url) {
  const path = relative(url);
  const slash = path.lastIndexOf("/");
  return slash < 0 ? "." : path.slice(0, slash);
}

let entry;
try {
  entry = await import(entryURL);
} catch (error) {
  if (error?.code === "ERR_UNSUPPORTED_TYPESCRIPT_SYNTAX") {
    const where = String(error.stack ?? "").match(/file:\/\/\/[^\s:)]+(?::\d+)?/)?.[0] ?? "";
    throw new Error(
      `aqt-rig: Node runs rig.ts by removing its types, so it supports only TypeScript that is types alone; ` +
        `replace an enum with a union of literals or an object, and a namespace with a module ${where}\n${error.message}`,
    );
  }
  throw error;
}
const config = entry.default;
if (!config || !config[RIG]) {
  throw new Error("aqt-rig: rig.ts must export default rig({ profiles: ... })");
}

// A module is named after the file and the export that hold it, such as common/rig.ts#git.
// One that is not exported is named after its file and its place among that file's modules.
const names = new Map();
const exportNames = new Map();
for (const url of [...loaded.keys()].sort()) {
  if (!/\.(ts|mts|js|mjs)$/.test(url)) continue;
  const exports = await import(url);
  for (const [name, value] of Object.entries(exports)) {
    if (value && value[MODULE] && !names.has(value)) {
      names.set(value, `${relative(url)}#${name}`);
      exportNames.set(value, name);
    }
  }
}
function nameOf(module) {
  const { url, index } = module[MODULE];
  if (!names.has(module)) names.set(module, `${relative(url)}#${index}`);
  return names.get(module);
}

function what(module) {
  const { url, index } = module[MODULE];
  const file = relative(url);
  return exportNames.has(module) ? `the export ${exportNames.get(module)} of ${file}` : `the unexported module ${index} of ${file}`;
}

const modules = Object.create(null);
const owners = new Map();
function describe(module) {
  const name = nameOf(module);
  const owner = owners.get(name);
  if (owner === module) return name;
  if (owner) throw new Error(`aqt-rig: ${what(owner)} and ${what(module)} are both named ${name}; rename the export`);
  owners.set(name, module);
  const { url, spec } = module[MODULE];
  const out = Object.assign(Object.create(null), { dir: folder(url) });
  for (const [key, value] of Object.entries(spec)) {
    if (key === "use") continue;
    out[key === "afterLink" ? "after-link" : key] = value;
  }
  modules[name] = out;
  return name;
}

// A profile includes each module once, after the modules it uses, in the order written.
function include(use) {
  const done = new Set();
  const active = [];
  const order = [];
  const visit = (module) => {
    if (!module || !module[MODULE]) throw new Error("aqt-rig: use lists something that is not a module(...)");
    if (done.has(module)) return;
    const at = active.indexOf(module);
    if (at >= 0) {
      throw new Error(`aqt-rig: modules use each other in a cycle: ${[...active.slice(at), module].map(nameOf).join(" uses ")}`);
    }
    active.push(module);
    for (const used of module[MODULE].spec.use ?? []) visit(used);
    active.pop();
    done.add(module);
    order.push(describe(module));
  };
  for (const module of use) visit(module);
  return order;
}

const profiles = Object.create(null);
for (const [name, profile] of Object.entries(config.profiles)) {
  const { use = [], ...rest } = profile;
  profiles[name] = { ...rest, include: include(use) };
}

const files = Object.fromEntries([...loaded].map(([url, source]) => [relative(url), source]).sort());
const result = { profiles, default: config.default ?? {}, modules };
if (config.skills) result.skills = config.skills;
stdout.write(JSON.stringify({ files, config: result }));
