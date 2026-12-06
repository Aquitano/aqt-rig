// aqt-rig runs this once rig.ts has run, to turn its default export into the plan: rig() returns
// an object whose aqt-rig.rig member runs each profile against a fresh recorder.
(function describeRig(entry, sites) {
  const config = entry.default;
  const describe = config ? config[Symbol.for("aqt-rig.rig")] : undefined;
  if (typeof describe !== "function") {
    throw new Error('aqt-rig: rig.ts must export default rig({ profiles: ... }), with rig imported from "aqt-rig"');
  }
  return describe(sites);
});
