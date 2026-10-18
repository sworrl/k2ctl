// K2TP toolpath decoder: the binary format of internal/toolpath (doc.go), version 1.
// Pure function, no DOM: decode_test.mjs runs it under node against a fixture the
// Go encoder wrote.

/**
 * decodePath reads a K2TP stream.
 * @param {ArrayBuffer|Uint8Array} buf
 * @returns {{version:number,count:number,layers:number,tools:number,colors:string[],types:string[],
 *   bbox:number[],truncated:boolean,xyz:Float32Array,layer:Uint16Array,tool:Uint8Array,type:Uint8Array,offset:Uint32Array}}
 *   xyz holds x1 y1 z1 x2 y2 z2 per segment in mm; the rest are per segment.
 */
export function decodePath(buf) {
  const u8 = buf instanceof Uint8Array ? buf : new Uint8Array(buf);
  const dv = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
  if (u8.length < 13) throw new Error('K2TP: short header');
  if (u8[0] !== 0x4b || u8[1] !== 0x32 || u8[2] !== 0x54 || u8[3] !== 0x50) throw new Error('K2TP: bad magic');
  let o = 4;
  const version = u8[o++];
  if (version !== 1) throw new Error('K2TP: unsupported version ' + version);
  const count = dv.getUint32(o, true); o += 4;
  const layers = dv.getUint16(o, true); o += 2;
  const tools = u8[o++];
  const nc = u8[o++];
  const colors = [];
  for (let i = 0; i < nc; i++, o += 3) colors.push('#' + hex2(u8[o]) + hex2(u8[o + 1]) + hex2(u8[o + 2]));
  const nt = u8[o++];
  const types = [];
  for (let i = 0; i < nt; i++) {
    const l = u8[o++];
    let s = '';
    for (let k = 0; k < l; k++) s += String.fromCharCode(u8[o + k]);
    types.push(s);
    o += l;
  }
  const bbox = [];
  for (let i = 0; i < 6; i++, o += 4) bbox.push(dv.getFloat32(o, true));
  const truncated = (u8[o++] & 1) !== 0;
  if (u8.length < o + count * 20) throw new Error('K2TP: stream ends inside the segments');
  const xyz = new Float32Array(count * 6);
  const layer = new Uint16Array(count);
  const tool = new Uint8Array(count);
  const type = new Uint8Array(count);
  const offset = new Uint32Array(count);
  for (let i = 0; i < count; i++, o += 20) {
    const b = i * 6;
    xyz[b] = dv.getInt16(o, true) / 100;
    xyz[b + 1] = dv.getInt16(o + 2, true) / 100;
    xyz[b + 2] = dv.getInt16(o + 4, true) / 100;
    xyz[b + 3] = dv.getInt16(o + 6, true) / 100;
    xyz[b + 4] = dv.getInt16(o + 8, true) / 100;
    xyz[b + 5] = dv.getInt16(o + 10, true) / 100;
    layer[i] = dv.getUint16(o + 12, true);
    tool[i] = u8[o + 14];
    type[i] = u8[o + 15];
    offset[i] = dv.getUint32(o + 16, true);
  }
  return { version, count, layers, tools, colors, types, bbox, truncated, xyz, layer, tool, type, offset };
}

/** layerStart is toolpath.IndexAtLayer: the first segment index whose layer is >= n. */
export function layerStart(path, n) {
  if (n <= 0) return 0;
  let lo = 0, hi = path.count;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (path.layer[mid] >= n) hi = mid; else lo = mid + 1;
  }
  return lo;
}

function hex2(b) { return (b < 16 ? '0' : '') + b.toString(16); }
