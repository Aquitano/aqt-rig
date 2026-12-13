import { strict as assert } from "node:assert";
import { test } from "node:test";
import { autoBadge, badgeOf, colors, hash, rigId, sigils } from "../src/domain/identity.ts";

await test("the automatic badge depends on the order of the characters in the ID", () => {
  assert.notEqual(hash("ab"), hash("ba"));
  assert.notDeepEqual(autoBadge("build-01"), autoBadge("build-10"));
  assert.deepEqual(autoBadge("macbook-pro"), autoBadge("macbook-pro"));
});

await test("icons and colors are assigned independently across all ten of each", () => {
  const pairs = new Set<string>();
  for (let i = 0; i < 4000; i++) {
    const { icon, color } = autoBadge(`machine-${i}`);
    pairs.add(`${icon}/${color}`);
  }
  assert.equal(pairs.size, sigils.length * colors.length);
});

await test("an operator's choice wins and an invalid one falls back to the automatic badge", () => {
  assert.deepEqual(badgeOf("atlas", { icon: 9, color: 0 }), { icon: 9, color: 0 });
  assert.deepEqual(badgeOf("atlas", { icon: 10, color: 0 }), autoBadge("atlas"));
  assert.deepEqual(badgeOf("atlas", null), autoBadge("atlas"));
});

await test("a Rig ID may start with a dot, is at most 64 characters and works as an HTML pattern", () => {
  assert.ok(rigId.test(".dev_box-1"));
  assert.ok(!rigId.test(""));
  assert.ok(!rigId.test("mac book"));
  assert.ok(!rigId.test("a".repeat(65)));
  assert.ok(new RegExp(rigId.source, "v").test("dev-box"));
});
