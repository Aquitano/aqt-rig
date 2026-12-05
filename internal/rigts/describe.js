// aqt-rig runs this once rig.ts has run, to turn its default export into the config of the lock
// file. exported holds the exports of each TypeScript and JavaScript file rig.ts loaded, as
// [url, namespace] sorted by url, and relative turns a url into a slash path of the repo.
function describeRig(entry, exported, relative) {
  const MODULE = Symbol.for("aqt-rig.module");
  const RIG = Symbol.for("aqt-rig.rig");
  const config = entry.default;
  if (!config || !config[RIG]) {
    throw new Error("aqt-rig: rig.ts must export default rig({ profiles: ... })");
  }

  function folder(url) {
    const path = relative(url);
    const slash = path.lastIndexOf("/");
    return slash < 0 ? "." : path.slice(0, slash);
  }

  // A module is named after the file and the export that hold it, such as common/rig.ts#git.
  // One that is not exported is named after its file and its place among that file's modules.
  const names = new Map();
  const exportNames = new Map();
  for (const [url, exports] of exported) {
    let entries;
    try {
      entries = Object.entries(exports);
    } catch {
      // A module that threw in an import rig.ts caught has exports it never set, and none to name.
      continue;
    }
    for (const [name, value] of entries) {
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

  const result = { profiles, default: config.default ?? {}, modules };
  if (config.skills) result.skills = config.skills;
  return result;
}
