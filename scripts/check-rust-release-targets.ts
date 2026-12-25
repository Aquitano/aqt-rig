// Checks the release matrix as structured runner/target pairs. Keeping this
// assertion in the repository makes an accidental target removal fail in CI.
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

const workflow = readFileSync(resolve(import.meta.dirname, "../.github/workflows/release.yml"), "utf8");
const expected = [
  ["ubuntu-24.04", "x86_64-unknown-linux-gnu"],
  ["ubuntu-24.04-arm", "aarch64-unknown-linux-gnu"],
  ["macos-15-intel", "x86_64-apple-darwin"],
  ["macos-15", "aarch64-apple-darwin"],
  ["windows-2025", "x86_64-pc-windows-msvc"],
  ["windows-11-arm", "aarch64-pc-windows-msvc"],
];
const actual = [...workflow.matchAll(/\n\s+- runner: ([^\n]+)\n\s+target: ([^\n]+)/g)].map((match) => [match[1], match[2]]);
if (JSON.stringify(actual) !== JSON.stringify(expected)) {
  throw new Error(`Rust release matrix differs from the supported native targets\nexpected ${JSON.stringify(expected)}\nactual ${JSON.stringify(actual)}`);
}
console.log(`Rust release matrix covers ${actual.length} native targets`);
