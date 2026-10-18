// Decoder test: `node decode_test.mjs`. Reads testdata/path.bin, written by the Go
// encoder (fixture_test.go, `go test ./internal/share/relay/widget`), decodes it
// with decode.js and compares with testdata/path.json, the Go decoder's reading.
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';
import assert from 'node:assert/strict';
import { decodePath, layerStart } from './decode.js';

const dir = dirname(fileURLToPath(import.meta.url));
const bin = readFileSync(join(dir, 'testdata', 'path.bin'));
const want = JSON.parse(readFileSync(join(dir, 'testdata', 'path.json'), 'utf8'));

const got = decodePath(new Uint8Array(bin.buffer, bin.byteOffset, bin.byteLength));
assert.equal(got.version, 1);
assert.equal(got.count, want.count);
assert.equal(got.layers, want.layers);
assert.equal(got.tools, want.tools);
assert.deepEqual(got.colors, want.colors);
assert.deepEqual(got.types, want.types);
assert.equal(got.truncated, want.truncated);
for (let i = 0; i < 6; i++) assert.equal(got.bbox[i], Math.fround(want.bbox[i]), 'bbox[' + i + ']');
for (let i = 0; i < want.count; i++) {
  const s = want.segments[i];
  for (let k = 0; k < 6; k++) assert.equal(got.xyz[i * 6 + k], Math.fround(s[k]), `segment ${i} coord ${k}`);
  assert.equal(got.layer[i], s[6], `segment ${i} layer`);
  assert.equal(got.tool[i], s[7], `segment ${i} tool`);
  assert.equal(got.type[i], s[8], `segment ${i} type`);
  assert.equal(got.offset[i], s[9], `segment ${i} offset`);
}
// The clamped segment came through as the int16 limits, not wrapped.
const last = want.count - 1;
assert.equal(got.xyz[last * 6], Math.fround(327.67));
assert.equal(got.xyz[last * 6 + 1], Math.fround(-327.68));

// layerStart mirrors toolpath.IndexAtLayer.
assert.equal(layerStart(got, 0), 0);
assert.equal(layerStart(got, 1), want.segments.findIndex((s) => s[6] >= 1));
assert.equal(layerStart(got, 2), want.segments.findIndex((s) => s[6] >= 2));
assert.equal(layerStart(got, 99), got.count);

// Malformed input is refused, not misread.
assert.throws(() => decodePath(new Uint8Array([0x4b, 0x32, 0x54, 0x51, 1, 0, 0, 0, 0, 0, 0, 0, 0])), /magic/);
assert.throws(() => decodePath(new Uint8Array(bin.subarray(0, bin.length - 1))), /ends inside/);
const v2 = Uint8Array.from(bin); v2[4] = 2;
assert.throws(() => decodePath(v2), /version/);
// An empty path decodes to zero segments.
const empty = decodePath(new Uint8Array([0x4b, 0x32, 0x54, 0x50, 1, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, ...new Array(24).fill(0), 0]));
assert.equal(empty.count, 0);
assert.deepEqual(empty.types, ['']);

console.log(`ok decode: ${got.count} segments, ${got.layers} layers, ${got.colors.length} colours`);
