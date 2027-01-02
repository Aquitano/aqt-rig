"use strict";
const REF = Symbol("aqt-rig.ref");
const SETTING = Symbol("aqt-rig.setting");
const CONDITION = Symbol("aqt-rig.condition");
const CHECK = Symbol("aqt-rig.check");
const PROFILE = Symbol("aqt-rig.profile");
const RIG = Symbol.for("aqt-rig.rig");
const OPEN = "";
const CLOSE = "";
const marked = [];
function fail(message) {
	throw new Error(`aqt-rig: ${message}`);
}
const wrappers = new WeakSet();
function settingOf(value, where) {
	if (typeof value !== "object" || value === null) return undefined;
	const setting = value[SETTING];
	if (setting && !wrappers.has(value)) fail(`${where} spreads ${setting.mode}() into an object, which would keep only the wrapped value; wrap the whole object instead`);
	return setting;
}
function refOf(value) {
	return typeof value === "object" && value !== null ? value[REF] : undefined;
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
	return Object.freeze({
		[REF]: encoded,
		toString: () => {
			marked.push(encoded);
			return `${OPEN}${marked.length - 1}${CLOSE}`;
		},
		toJSON: () => fail(`${what} is known only on the machine, so JSON.stringify cannot read it`),
		is: isCondition(what, encoded),
		...more
	});
}
export const env = (() => {
	const made = new Map();
	return new Proxy(Object.create(null), {
		get(_, name) {
			if (typeof name !== "string") return undefined;
			if (!made.has(name)) {
				const what = `env.${name}`;
				made.set(name, makeRef(what, { env: name }, { or: (fallback) => makeRef(`${what}.or(...)`, {
					env: name,
					or: encode(fallback, `the fallback of ${what}`)
				}) }));
			}
			return made.get(name);
		},
		set: () => fail("env is read only: .env.schema declares the values, and .env.local sets them")
	});
})();
export function fmt(strings, ...values) {
	const where = "fmt`...`";
	const parts = [];
	const append = (part) => {
		if (part === "") return;
		const last = parts.at(-1);
		if (typeof last === "string" && typeof part === "string") {
			parts[parts.length - 1] = last + part;
		} else {
			parts.push(part);
		}
	};
	strings.forEach((text, i) => {
		for (const part of splitMarks(text, where)) append(part);
		if (i < values.length) {
			const value = values[i];
			if (typeof value !== "string" && typeof value !== "number" && !refOf(value)) {
				fail(`${where} takes a string, a number or a value of the machine between its texts`);
			}
			append(encode(value, where));
		}
	});
	return makeRef(where, { fmt: parts });
}
export function jsonText(value) {
	if (!value || typeof value !== "object" || Array.isArray(value) || refOf(value)) fail("jsonText() takes an object");
	return makeRef("jsonText()", { fmt: [encode(value, "jsonText()")] });
}
export function local(value) {
	return wrap("local", value);
}
export const track = local;
export function enforce(value) {
	return wrap("enforce", value);
}
export function sync(value, choices) {
	if (refOf(value)) fail("sync() takes a literal, not a value of the machine: every machine shares one value, which the repo holds");
	if (typeof value === "boolean") {
		if (choices !== undefined) fail("sync() takes choices only for a string");
		return wrap("sync", value);
	}
	if (typeof value !== "string") {
		const what = Array.isArray(value) ? "a list" : value === null ? "null" : typeof value === "object" ? "an object" : `a ${typeof value}`;
		fail(`sync() takes a boolean, or a string and the strings it may be, not ${what}`);
	}
	if (!Array.isArray(choices) || choices.length === 0 || !choices.every((choice) => typeof choice === "string")) {
		fail(`sync(${JSON.stringify(value)}) takes the list of strings it may be, as in sync("dark", ["dark", "light"])`);
	}
	for (const text of [value, ...choices]) {
		if (splitMarks(text, "sync()").some((part) => typeof part !== "string")) fail("sync() takes a literal, not a value of the machine: every machine shares one value, which the repo holds");
	}
	if (!choices.includes(value)) fail(`sync(${JSON.stringify(value)}) is not one of its choices ${JSON.stringify(choices)}`);
	return wrap("sync", value, [...choices]);
}
function wrap(mode, value, choices) {
	const wrapper = Object.freeze({ [SETTING]: {
		mode,
		value,
		choices
	} });
	wrappers.add(wrapper);
	return wrapper;
}
function check(encoded) {
	return Object.freeze({ [CHECK]: encoded });
}
function command(kind) {
	const written = (raw) => (raw ?? "").replace(/\\(`|\$\{)/g, "$1");
	return (strings, ...values) => {
		const where = `${kind}\`...\``;
		let text = written(strings.raw[0]);
		for (const [i, value] of values.entries()) {
			if (refOf(value)) fail(`${where} cannot hold a value of the machine, which only apply knows: name it in the step's env, as env: { NAME: env.NAME }, and read "$NAME"`);
			if (typeof value !== "string" && (typeof value !== "number" || !Number.isFinite(value))) fail(`${where} takes a string or a number between its texts`);
			text += String(value) + written(strings.raw[i + 1]);
		}
		if (text.includes(OPEN) || text.includes(CLOSE)) fail(`${where} holds a value of the machine in a string, which only apply knows: name it in the step's env, and read "$NAME"`);
		return check({ [kind]: text });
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
export function download(file) {
	const { url, sha256, target, executable = false } = file;
	return check({ download: {
		url: text(url, "download().url"),
		sha256: text(sha256, "download().sha256").toLowerCase(),
		target: homePath(target, "download().target"),
		executable
	} });
}
const predicates = [
	"isLink",
	"exists",
	"onPath",
	"unchanged"
];
function predicate(kind) {
	return (value) => check({ [kind]: text(value, `${kind}()`) });
}
export const isLink = predicate("isLink");
export const exists = predicate("exists");
export const onPath = predicate("onPath");
export const unchanged = predicate("unchanged");
function text(value, where) {
	if (typeof value !== "string" || value === "") fail(`${where} takes a text that is not empty`);
	return knownText(value, where);
}
function knownText(value, where) {
	if (value.includes(OPEN) || value.includes(CLOSE)) fail(`${where} takes a text the build knows, not a value of the machine`);
	return value;
}
const MARK = new RegExp(`${OPEN}(\\d+)${CLOSE}`);
function splitMarks(value, where) {
	const parts = value.split(MARK).map((part, i) => {
		if (i % 2 === 0 && !part.includes(OPEN) && !part.includes(CLOSE)) return part;
		const data = i % 2 ? marked[Number(part)] : undefined;
		if (!data) fail(`${where} holds a value of the machine that was changed as text; only \`\${...}\` and fmt can place one`);
		return { $rig: data };
	}).filter((part) => part !== "");
	return parts.length > 0 ? parts : [""];
}
function encode(value, where, modes = "refused") {
	const wrapped = settingOf(value, where);
	if (wrapped) {
		if (modes === "refused") fail(`${where} holds ${wrapped.mode}(), which only m.json and m.toml take`);
		if (modes === "in-list") fail(`${where} holds ${wrapped.mode}() inside a list, which is one value; wrap the whole list instead`);
		if (wrapped.mode === "sync") return { $rig: {
			mode: "sync",
			value: wrapped.value,
			choices: wrapped.choices ?? []
		} };
		return { $rig: {
			mode: wrapped.mode,
			value: encode(wrapped.value, where, modes)
		} };
	}
	const ref = refOf(value);
	if (ref) return { $rig: ref };
	switch (typeof value) {
		case "string": {
			const parts = splitMarks(value, where);
			return parts.length === 1 && typeof parts[0] === "string" ? parts[0] : { $rig: { fmt: parts } };
		}
		case "number":
			if (!Number.isFinite(value)) fail(`${where} holds ${value}, which no file can hold`);
			return value;
		case "boolean": return value;
		case "undefined": return fail(`${where} is undefined, which no file can hold`);
		case "object": {
			if (value === null) return null;
			if (Array.isArray(value)) return value.map((item, i) => encode(item, `${where}[${i}]`, modes === "taken" ? "in-list" : modes));
			const proto = Object.getPrototypeOf(value);
			if (proto !== Object.prototype && proto !== null) fail(`${where} holds an object that is not plain data`);
			const out = Object.create(null);
			for (const [key, item] of Object.entries(value)) {
				if (key === "$rig") fail(`${where} has a key named $rig, which aqt-rig keeps for itself`);
				if (key.includes(OPEN) || key.includes(CLOSE)) fail(`${where} has a key that holds a value of the machine, which only apply knows; a key is text the build knows`);
				if (item === undefined) continue;
				out[key] = encode(item, `${where}.${key}`, modes);
			}
			return out;
		}
	}
	return fail(`${where} holds a ${typeof value}, which no file can hold`);
}
const engine = globalThis;
const sites = engine[Symbol.for("aqt-rig.sites")] ?? (() => []);
delete engine[Symbol.for("aqt-rig.sites")];
let late;
function record(recorder, id, call) {
	const [at = "", ...via] = sites();
	const entry = {
		id,
		at,
		via,
		...call
	};
	if (recorder.conditions.length > 0) entry.when = [...recorder.conditions];
	recorder.calls.push(entry);
}
function homePath(value, where, allowHome = false) {
	const path = text(value, where);
	if (!(allowHome && path === "~") && (!path.startsWith("~/") || path === "~/")) fail(`${where} takes a path under ~/, not ${path}`);
	return path;
}
function checkOf(value, where, os) {
	const encoded = typeof value === "object" && value !== null ? value[CHECK] : undefined;
	if (!encoded) fail(`${where} takes isLink(), exists(), onPath(), unchanged(), shell\`...\`, script() and their like, not a bare ${typeof value}`);
	if ("pwsh" in encoded && os !== "windows") fail(`${where} is PowerShell, which only a Windows profile's steps run`);
	return encoded;
}
function envOf(env, where) {
	if (typeof env !== "object" || env === null || Array.isArray(env)) fail(`${where}: env is an object of names and values`);
	const out = Object.create(null);
	for (const [name, value] of Object.entries(env)) {
		if (value === undefined) continue;
		if (typeof value === "object" && !refOf(value)) fail(`${where}: env.${name} is a string, a number, a boolean or a value of the machine`);
		out[name] = encode(value, `${where}: env.${name}`);
	}
	return out;
}
const managers = {
	mise: {
		on: [
			"linux",
			"mac",
			"windows"
		],
		run: "mise use --global --yes"
	},
	brew: {
		on: ["linux", "mac"],
		run: "brew install"
	},
	winget: {
		on: ["windows"],
		run: "winget install --exact --source winget --accept-source-agreements --accept-package-agreements --id"
	}
};
function installWith(install, command, os, where) {
	if (typeof install !== "object" || install === null || Array.isArray(install)) fail(`${where}: install is an object of package managers and packages, as in { mise: "lazygit@0.44.1", brew: "lazygit" }`);
	const windows = os === "windows";
	const quote = (item) => windows ? `'${item.replace(/['‘’‚‛]/g, "$&$&")}'` : `'${item.replaceAll("'", "'\\''")}'`;
	const names = [];
	const cases = [];
	for (const [name, value] of Object.entries(install)) {
		if (!Object.hasOwn(managers, name)) fail(`${where}: install takes ${Object.keys(managers).join(", ")}, not ${name}; use m.step for another one`);
		if (value === undefined) continue;
		const item = text(value, `${where}: install.${name}`);
		if (item.startsWith("-")) fail(`${where}: install.${name} is a package, not an option`);
		const { on, run } = managers[name];
		if (!on.includes(os)) continue;
		names.push(name);
		cases.push(windows ? `if (Get-Command ${name} -CommandType Application -ErrorAction Ignore) { ${run} ${quote(item)} }` : `if command -v ${name} >/dev/null 2>&1; then ${run} ${quote(item)}`);
	}
	if (names.length === 0) fail(`${where}: install names no package manager for a ${os} profile, which has ${Object.entries(managers).filter(([, { on }]) => on.includes(os)).map(([name]) => name).join(" and ")}`);
	const none = quote(`this machine has none of the package managers it names: ${names.join(", ")}`);
	const missing = quote(`the package is installed, but the command ${command} is not on the path; name the command it has as command in m.tool`);
	return windows ? check({ pwsh: [
		...cases.map((line, i) => i === 0 ? line : `else${line}`),
		`else { [Console]::Error.WriteLine(${none}); exit 1 }`,
		"if ($LASTEXITCODE) { exit $LASTEXITCODE }",
		`$env:Path = @($env:Path; 'Machine', 'User' | ForEach-Object { [Environment]::GetEnvironmentVariable('Path', $_) }; "$env:LOCALAPPDATA\\mise\\shims"; "$env:LOCALAPPDATA\\Microsoft\\WinGet\\Links") -join ';'`,
		`if (!(Get-Command ${quote(command)} -CommandType Application -ErrorAction Ignore)) { [Console]::Error.WriteLine(${missing}); exit 1 }`
	].join("\n") }) : check({ shell: [
		...cases.map((line, i) => i === 0 ? line : `el${line}`),
		`else echo ${none} >&2; exit 1`,
		"fi || exit",
		"hash -r",
		`PATH="$PATH:$HOME/.local/share/mise/shims"`,
		`command -v ${quote(command)} >/dev/null 2>&1 || { echo ${missing} >&2; exit 1; }`
	].join("\n") });
}
function machine(recorder) {
	const { os } = recorder;
	const fact = (name) => makeRef(`m.${name}`, { fact: name });
	const file = (format) => (target, doc) => {
		const where = `m.${format}()`;
		const path = homePath(target, where);
		record(recorder, `file:${path}`, {
			kind: "file",
			format,
			target: path,
			doc: encode(doc, path, format === "json" || format === "toml" ? "taken" : "refused")
		});
	};
	const m = {
		...os === "linux" ? {
			os,
			wsl: fact("wsl")
		} : { os },
		home: fact("home"),
		user: fact("user"),
		hostname: fact("hostname"),
		arch: fact("arch"),
		link(target, source, options) {
			const path = homePath(target, "m.link()");
			const from = text(source, "m.link()");
			const sync = options === undefined ? undefined : syncOf(options);
			record(recorder, `link:${path}`, {
				kind: "link",
				target: path,
				source: from,
				...sync !== undefined && { sync }
			});
		},
		skills(dir, from, options) {
			const path = homePath(dir, "m.skills()");
			if (typeof from !== "string") {
				fail(`m.skills() takes the folder of the repo that holds the skills second, as in m.skills("${path}", "common/agents/skills", { exclude }), since rig.yaml no longer names it; when the call is in a copy of agents(), add skills: { from: "common/agents/skills" } to each agents() call, then run aqt-rig module update agents`);
			}
			const source = text(from, "m.skills()");
			if (recorder.conditions.length > 0) {
				fail("m.skills() cannot be inside m.when(), since which skills a folder gets is decided when rig.ts runs; agents() calls it for each agent with a skills folder, so call agents() outside m.when, or set skills: false on each agent there");
			}
			const [at = ""] = sites();
			const declared = {
				dir: path,
				from: source,
				...options !== undefined && { options: encode(options, "m.skills()") }
			};
			if (recorder.skills.some(({ at: _, ...earlier }) => JSON.stringify(earlier) === JSON.stringify(declared))) return;
			recorder.skills.push({
				at,
				...declared
			});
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
				if (![
					"env",
					"check",
					"run",
					"undo",
					"strictUndo"
				].includes(key)) fail(`${where} takes env, check, run, undo and strictUndo, not ${key}`);
			}
			const run = checkOf(step?.run, `${where}: run`, os);
			if (predicates.some((kind) => kind in run)) fail(`${where}: run takes a command, not a check`);
			const undo = step.undo === undefined ? undefined : checkOf(step.undo, `${where}: undo`, os);
			if (step.strictUndo !== undefined && (typeof step.strictUndo !== "boolean" || !undo)) fail(`${where}: strictUndo needs a boolean and an undo command`);
			if (undo && !("shell" in undo) && !("pwsh" in undo)) fail(`${where}: undo takes shell\`...\` or pwsh\`...\`, whose text aqt-rig keeps on the machine, not ${Object.keys(undo)[0]}()`);
			const key = text(name, "m.step()");
			record(recorder, `step:${key}`, {
				kind: "step",
				name: key,
				...step.env !== undefined && { env: envOf(step.env, where) },
				check: checkOf(step.check, `${where}: check`, os),
				run,
				...undo && { undo },
				...step.strictUndo && { strictUndo: true }
			});
		},
		tool(name, tool) {
			const where = `m.tool(${JSON.stringify(name)})`;
			const key = text(name, "m.tool()");
			if (typeof tool !== "object" || tool === null) fail(`${where} takes an object with install, as in { install: { mise: "lazygit@0.44.1", brew: "lazygit" } }`);
			for (const option of Object.keys(tool)) {
				if (option !== "command" && option !== "install") fail(`${where} takes command and install, not ${option}`);
			}
			const command = tool.command === undefined ? key : text(tool.command, `${where}: command`);
			m.step(key, {
				check: onPath(command),
				run: installWith(tool.install, command, os, where)
			});
		},
		when(condition, body) {
			const encoded = typeof condition === "object" && condition !== null ? condition[CONDITION] : undefined;
			if (!encoded) fail("m.when() takes a condition such as env.NAME.is(value)");
			if (typeof body !== "function") fail("m.when() takes a function as its second argument");
			recorder.conditions.push(encoded);
			try {
				notAsync(body(), "m.when()");
			} finally {
				recorder.conditions.pop();
			}
		},
		match(value, cases) {
			const ref = refOf(value);
			if (!ref) fail("m.match() takes a public string reference such as m.arch");
			if (!cases || typeof cases !== "object" || Array.isArray(cases)) fail("m.match() takes an object of cases");
			const is = isCondition("m.match()", ref);
			const entries = Object.entries(cases);
			for (const [key, body] of entries) {
				if (typeof body !== "function") fail(`m.match(): the case for ${key} must be a function`);
				m.when(is(knownText(key, "m.match()")), () => body(m));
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
		if (value !== undefined && typeof value !== "boolean") fail("m.link(): sync is true or false");
		sync = value;
	}
	return sync;
}
function notAsync(result, what) {
	if (typeof result === "object" && result !== null && typeof result.then === "function") {
		fail(`${what} got an async function; its calls must all happen before it returns`);
	}
}
const SYSTEM = Symbol.for("aqt-rig.system");
const HOST = Symbol.for("aqt-rig.host");
const distros = ["ubuntu", "debian"];
const isDistro = (platform) => distros.includes(platform);
const osOf = (platform) => isDistro(platform) ? "linux" : platform;
const madeSystem = (value) => value?.[SYSTEM];
function partsOf(given, platform, where) {
	const home = [];
	const system = [];
	for (const part of given.flat(Infinity)) {
		const made = madeSystem(part);
		if (typeof part === "function") {
			home.push(part);
		} else if (!made) {
			fail(`${where} takes modules: functions such as (m) => { ... }, what auto() and hold() make, and lists of both`);
		} else if (!made.on.includes(platform)) {
			fail(`${where}: ${made.name} sets up the system of ${made.on.join(" or ")}, and this is for ${platform}`);
		} else if (!addsUp(made) && system.some(({ name }) => name === made.name)) {
			fail(`${where} has two system modules named ${made.name}`);
		} else {
			system.push(made);
		}
	}
	return {
		home,
		system
	};
}
const addsUp = ({ name }) => name === "apt";
function combined(profile, host) {
	const all = [...profile];
	for (const made of host) {
		const at = addsUp(made) ? -1 : all.findIndex(({ name }) => name === made.name);
		all.splice(at < 0 ? all.length : at, at < 0 ? 0 : 1, made);
	}
	return all;
}
export function profile(platform, ...parts) {
	if (platform !== "linux" && platform !== "mac" && platform !== "windows" && !isDistro(platform)) fail(`profile(): ${String(platform)} is none of linux, ubuntu, debian, mac, windows`);
	if (!parts.length) fail("profile() takes a platform followed by one or more modules");
	const [at = ""] = sites();
	return Object.freeze({ [PROFILE]: {
		platform,
		at,
		...partsOf(parts, platform, "profile()")
	} });
}
export function host(base, options, ...parts) {
	const platform = isDistro(base) ? base : madeProfile(base)?.platform;
	if (!isDistro(platform)) fail(`host() takes a profile for ${distros.join(" or ")} first, or one of these names`);
	const user = options?.user;
	if (typeof user !== "string" || !/^[a-z_][a-z0-9_-]*$/.test(user) || user === "root") fail("host() takes the name of an account other than root second, as in host(server, { user: \"me\" }, ...)");
	const [at = ""] = sites();
	return Object.freeze({ [HOST]: {
		base,
		user,
		at,
		...partsOf(parts, platform, "host()")
	} });
}
const madeProfile = (value) => value?.[PROFILE];
function homePlan({ platform, at }, modules, where) {
	const recorder = {
		os: osOf(platform),
		calls: [],
		skills: [],
		conditions: [],
		open: true
	};
	try {
		const m = machine(recorder);
		for (const module of modules) notAsync(module(m), where);
	} finally {
		recorder.open = false;
	}
	return {
		os: recorder.os,
		at,
		...isDistro(platform) && { distro: platform },
		calls: recorder.calls,
		...recorder.skills.length > 0 && { skills: recorder.skills }
	};
}
export function rig(spec) {
	for (const key of Object.keys(spec)) {
		if (key !== "profiles" && key !== "hosts" && key !== "default" && key !== "skills") fail(`rig() takes profiles, hosts and default, not ${key}`);
	}
	const [at = ""] = sites();
	const defaults = encode(spec.default ?? {}, "rig(): default");
	const oldSkillsBlock = spec.skills !== undefined;
	const describe = () => {
		const profiles = Object.create(null);
		const names = new Map();
		for (const [name, declared] of Object.entries(spec.profiles ?? {})) {
			const made = madeProfile(declared);
			if (!made) fail(`profile ${name} is not a profile(platform, (m) => { ... })`);
			names.set(made, [...names.get(made) ?? [], name]);
			const system = made.system.map((module) => module.name);
			profiles[name] = {
				...homePlan(made, made.home, `profile ${name}`),
				...system.length > 0 && { system: [...new Set(system)] }
			};
		}
		const hosts = Object.create(null);
		const systems = Object.create(null);
		for (const [name, declared] of Object.entries(spec.hosts ?? {})) [hosts[name], systems[name]] = hostPlan(name, declared, names);
		const result = {
			at,
			profiles,
			hosts,
			systems,
			default: defaults
		};
		if (oldSkillsBlock) result.skills = true;
		return () => {
			if (late) fail(late);
			return result;
		};
	};
	return Object.freeze({ [RIG]: describe });
}
function hostPlan(name, declared, names) {
	const made = declared?.[HOST];
	if (!made) fail(`host ${name} is not a host(profile, { user }, ...)`);
	if (!/^[a-z0-9][a-z0-9-]*$/.test(name)) fail(`host ${name} is no hostname: write it in lowercase and without the domain, as hostname -s prints it`);
	const { base, user, at, home, system: own } = made;
	const from = madeProfile(base);
	const distro = from?.platform ?? base;
	const [profile, second] = from && names.get(from) || [];
	if (from && profile === undefined) fail(`host ${name} builds on a profile that is not under profiles of rig()`);
	if (second !== undefined) fail(`host ${name} builds on a profile with two names, ${profile} and ${second}`);
	if (!from && home.length > 0) fail(`host ${name} has modules for the home folder, so it takes a profile in place of ${distro}`);
	const seen = new Map();
	const modules = combined(from?.system ?? [], own).map(({ name: module, changes, body }) => {
		const where = `host ${name}, system module ${module}`;
		const calls = [];
		notAsync(body(system(user, distro, calls)), where);
		for (const { kind, path, name: step, user: isOwn, packages } of calls) {
			if (kind !== "packages") {
				const what = kind === "file" ? `the file ${path}` : `the${isOwn ? " user" : ""} step ${step}`;
				const other = seen.get(what);
				if (other) fail(`${where} declares ${what}, as module ${other.module} does`);
				seen.set(what, {
					module,
					value: null
				});
				continue;
			}
			for (const [item, version] of Object.entries(packages)) {
				const other = seen.get(`package ${item}`);
				if (version === null) continue;
				if (other && other.value !== version) fail(`${where} wants ${item} at ${version}, and module ${other.module} at ${other.value}`);
				seen.set(`package ${item}`, {
					module,
					value: version
				});
			}
		}
		return {
			name: module,
			changes,
			calls
		};
	});
	for (const { packages } of modules.flatMap(({ calls }) => calls)) {
		for (const item of Object.keys(packages ?? {})) packages[item] = seen.get(`package ${item}`)?.value ?? null;
	}
	return [{
		at,
		user,
		distro,
		...profile !== undefined && { profile },
		...from && home.length > 0 && { home: homePlan(from, [...from.home, ...home], `host ${name}`) }
	}, modules];
}
function changing(changes) {
	const again = (part) => {
		if (Array.isArray(part)) return part.map(again);
		const made = madeSystem(part);
		return made ? Object.freeze({ [SYSTEM]: {
			...made,
			changes
		} }) : part;
	};
	return (first, second, third) => {
		const where = `${changes}()`;
		if (typeof first !== "string") {
			if (!Array.isArray(first) && !madeSystem(first)) fail(`${where} takes a name and a function, as in ${changes}("name", (s) => { ... }), or a system module`);
			return again(first);
		}
		const [options, body] = third === undefined ? [{}, second] : [second, third];
		if (!/^[a-z0-9][a-z0-9-]*$/.test(first)) fail(`${where} takes a name of lowercase letters, digits and dashes, not ${JSON.stringify(first)}`);
		if (typeof body !== "function") fail(`${where} takes a function after the name ${first}`);
		const on = [options.on ?? distros].flat();
		if (on.length === 0 || !on.every(isDistro)) fail(`${where}: on takes ${distros.join(" and ")}, not ${on.join(", ")}`);
		return Object.freeze({ [SYSTEM]: {
			name: first,
			changes,
			on,
			body
		} });
	};
}
export const auto = changing("auto");
export const hold = changing("hold");
function system(user, distro, calls) {
	const home = `/home/${user}`;
	const options = (value, allowed, where) => {
		if (typeof value !== "object" || value === null) fail(`${where} takes an object`);
		for (const key of Object.keys(value)) if (!allowed.includes(key)) fail(`${where} takes ${allowed.join(", ")}, not ${key}`);
	};
	const content = (value, where) => {
		if (value.text === undefined === (value.from === undefined)) fail(`${where} takes either text or from`);
		if (value.text !== undefined) {
			if (typeof value.text !== "string") fail(`${where}: text is a string`);
			return { text: knownText(value.text, where) };
		}
		return {
			from: text(value.from, `${where}: from`),
			values: encode(value.values ?? {}, `${where}: values`)
		};
	};
	const inline = (value, where) => {
		const command = typeof value === "object" && value !== null ? value[CHECK]?.shell : undefined;
		if (typeof command !== "string") fail(`${where} takes shell\`...\``);
		return command;
	};
	const plain = (value, where) => {
		const name = text(value, where);
		if (!/^[A-Za-z0-9][A-Za-z0-9@._:-]*$/.test(name)) fail(`${where} takes a plain name, not ${JSON.stringify(name)}`);
		return name;
	};
	const unitName = (value, where) => {
		const name = plain(value, where);
		if (!/\.(service|timer|path|socket|slice|mount)$/.test(name)) fail(`${where} takes a whole unit name, such as ${name}.service`);
		return name;
	};
	const folder = (own) => own ? "~/.config/systemd/user" : "/etc/systemd/system";
	const control = (own) => own ? "systemctl --user" : "systemctl";
	const restarted = (ctl, unit) => `${ctl} daemon-reload\nif ${ctl} is-active -q ${unit}; then ${ctl} restart ${unit}; fi`;
	const step = (name, own, check, run, undo) => calls.push({
		kind: "step",
		name,
		user: !!own,
		check,
		run,
		...undo !== undefined && { undo }
	});
	const file = (path, source, more) => calls.push({
		kind: "file",
		path,
		mode: "644",
		...source,
		...encode(more, path)
	});
	return Object.freeze({
		distro,
		user,
		home,
		apt(...names) {
			const wanted = Object.create(null);
			for (const item of names) {
				const pairs = typeof item === "string" ? [[item, null]] : Object.entries(item);
				for (const [name, version] of pairs) {
					if (!/^[a-z0-9][a-z0-9+.-]+$/.test(name)) fail(`s.apt() takes names of packages, not ${JSON.stringify(name)}`);
					if (version !== null && !/^[0-9][A-Za-z0-9.+:~-]*$/.test(version)) fail(`s.apt(): ${version} is not a version of ${name}`);
					if (wanted[name] && version && wanted[name] !== version) fail(`s.apt() wants ${name} at ${wanted[name]} and at ${version}`);
					wanted[name] ??= version;
				}
			}
			if (Object.keys(wanted).length > 0) calls.push({
				kind: "packages",
				packages: wanted
			});
		},
		file(path, value) {
			const where = `s.file(${JSON.stringify(path)})`;
			options(value, [
				"text",
				"from",
				"values",
				"mode",
				"check",
				"then"
			], where);
			if (!/^(~\/|\/)/.test(text(path, "s.file()")) || /\/(\.{0,2}\/|\.{0,2}$)/.test(path)) fail(`${where} takes a whole path from / or ~/`);
			const { mode, check, then } = value;
			if (mode !== undefined && !/^[0-7]{3}$/.test(mode)) fail(`${where}: mode is three digits, such as "755"`);
			if (check !== undefined && !text(check, `${where}: check`).includes("%s")) fail(`${where}: check names the new file as %s`);
			file(path, content(value, where), {
				mode,
				check,
				then
			});
		},
		service(unit, value = {}) {
			const where = `s.service(${JSON.stringify(unit)})`;
			options(value, [
				"text",
				"from",
				"values",
				"user",
				"start"
			], where);
			const name = unitName(unit, where);
			const { user: own, start = true, ...source } = value;
			const ctl = control(own);
			const has = source.text !== undefined || source.from !== undefined;
			if (!has && !start) fail(`${where} has neither content nor anything to start`);
			if (has) file(`${folder(own)}/${name}`, content(source, where), { then: start ? restarted(ctl, name) : `${ctl} daemon-reload` });
			if (start) {
				step(`run ${name}`, own, `${ctl} is-enabled -q ${name} && ${ctl} is-active -q ${name}`, `${ctl} reset-failed ${name} 2>/dev/null || true\n${ctl} enable --now ${name}`, has ? `${ctl} disable --now ${name}` : undefined);
			}
		},
		dropIn(unit, name, value) {
			const where = `s.dropIn(${JSON.stringify(unit)})`;
			options(value, [
				"text",
				"from",
				"values",
				"user",
				"restart"
			], where);
			const ctl = control(value.user);
			const target = unitName(unit, where);
			file(`${folder(value.user)}/${target}.d/${plain(name, where)}.conf`, content(value, where), { then: value.restart ? restarted(ctl, target) : `${ctl} daemon-reload` });
		},
		sysctl(name, settings) {
			const path = `/etc/sysctl.d/60-${plain(name, "s.sysctl()")}.conf`;
			const lines = Object.entries(settings).map(([key, value]) => {
				if (!/^[a-z0-9_./-]+$/.test(key) || !/^[^\n]+$/.test(String(value))) fail(`s.sysctl() takes the names and values of kernel settings, not ${key}`);
				return `${key} = ${value}\n`;
			});
			file(path, { text: lines.join("") }, { then: `if [ -e ${path} ]; then sysctl -q -p ${path}; fi` });
		},
		step(name, value) {
			const where = `s.step(${JSON.stringify(name)})`;
			options(value, [
				"check",
				"run",
				"undo",
				"user"
			], where);
			step(text(name, "s.step()"), value.user, inline(value.check, `${where}: check`), inline(value.run, `${where}: run`), value.undo === undefined ? undefined : inline(value.undo, `${where}: undo`));
		}
	});
}
export async function readEvent() {
	const event = process.env.AQT_RIG_EVENT;
	if (event !== "sync" && event !== "apply" && event !== "upgrade") {
		throw new Error("aqt-rig: readEvent() reads what aqt-rig gives an extension after sync, apply and upgrade, and AQT_RIG_EVENT is not set");
	}
	const decoder = new TextDecoder();
	let text = "";
	for await (const chunk of process.stdin) text += decoder.decode(chunk, { stream: true });
	text += decoder.decode();
	return {
		event,
		status: JSON.parse(text)
	};
}
