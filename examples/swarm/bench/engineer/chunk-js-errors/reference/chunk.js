// chunk: split an array into fixed-size pieces.
function chunk(array, size) {
  if (!Array.isArray(array)) throw new TypeError("chunk: array must be an array");
  if (!Number.isInteger(size) || size < 1) throw new RangeError("chunk: size must be a positive integer");
  const out = [];
  for (let i = 0; i < array.length; i += size) out.push(array.slice(i, i + size));
  return out;
}
module.exports = { chunk };
