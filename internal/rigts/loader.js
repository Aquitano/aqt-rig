// aqt-rig runs this with Deno, reading it from standard input:
//   deno run <permissions> - <repo URL> <entry URL> <URL of every file the entry imports>
// It evaluates rig.ts and writes what its default export describes to standard output as JSON.
// Anything rig.ts prints goes to standard error, so it never mixes with the result.

const [repo, ...files] = Deno.args;
const stdout = Deno.stdout;
const MODULE = Symbol.for("aqt-rig.module");
const RIG = Symbol.for("aqt-rig.rig");

function refuse(what, hint = "") {
  return () => {
    throw new Error(`aqt-rig: rig.ts must give the same result on every machine and every run, so it cannot ${what}${hint}`);
  };
}

const RealDate = Date;
globalThis.Date = class Date extends RealDate {
  constructor(...args) {
    if (args.length === 0) refuse("read the clock (new Date())", "; write the date as a literal")();
    super(...args);
  }
  static now = refuse("read the clock (Date.now())");
};
Date.parse = RealDate.parse;
Date.UTC = RealDate.UTC;
performance.now = refuse("read the clock (performance.now())");
Math.random = refuse("use Math.random()");
crypto.getRandomValues = refuse("use crypto.getRandomValues()");
crypto.randomUUID = refuse("use crypto.randomUUID()");
const environment = refuse("read the environment", "; declare a value that differs per machine in .env.schema and use it in a template");
Object.defineProperty(Deno, "env", { get: environment });
Object.defineProperty(globalThis, "process", { get: environment, configurable: true });
const network = refuse("use the network");
for (const name of ["fetch", "WebSocket", "EventSource"]) globalThis[name] = network;
const denied = {
  "start other programs": ["Command"],
  "use the network": ["connect", "connectTls", "listen", "listenTls", "resolveDns"],
  "read or write files": [
    "readFile", "readFileSync", "readTextFile", "readTextFileSync", "readDir", "readDirSync",
    "writeFile", "writeFileSync", "writeTextFile", "writeTextFileSync", "open", "openSync", "create", "createSync",
  ],
};
for (const [what, names] of Object.entries(denied)) {
  const hint = what === "read or write files" ? "; import what it needs from a .ts file instead" : "";
  for (const name of names) Object.defineProperty(Deno, name, { get: refuse(what, hint) });
}
Object.defineProperty(Deno, "stdout", { get: refuse("write to standard output", "; console.log prints to standard error") });
for (const name of ["log", "info", "debug", "dir", "table"]) console[name] = console.error;

function relative(url) {
  if (!url.startsWith(repo)) throw new Error(`aqt-rig: ${url} is outside the repo`);
  return decodeURIComponent(url.slice(repo.length));
}

function folder(url) {
  const path = relative(url);
  const slash = path.lastIndexOf("/");
  return slash < 0 ? "." : path.slice(0, slash);
}

const entry = await import(files[0]);
const config = entry.default;
if (!config || !config[RIG]) {
  throw new Error("aqt-rig: rig.ts must export default rig({ profiles: ... })");
}

// A module is named after the file and the export that hold it, such as common/rig.ts#git.
// One that is not exported is named after its file and its place among that file's modules.
const names = new Map();
for (const url of [...files].sort()) {
  const exports = await import(url);
  for (const [name, value] of Object.entries(exports)) {
    if (value && value[MODULE] && !names.has(value)) names.set(value, `${relative(url)}#${name}`);
  }
}
function nameOf(module) {
  const { url, index } = module[MODULE];
  if (!names.has(module)) names.set(module, `${relative(url)}#${index}`);
  return names.get(module);
}

const modules = {};
function describe(module) {
  const name = nameOf(module);
  if (name in modules) return name;
  const { url, spec } = module[MODULE];
  const out = { dir: folder(url) };
  for (const [key, value] of Object.entries(spec)) {
    if (key === "use") continue;
    out[key === "afterLink" ? "after-link" : key] = value;
  }
  modules[name] = out;
  return name;
}

// A profile includes each module once, after the modules it uses, in the order written.
function include(use) {
  const seen = new Set();
  const order = [];
  const visit = (module) => {
    if (!module || !module[MODULE]) throw new Error("aqt-rig: use lists something that is not a module(...)");
    if (seen.has(module)) return;
    seen.add(module);
    for (const used of module[MODULE].spec.use ?? []) visit(used);
    order.push(describe(module));
  };
  for (const module of use) visit(module);
  return order;
}

const profiles = {};
for (const [name, profile] of Object.entries(config.profiles)) {
  const { use = [], ...rest } = profile;
  profiles[name] = { ...rest, include: include(use) };
}

const result = { profiles, default: config.default ?? {}, modules };
await stdout.write(new TextEncoder().encode(JSON.stringify(result)));
