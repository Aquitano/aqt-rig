// Keeps the Rust release matrix explicit. Windows ARM64 is a valid Rust target,
// but this repository has no supported ARM64 MSVC linker environment on its
// hosted Windows runner yet. The Go release still publishes that architecture.
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

const workflow = readFileSync(resolve(import.meta.dirname, "../.github/workflows/release.yml"), "utf8");
const supported = [
  "x86_64-unknown-linux-gnu",
  "aarch64-unknown-linux-gnu",
  "x86_64-apple-darwin",
  "aarch64-apple-darwin",
  "x86_64-pc-windows-msvc",
];
const intentionallyUnsupported = "aarch64-pc-windows-msvc";

for (const target of supported) {
  if (!workflow.includes(`target: ${target}`)) throw new Error(`Rust release target is missing from the matrix: ${target}`);
}
if (workflow.includes(`target: ${intentionallyUnsupported}`)) {
  throw new Error(`Rust release matrix unexpectedly includes ${intentionallyUnsupported}`);
}
if (!workflow.includes("Windows ARM64 is intentionally excluded")) {
  throw new Error("The Windows ARM64 release limitation is not documented in the workflow");
}

console.log(`Rust release matrix covers ${supported.length} targets`);
console.log(`Rust Windows ARM64 remains intentionally excluded until an ARM64 MSVC linker is provisioned`);
