// Validates the version identity before any release binary is built.
const tag = process.argv[2] ?? process.env.GITHUB_REF_NAME ?? "";
if (!/^(argus-)?v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/.test(tag)) {
  throw new Error(`expected a release tag such as v0.12.0 or argus-v0.12.0, got ${tag || "nothing"}`);
}
console.log(`Release tag ${tag} is valid`);
