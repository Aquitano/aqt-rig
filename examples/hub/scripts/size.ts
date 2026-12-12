import { readFileSync } from "node:fs";
import { gzipSync } from "node:zlib";

const KiB = 1024;
const artifacts = [
  { file: "index.html", budget: 260 * KiB },
  { file: "rig-hub.cjs" },
  { file: "server.mjs" },
  { file: "trial.mjs" },
];

const rows = artifacts.map(({ file, budget }) => {
  const bytes = readFileSync(new URL(`../dist/${file}`, import.meta.url));
  const gzip = gzipSync(bytes, { level: 9 }).length;
  return { file, raw: bytes.length, gzip, budget, over: budget !== undefined && gzip > budget };
});

const kib = (bytes: number) => `${(bytes / KiB).toFixed(1)} KiB`;
for (const row of rows) {
  const budget = row.budget === undefined ? "" : `  budget ${kib(row.budget)}${row.over ? "  OVER" : ""}`;
  console.log(`${row.file.padEnd(12)} ${kib(row.raw).padStart(10)} raw ${kib(row.gzip).padStart(10)} gzip${budget}`);
}
if (rows.some((row) => row.over)) process.exitCode = 1;
