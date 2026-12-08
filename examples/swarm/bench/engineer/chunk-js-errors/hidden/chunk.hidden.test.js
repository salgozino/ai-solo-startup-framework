const test = require("node:test");
const assert = require("node:assert");
const { chunk } = require(process.cwd() + "/chunk.js");

test("splits with a shorter last piece", () => {
  assert.deepStrictEqual(chunk([1, 2, 3, 4, 5], 2), [[1, 2], [3, 4], [5]]);
  assert.deepStrictEqual(chunk([1, 2], 5), [[1, 2]]);
  assert.deepStrictEqual(chunk([], 3), []);
});

test("does not modify the input", () => {
  const a = [1, 2, 3];
  const out = chunk(a, 1);
  out[0].push(9);
  assert.deepStrictEqual(a, [1, 2, 3]);
});

test("array errors", () => {
  for (const bad of [null, "abc", { length: 2 }, undefined]) {
    assert.throws(() => chunk(bad, 2), { name: "TypeError", message: "chunk: array must be an array" });
  }
});

test("size errors", () => {
  for (const bad of [0, -1, 1.5, NaN, "2", Infinity, undefined]) {
    assert.throws(() => chunk([1], bad), { name: "RangeError", message: "chunk: size must be a positive integer" });
  }
});
