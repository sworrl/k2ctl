// Package toolpath turns a sliced gcode file into a compact wireframe of the printed
// toolpath for a web widget: extrusion moves only, no comments, no file name, no slicer
// settings. It is a Go port of the parsing rules used by the browser worker
// (web/src/gcode.worker.ts) and the touchscreen renderer (os/screen/src/toolpath.c).
//
// Parse streams the file once through a fixed-size buffer, so a 30 MB file costs the
// output (at most MaxSegments segments, 40 bytes each in memory) plus the read buffer.
//
// # Parsing rules
//
//   - Only extrusion moves (G0/G1/G2/G3 with a positive E delta and a change in X, Y
//     or Z) become segments. Travel, retraction and pure Z moves are skipped.
//   - M82/M83 switch absolute/relative E; G90/G91 switch absolute/relative XYZ and E
//     (Klipper and Marlin semantics); G92 resets the tracked position and E.
//   - G2/G3 arcs with I/J centres are split into chords of about 1 mm (at most 256);
//     the last chord lands exactly on the arc's target. Arcs without I/J become a line.
//   - Layers come from ";LAYER_CHANGE", ";CHANGE_LAYER" or Cura's ";LAYER:n" markers.
//     A file without markers gets a new layer every time extrusion happens more than
//     0.04 mm above the current layer (continuous vase-mode spirals stay bounded).
//   - ";TYPE:name" and ";FEATURE:name" set the feature type. Types[0] is always "" and
//     stands for moves seen before the first type line; the type named "Custom"
//     (start/end gcode, purge line) is kept but excluded from the bounding box.
//   - "Tn" selects the tool. Colours come from the "filament_colour" header line
//     (falling back to "extruder_colour"), one per tool, ";" or "," separated;
//     "#RRGGBBAA" loses its alpha. "filament_type" fills Materials (not encoded).
//   - Consecutive moves with the same layer, tool and type whose endpoints join are
//     merged when the merged chord is short (at most Options.MinLenMM, each piece too)
//     or when the middle point lies on the chord within 0.005 mm (collinear, lossless
//     at the 0.01 mm wire resolution). When the segment buffer reaches MaxSegments the
//     merge length doubles, the buffered segments are re-merged in place, and parsing
//     continues; past Options.MaxMergeMM the remaining moves are dropped and
//     Path.Truncated is set. Comments are still scanned after that point so the
//     colours in an Orca/Creality footer are not lost.
//
// # Binary format (version 1)
//
// All integers are little endian. Floats are IEEE 754 binary32. Offsets below are in
// bytes from the start of the stream.
//
//	off  size  field
//	0    4     magic "K2TP" (0x4B 0x32 0x54 0x50)
//	4    1     version = 1
//	5    4     u32 segment count N
//	9    2     u16 layers
//	11   1     u8  tools
//	12   1     u8  ncolors
//	13   3*nc  colours, 3 bytes R G B each (index = tool)
//	     1     u8  ntypes
//	     ...   types: u8 length, then that many ASCII bytes (index = Segment.Type;
//	           entry 0 is the empty string)
//	     24    float32 bbox[6]: minx miny minz maxx maxy maxz (mm, "Custom" excluded)
//	     1     u8  flags: bit0 = truncated (hit the hard cap)
//	     20*N  segments, in file order:
//	             int16 x1 y1 z1 x2 y2 z2  position in 0.01 mm
//	             u16   layer
//	             u8    tool
//	             u8    type
//	             u32   offset  byte offset of the gcode line that produced the move
//
// Coordinates are stored as int16 in 0.01 mm, so the representable range is
// -327.68 .. 327.67 mm. That covers the K2's 260 mm bed with margin; values outside
// the range (the far corners of a 350 mm K2 Plus bed, or a bad file) are clamped,
// never wrapped. The float32 bbox is not clamped. A merged segment carries the offset
// of its last contributing line, so progress by file position errs towards
// "not printed yet". Offsets are plain byte positions; they carry no file name,
// comment text or settings, so nothing in this stream identifies the file beyond
// its geometry.
//
// Reading it in JavaScript:
//
//	const dv = new DataView(buf); let o = 0;
//	const magic = String.fromCharCode(...new Uint8Array(buf, 0, 4)); o = 4;
//	const version = dv.getUint8(o++);
//	const n = dv.getUint32(o, true); o += 4;
//	const layers = dv.getUint16(o, true); o += 2;
//	const tools = dv.getUint8(o++);
//	const nc = dv.getUint8(o++); const colors = [];
//	for (let i = 0; i < nc; i++, o += 3) colors.push('#' + [0,1,2].map(k => dv.getUint8(o+k).toString(16).padStart(2,'0')).join(''));
//	const nt = dv.getUint8(o++); const types = [];
//	for (let i = 0; i < nt; i++) { const l = dv.getUint8(o++); types.push(String.fromCharCode(...new Uint8Array(buf, o, l))); o += l; }
//	const bbox = []; for (let i = 0; i < 6; i++, o += 4) bbox.push(dv.getFloat32(o, true));
//	const truncated = (dv.getUint8(o++) & 1) !== 0;
//	for (let i = 0; i < n; i++, o += 20) {
//	  const x1 = dv.getInt16(o, true) / 100, y1 = dv.getInt16(o+2, true) / 100, z1 = dv.getInt16(o+4, true) / 100;
//	  const x2 = dv.getInt16(o+6, true) / 100, y2 = dv.getInt16(o+8, true) / 100, z2 = dv.getInt16(o+10, true) / 100;
//	  const layer = dv.getUint16(o+12, true), tool = dv.getUint8(o+14), type = dv.getUint8(o+15);
//	  const offset = dv.getUint32(o+16, true);
//	}
package toolpath
