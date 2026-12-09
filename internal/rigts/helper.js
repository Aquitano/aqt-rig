var __knownSymbol = (name, symbol) => (symbol = Symbol[name]) ? symbol : /* @__PURE__ */ Symbol.for("Symbol." + name);
var __forAwait = (obj, it, method) => (it = obj[__knownSymbol("asyncIterator")]) ? it.call(obj) : (obj = obj[__knownSymbol("iterator")](), it = {}, method = (key, fn) => (fn = obj[key]) && (it[key] = (arg) => new Promise((yes, no, done) => (arg = fn.call(obj, arg), done = arg.done, Promise.resolve(arg.value).then((value) => yes({ value, done }), no)))), method("next"), method("return"), it);
const REF = /* @__PURE__ */ Symbol("aqt-rig.ref");
const CONDITION = /* @__PURE__ */ Symbol("aqt-rig.condition");
const CHECK = /* @__PURE__ */ Symbol("aqt-rig.check");
const PROFILE = /* @__PURE__ */ Symbol("aqt-rig.profile");
const RIG = /* @__PURE__ */ Symbol.for("aqt-rig.rig");
const OPEN = "\uE000";
const CLOSE = "\uE001";
const marked = [];
function fail(message) {
  throw new Error(`aqt-rig: ${message}`);
}
function refOf(value) {
  return typeof value === "object" && value !== null ? value[REF] : void 0;
}
function isCondition(what, encoded) {
  return (value) => {
    if (typeof value !== "string" && typeof value !== "number" && typeof value !== "boolean") {
      fail(`${what}.is() compares with a string, a number or a boolean`);
    }
    return Object.freeze({ [CONDITION]: { is: [{ $rig: encoded }, value] } });
  };
}
function makeRef(what, encoded, more = {}) {
  const data = { encoded };
  return Object.freeze({
    [REF]: data,
    toString: () => {
      marked.push(data);
      return `${OPEN}${marked.length - 1}${CLOSE}`;
    },
    toJSON: () => fail(`${what} is known only on the machine, so JSON.stringify cannot read it`),
    is: isCondition(what, encoded),
    ...more
  });
}
export const env = (() => {
  const made = /* @__PURE__ */ new Map();
  return new Proxy(/* @__PURE__ */ Object.create(null), {
    get(_, name) {
      if (typeof name !== "string") return void 0;
      if (!made.has(name)) {
        const what = `env.${name}`;
        made.set(name, makeRef(what, { env: name }, {
          or: (fallback) => makeRef(`${what}.or(...)`, { env: name, or: encode(fallback, `the fallback of ${what}`) })
        }));
      }
      return made.get(name);
    },
    set: () => fail("env is read only: .env.schema declares the values, and .env.local sets them")
  });
})();
export function fmt(strings, ...values) {
  const where = "fmt`...`";
  const parts = [];
  strings.forEach((text2, i) => {
    for (const part of splitMarks(text2, where)) parts.push(part);
    if (i < values.length) {
      const value = values[i];
      if (typeof value !== "string" && typeof value !== "number" && !refOf(value)) {
        fail(`${where} takes a string, a number or a value of the machine between its texts`);
      }
      parts.push(encode(value, where));
    }
  });
  return makeRef(where, { fmt: parts });
}
function check(encoded) {
  return Object.freeze({ [CHECK]: encoded });
}
function command(kind) {
  const written = (raw) => (raw ?? "").replace(/\\(`|\$\{)/g, "$1");
  return (strings, ...values) => {
    const where = `${kind}\`...\``;
    let text2 = written(strings.raw[0]);
    for (let i = 0; i < values.length; i++) {
      const value = values[i];
      if (refOf(value)) fail(`${where} cannot hold a value of the machine, which only apply knows: name it in the step's env, as env: { NAME: env.NAME }, and read "$NAME"`);
      if (typeof value !== "string" && (typeof value !== "number" || !Number.isFinite(value))) fail(`${where} takes a string or a number between its texts`);
      text2 += String(value) + written(strings.raw[i + 1]);
    }
    if (text2.includes(OPEN) || text2.includes(CLOSE)) fail(`${where} holds a value of the machine in a string, which only apply knows: name it in the step's env, and read "$NAME"`);
    return check({ [kind]: text2 });
  };
}
export const shell = command("shell");
export const pwsh = command("pwsh");
export function script(path) {
  return check({ script: text(path, "script()") });
}
export function installer(url) {
  if (!text(url, "installer()").startsWith("https://")) fail(`installer() takes an https:// URL, not ${url}`);
  return check({ installer: url });
}
export function isLink(path) {
  return check({ isLink: text(path, "isLink()") });
}
export function exists(path) {
  return check({ exists: text(path, "exists()") });
}
export function onPath(command2) {
  return check({ onPath: text(command2, "onPath()") });
}
export function unchanged(path) {
  return check({ unchanged: text(path, "unchanged()") });
}
function text(value, where) {
  if (typeof value !== "string" || value === "") fail(`${where} takes a text that is not empty`);
  if (value.includes(OPEN) || value.includes(CLOSE)) fail(`${where} takes a text the build knows, not a value of the machine`);
  return value;
}
function splitMarks(value, where) {
  const parts = [];
  let rest = value;
  for (; ; ) {
    const open = rest.indexOf(OPEN);
    if (open < 0) break;
    const close = rest.indexOf(CLOSE, open);
    const data = close < 0 ? void 0 : marked[Number(rest.slice(open + 1, close))];
    if (!data || !/^\d+$/.test(rest.slice(open + 1, close))) {
      fail(`${where} holds a value of the machine that was changed as text; only \`\${...}\` and fmt can place one`);
    }
    if (open > 0) parts.push(rest.slice(0, open));
    parts.push({ $rig: data.encoded });
    rest = rest.slice(close + 1);
  }
  if (rest.includes(CLOSE)) fail(`${where} holds a value of the machine that was changed as text; only \`\${...}\` and fmt can place one`);
  if (rest !== "" || parts.length === 0) parts.push(rest);
  return parts;
}
function encode(value, where) {
  const ref = refOf(value);
  if (ref) return { $rig: ref.encoded };
  switch (typeof value) {
    case "string": {
      const parts = splitMarks(value, where);
      return parts.length === 1 && typeof parts[0] === "string" ? parts[0] : { $rig: { fmt: parts } };
    }
    case "number":
      if (!Number.isFinite(value)) fail(`${where} holds ${value}, which no file can hold`);
      return value;
    case "boolean":
      return value;
    case "object": {
      if (value === null) return null;
      if (Array.isArray(value)) return value.map((item, i) => encode(item, `${where}[${i}]`));
      const proto = Object.getPrototypeOf(value);
      if (proto !== Object.prototype && proto !== null) fail(`${where} holds an object that is not plain data`);
      const out = /* @__PURE__ */ Object.create(null);
      for (const [key, item] of Object.entries(value)) {
        if (key === "$rig") fail(`${where} has a key named $rig, which aqt-rig keeps for itself`);
        if (key.includes(OPEN) || key.includes(CLOSE)) fail(`${where} has a key that holds a value of the machine, which only apply knows; a key is text the build knows`);
        if (item === void 0) continue;
        out[key] = encode(item, `${where}.${key}`);
      }
      return out;
    }
  }
  return fail(`${where} holds a ${typeof value}, which no file can hold`);
}
const engine = globalThis;
let sites = engine[/* @__PURE__ */ Symbol.for("aqt-rig.sites")] ?? (() => []);
delete engine[/* @__PURE__ */ Symbol.for("aqt-rig.sites")];
let late;
function record(recorder, id, call) {
  const [at = "", ...via] = sites();
  const entry = { id, at, via, ...call };
  if (recorder.conditions.length > 0) entry.when = [...recorder.conditions];
  if (recorder.plugin !== void 0) entry.plugin = recorder.plugin;
  recorder.calls.push(entry);
}
function homePath(value, where, allowHome = false) {
  const path = text(value, where);
  if (path !== "~" || !allowHome) {
    if (!path.startsWith("~/") || path === "~/") fail(`${where} takes a path under ~/, not ${path}`);
  }
  return path;
}
function checkOf(value, where, os) {
  const encoded = typeof value === "object" && value !== null ? value[CHECK] : void 0;
  if (!encoded) fail(`${where} takes isLink(), exists(), onPath(), unchanged(), shell\`...\`, script() and their like, not a bare ${typeof value}`);
  if ("pwsh" in encoded && os !== "windows") fail(`${where} is PowerShell, which only a Windows profile's steps run`);
  return encoded;
}
function envOf(env2, where) {
  if (typeof env2 !== "object" || env2 === null || Array.isArray(env2)) fail(`${where}: env is an object of names and values`);
  const out = /* @__PURE__ */ Object.create(null);
  for (const [name, value] of Object.entries(env2)) {
    if (value === void 0) continue;
    if (typeof value === "object" && !refOf(value)) fail(`${where}: env.${name} is a string, a number, a boolean or a value of the machine`);
    out[name] = encode(value, `${where}: env.${name}`);
  }
  return out;
}
function machine(recorder) {
  const fact = (name) => makeRef(`m.${name}`, { fact: name });
  const file = (format) => (target, doc) => {
    const where = `m.${format}()`;
    const path = homePath(target, where);
    record(recorder, `file:${path}`, { kind: "file", format, target: path, doc: encode(doc, path) });
  };
  const m = {
    os: recorder.os,
    home: fact("home"),
    user: fact("user"),
    hostname: fact("hostname"),
    arch: fact("arch"),
    ...recorder.os === "linux" && { wsl: fact("wsl") },
    link(target, source, options) {
      const path = homePath(target, "m.link()");
      const call = { kind: "link", target: path, source: text(source, "m.link()") };
      if (options !== void 0) {
        const sync = syncOf(options);
        if (sync !== void 0) call.sync = sync;
      }
      record(recorder, `link:${path}`, call);
    },
    clean(...folders) {
      record(recorder, `clean:${recorder.calls.length}`, {
        kind: "clean",
        folders: folders.map((folder) => homePath(folder, "m.clean()", true))
      });
    },
    json: file("json"),
    toml: file("toml"),
    ini: file("ini"),
    gitconfig: file("gitconfig"),
    text: file("text"),
    step(name, step) {
      const where = `m.step(${JSON.stringify(name)})`;
      for (const key of typeof step === "object" && step !== null ? Object.keys(step) : []) {
        if (key !== "env" && key !== "check" && key !== "run" && key !== "undo") fail(`${where} takes env, check, run and undo, not ${key}`);
      }
      const run = checkOf(step?.run, `${where}: run`, recorder.os);
      if ("isLink" in run || "exists" in run || "onPath" in run || "unchanged" in run) fail(`${where}: run takes a command, not a check`);
      const undo = step.undo === void 0 ? void 0 : checkOf(step.undo, `${where}: undo`, recorder.os);
      if (undo && !("shell" in undo) && !("pwsh" in undo)) fail(`${where}: undo takes shell\`...\` or pwsh\`...\`, whose text aqt-rig keeps on the machine, not ${Object.keys(undo)[0]}()`);
      record(recorder, `step:${text(name, "m.step()")}`, {
        kind: "step",
        name,
        ...step.env !== void 0 && { env: envOf(step.env, where) },
        check: checkOf(step.check, `${where}: check`, recorder.os),
        run,
        ...undo && { undo }
      });
    },
    when(condition, body) {
      const encoded = typeof condition === "object" && condition !== null ? condition[CONDITION] : void 0;
      if (!encoded) fail("m.when() takes a condition such as env.NAME.is(value)");
      if (typeof body !== "function") fail("m.when() takes a function as its second argument");
      recorder.conditions.push(encoded);
      try {
        notAsync(body(), "m.when()");
      } finally {
        recorder.conditions.pop();
      }
    }
  };
  for (const [key, call] of Object.entries(m)) {
    if (typeof call !== "function") continue;
    m[key] = (...args) => {
      if (!recorder.open) {
        const message = `m.${key}() was called after its profile was read; a profile's calls happen while its function runs`;
        late ??= `${message} at ${sites()[0] ?? ""}`;
        fail(message);
      }
      if (key !== "clean" && args.length > call.length) fail(`m.${key}() takes ${call.length} arguments, not ${args.length}`);
      return call(...args);
    };
  }
  return Object.freeze(m);
}
function syncOf(options) {
  if (typeof options !== "object" || options === null || Array.isArray(options)) fail("m.link() takes its options as an object");
  let sync;
  for (const [key, value] of Object.entries(options)) {
    if (key !== "sync") fail(`m.link() takes sync as its one option, not ${key}`);
    if (value !== void 0 && typeof value !== "boolean") fail("m.link(): sync is true or false");
    sync = value;
  }
  return sync;
}
function notAsync(result, what) {
  if (typeof result === "object" && result !== null && typeof result.then === "function") {
    fail(`${what} got an async function; its calls must all happen before it returns`);
  }
}
export function profile(os, body) {
  if (os !== "linux" && os !== "mac" && os !== "windows") fail(`profile(): os: ${String(os)} is none of linux, mac, windows`);
  if (typeof body !== "function") fail("profile() takes a function as its second argument");
  const [at = ""] = sites();
  return Object.freeze({ [PROFILE]: { os, body, at } });
}
const HOOKS = ["profile", "link", "file", "step", "clean"];
export function plugin(hooks) {
  const name = hooks?.name;
  if (typeof name !== "string" || !/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(name)) {
    fail(`a plugin takes a name of letters, digits, dots, dashes and underscores that starts with a letter or a digit, as in plugin({ name: "no-curl", step(step, plan) { ... } })`);
  }
  if (Object.getPrototypeOf(hooks) !== Object.prototype) fail(`plugin ${name} is a plain object of hooks, as in plugin({ name, step(step, plan) { ... } }), not an object of a class`);
  const made = { name };
  for (const [key, hook] of Object.entries(hooks)) {
    if (key === "name") continue;
    if (!HOOKS.includes(key)) fail(`plugin ${name} takes the hooks ${HOOKS.join(", ")}, not ${key}`);
    if (hook === void 0) continue;
    if (typeof hook !== "function") fail(`plugin ${name}: ${key} is a function`);
    made[key] = hook;
  }
  return Object.freeze(made);
}
function pluginsOf(listed) {
  if (listed === void 0) return [];
  if (!Array.isArray(listed)) fail("rig(): plugins is a list, as in plugins: [noCurl]");
  const plugins = listed.map(plugin);
  const names = /* @__PURE__ */ new Set();
  for (const { name } of plugins) {
    if (names.has(name)) fail(`rig(): plugin ${name} is listed twice`);
    names.add(name);
  }
  return plugins;
}
function oneSpelling(target) {
  return "~/" + String(target).slice(2).split("/").filter((name) => name !== "" && name !== ".").join("/");
}
function action(encoded) {
  const [[kind, text2] = []] = Object.entries(encoded);
  return Object.freeze({ kind, text: text2 });
}
const PLANNED = {
  link: (call) => ({ target: oneSpelling(call.target), source: call.source, sync: call.sync === true }),
  file: (call) => ({ target: oneSpelling(call.target), format: call.format }),
  step: (call) => ({ name: call.name, check: action(call.check), run: action(call.run), ...call.undo !== void 0 && { undo: action(call.undo) } }),
  clean: (call) => ({ folders: Object.freeze([...call.folders]) })
};
function runPlugins(plugins, name, recorder, m) {
  const ofProfile = [];
  let found;
  const plans = plugins.map(
    (one) => Object.freeze({
      profile: name,
      os: recorder.os,
      problem(message) {
        const where = `plugin ${one.name}: plan.problem()`;
        if (!found) {
          late ??= `${where} was called after its hook returned at ${sites()[0] ?? ""}`;
          fail(`${where} was called after its hook returned`);
        }
        found.push({ plugin: one.name, message: text(message, where) });
      }
    })
  );
  try {
    found = ofProfile;
    plugins.forEach((one, i) => {
      if (!one.profile) return;
      recorder.plugin = one.name;
      notAsync(one.profile(m, plans[i]), `plugin ${one.name}: profile`);
    });
    recorder.plugin = void 0;
    recorder.open = false;
    for (const call of recorder.calls) {
      const kind = call.kind;
      let seen;
      found = [];
      plugins.forEach((one, i) => {
        const hook = one[kind];
        if (!hook) return;
        seen ??= Object.freeze({ ...PLANNED[kind](call), at: call.at, ...call.plugin !== void 0 && { plugin: call.plugin } });
        notAsync(hook.call(one, seen, plans[i]), `plugin ${one.name}: ${kind}`);
      });
      if (found.length > 0) call.problems = found;
    }
  } finally {
    recorder.plugin = void 0;
    found = void 0;
  }
  return ofProfile;
}
export function rig(spec) {
  for (const key of Object.keys(spec)) {
    if (key !== "profiles" && key !== "default" && key !== "skills" && key !== "plugins") fail(`rig() takes profiles, default, skills and plugins, not ${key}`);
  }
  const [at = ""] = sites();
  const defaults = encode(spec.default ?? {}, "rig(): default");
  const skills = spec.skills ? encode(spec.skills, "rig(): skills") : void 0;
  const describe = (engineSites) => {
    sites = engineSites;
    const profiles = /* @__PURE__ */ Object.create(null);
    const plugins = pluginsOf(spec.plugins);
    for (const [name, declared] of Object.entries(spec.profiles ?? {})) {
      const made = declared?.[PROFILE];
      if (!made) fail(`profile ${name} is not a profile(os, (m) => { ... })`);
      const recorder = { os: made.os, calls: [], conditions: [], open: true };
      let problems = [];
      try {
        const m = machine(recorder);
        notAsync(made.body(m), `profile ${name}`);
        if (plugins.length > 0) problems = runPlugins(plugins, name, recorder, m);
      } finally {
        recorder.open = false;
      }
      profiles[name] = { os: made.os, at: made.at, calls: recorder.calls, ...problems.length > 0 && { problems } };
    }
    const result = { at, profiles, default: defaults };
    if (skills !== void 0) result.skills = skills;
    return () => {
      if (late) fail(late);
      return result;
    };
  };
  return Object.freeze({ [RIG]: describe });
}
export async function readEvent() {
  const event = process.env.AQT_RIG_EVENT;
  if (event !== "sync" && event !== "apply" && event !== "upgrade") {
    throw new Error("aqt-rig: readEvent() reads what aqt-rig gives an extension after sync, apply and upgrade, and AQT_RIG_EVENT is not set");
  }
  const decoder = new TextDecoder();
  let text2 = "";
  try {
    for (var iter = __forAwait(process.stdin), more, temp, error; more = !(temp = await iter.next()).done; more = false) {
      const chunk = temp.value;
      text2 += decoder.decode(chunk, { stream: true });
    }
  } catch (temp) {
    error = [temp];
  } finally {
    try {
      more && (temp = iter.return) && await temp.call(iter);
    } finally {
      if (error)
        throw error[0];
    }
  }
  text2 += decoder.decode();
  return { event, status: JSON.parse(text2) };
}
