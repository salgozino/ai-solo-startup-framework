const test = require("node:test");
const assert = require("node:assert");
const { chunk } = require("./chunk.js");

test("chunks", () => assert.deepStrictEqual(chunk([1, 2, 3], 2), [[1, 2], [3]]));
