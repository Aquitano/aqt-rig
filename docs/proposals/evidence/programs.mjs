import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { SourceMap } from "node:module";
import { join } from "node:path";

// Only the known position fields are diagnostics. An "at" inside m.json is data.
function positions(plan) {
  const sites = [plan.at];
  delete plan.at;
  for (const profile of Object.values(plan.profiles)) {
    sites.push(profile.at);
    delete profile.at;
    for (const entry of [...profile.calls, ...(profile.skills ?? [])]) {
      sites.push(entry.at, ...(entry.via ?? []));
      delete entry.at;
      delete entry.via;
    }
  }
  return sites;
}

export function comparePrograms(dir) {
  const read = name => JSON.parse(readFileSync(join(dir, name + ".json"), "utf8"));
  // The nine locale cases in TestBuildPinsTheLocaleAndTheTimeZone.
  const desired = [0, "Thu Jan 01 1970 00:00:00 GMT+0000 (UTC)", "01/01/1970, 00:00:00",
    0, 1767323045000, "1234.5", "1234.5", -1, "STRASSE"];
  const locale = read("locale");
  assert.equal(locale.length, desired.length);
  console.log("UTC and locale examples match", locale.filter((v, i) => v === desired[i]).length, "of", desired.length);
  for (const sample of ["example", "argus"]) {
    const { modules, plan } = read(sample);
    const candidate = read(sample + "-quickjs");
    const expected = positions(plan);
    const frames = positions(candidate);
    assert.deepEqual(candidate, plan);
    const maps = new Map();
    for (const [file, code] of Object.entries(modules)) {
      if (!file.endsWith(".ts")) continue;
      const data = Buffer.from(code.split("base64,").at(-1), "base64");
      maps.set(file, new SourceMap(JSON.parse(data)));
    }
    const mapped = frames.map(location => {
      const [file, line, column] = location.split(":");
      const entry = maps.get(file).findEntry(line - 1, column - 1);
      return [file, entry.originalLine + 1, entry.originalColumn + 1].join(":");
    });
    assert.equal(mapped.length, expected.length);
    const same = mapped.filter((site, i) => site === expected[i]).length;
    const fileAndLine = site => site.slice(0, site.lastIndexOf(":"));
    const lines = mapped.filter((site, i) => fileAndLine(site) === fileAndLine(expected[i])).length;
    console.log(sample, Object.keys(plan.profiles).length, "profiles match.", lines, "lines and", same, "exact locations of", expected.length);
  }
}
