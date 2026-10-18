package toolpath

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"math"
	"sort"
	"strings"
)

// Defaults for Options fields left at zero.
const (
	DefaultMaxSegments = 300000
	DefaultMinLenMM    = 0.3
	DefaultMaxMergeMM  = 8.0
)

const (
	maxTypes       = 255   // u8 type index; later names fold into index 0
	maxColors      = 255   // u8 colour count
	maxLayer       = 65535 // u16
	joinTolMM      = 1e-3  // endpoints this close count as one continuous path
	collinearTolMM = 0.005 // half a 0.01 mm wire step
	zLayerStepMM   = 0.04  // Z rise that opens a new layer when the file has no markers
	arcChordMM     = 1.0
	maxArcChords   = 256
	readBufBytes   = 256 << 10
)

// Options tunes decimation. Zero fields take the defaults above.
type Options struct {
	// MaxSegments bounds len(Path.Segments). The parser merges collinear and short
	// moves with a growing merge length until the path fits; see the package doc.
	MaxSegments int
	// MinLenMM is the initial merge length: joined moves whose merged chord (and each
	// piece) is at most this long collapse into one segment.
	MinLenMM float64
	// MaxMergeMM caps the merge length growth. When the path still does not fit at
	// this length the rest of the file is dropped and Path.Truncated is set.
	MaxMergeMM float64
}

func (o Options) withDefaults() Options {
	if o.MaxSegments <= 0 {
		o.MaxSegments = DefaultMaxSegments
	}
	if o.MinLenMM <= 0 {
		o.MinLenMM = DefaultMinLenMM
	}
	if o.MaxMergeMM <= 0 {
		o.MaxMergeMM = DefaultMaxMergeMM
	}
	if o.MaxMergeMM < o.MinLenMM {
		o.MaxMergeMM = o.MinLenMM
	}
	return o
}

// Segment is one extrusion chord in printer coordinates (mm).
type Segment struct {
	X1, Y1, Z1, X2, Y2, Z2 float32
	Layer                  uint16
	Tool, Type             uint8
	// Offset is the byte offset of the gcode line that produced the move (the last
	// contributing line for a merged segment), for progress by file position.
	Offset int64
}

// Path is the parsed wireframe.
type Path struct {
	Segments []Segment // in file order
	Layers   int
	Tools    int
	Colors   []string // "#rrggbb" per tool, from the header; may be empty
	// Types holds feature type names in index order. Types[0] is "" (moves before the
	// first ;TYPE: line); the rest appear in order of first use.
	Types []string
	// Materials holds filament_type names per tool from the header. Parse fills it
	// for the service's use; it is not part of the binary format.
	Materials []string
	BBox      [6]float32 // minx miny minz maxx maxy maxz, "Custom" type excluded
	Truncated bool       // hit the hard cap
	FileBytes int64
}

// IndexAt returns the index of the first segment whose Offset is >= fileOffset, for
// virtual_sdcard.file_position. Segments before it have been printed.
func (p *Path) IndexAt(fileOffset int64) int {
	return sort.Search(len(p.Segments), func(i int) bool { return p.Segments[i].Offset >= fileOffset })
}

// IndexAtLayer returns the index of the first segment in layer (or a later one).
func (p *Path) IndexAtLayer(layer int) int {
	if layer <= 0 {
		return 0
	}
	return sort.Search(len(p.Segments), func(i int) bool { return int(p.Segments[i].Layer) >= layer })
}

// Parse reads gcode from r in one streaming pass.
func Parse(r io.Reader, opt Options) (*Path, error) {
	p := newParser(opt.withDefaults())
	br := bufio.NewReaderSize(r, readBufBytes)
	var off int64
	for {
		line, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			// Over-long line (an embedded thumbnail): use the first chunk, skip the rest.
			p.line(line, off)
			n := len(line)
			for errors.Is(err, bufio.ErrBufferFull) {
				var rest []byte
				rest, err = br.ReadSlice('\n')
				n += len(rest)
			}
			off += int64(n)
		} else {
			if len(line) > 0 {
				p.line(line, off)
				off += int64(len(line))
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	p.bytes = off
	return p.finish(), nil
}

type parser struct {
	opt      Options
	segs     []Segment
	zl       []uint16 // Z-derived layer per segment, parallel to segs
	mergeLen float64

	types      []string
	typeIdx    map[string]int
	curType    int
	customType int

	curTool int
	maxTool int

	x, y, z, e   float64
	absXYZ, absE bool

	markerLayer  int // current marker layer; -1 before the first marker
	markerLayers int
	zLayer       int // layer from Z rises; -1 before the first extrusion
	lastLayerZ   float64

	bb, bbAll       [6]float32
	bbSet, bbAllSet bool

	filColors, extColors, materials []byte // raw header values, first occurrence wins

	truncated bool
	bytes     int64
}

func newParser(opt Options) *parser {
	initial := 4096
	if initial > opt.MaxSegments {
		initial = opt.MaxSegments
	}
	return &parser{
		opt:         opt,
		segs:        make([]Segment, 0, initial),
		zl:          make([]uint16, 0, initial),
		mergeLen:    opt.MinLenMM,
		types:       []string{""},
		typeIdx:     map[string]int{"": 0},
		customType:  -1,
		absXYZ:      true,
		absE:        true,
		markerLayer: -1,
		zLayer:      -1,
	}
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' }

func trimLeft(b []byte) []byte {
	for len(b) > 0 && isSpace(b[0]) {
		b = b[1:]
	}
	return b
}

func trimRight(b []byte) []byte {
	for len(b) > 0 && isSpace(b[len(b)-1]) {
		b = b[:len(b)-1]
	}
	return b
}

func (p *parser) line(b []byte, off int64) {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	b = trimLeft(b)
	if len(b) == 0 {
		return
	}
	if b[0] == ';' {
		p.comment(b[1:])
		return
	}
	if i := bytes.IndexByte(b, ';'); i >= 0 {
		p.comment(b[i+1:])
		b = trimRight(b[:i])
	}
	if p.truncated || len(b) == 0 {
		return
	}
	p.command(b, off)
}

// headerValue matches "; key = value" / "; key: value" and returns the value.
func headerValue(c []byte, key string) ([]byte, bool) {
	if !bytes.HasPrefix(c, []byte(key)) {
		return nil, false
	}
	rest := c[len(key):]
	if len(rest) == 0 || !(isSpace(rest[0]) || rest[0] == '=' || rest[0] == ':') {
		return nil, false
	}
	i := bytes.IndexAny(rest, "=:")
	if i < 0 {
		return nil, false
	}
	v := bytes.TrimSpace(rest[i+1:])
	return v, len(v) > 0
}

func (p *parser) comment(c []byte) {
	for len(c) > 0 && (isSpace(c[0]) || c[0] == ';') {
		c = c[1:]
	}
	if len(c) == 0 {
		return
	}
	switch c[0] {
	case 'L', 'C':
		if bytes.HasPrefix(c, []byte("LAYER_CHANGE")) || bytes.HasPrefix(c, []byte("CHANGE_LAYER")) || bytes.HasPrefix(c, []byte("LAYER:")) {
			p.markerLayer++
			p.markerLayers++
		}
	case 'T':
		if bytes.HasPrefix(c, []byte("TYPE:")) {
			p.setType(bytes.TrimSpace(c[5:]))
		}
	case 'F':
		if bytes.HasPrefix(c, []byte("FEATURE:")) {
			p.setType(bytes.TrimSpace(c[8:]))
		}
	case 'f':
		if p.filColors == nil {
			if v, ok := headerValue(c, "filament_colour"); ok {
				p.filColors = append([]byte(nil), v...)
				return
			}
			if v, ok := headerValue(c, "filament_color"); ok {
				p.filColors = append([]byte(nil), v...)
				return
			}
		}
		if p.materials == nil {
			if v, ok := headerValue(c, "filament_type"); ok {
				p.materials = append([]byte(nil), v...)
			}
		}
	case 'e':
		if p.extColors == nil {
			if v, ok := headerValue(c, "extruder_colour"); ok {
				p.extColors = append([]byte(nil), v...)
			}
		}
	}
}

func (p *parser) setType(name []byte) {
	if i, ok := p.typeIdx[string(name)]; ok {
		p.curType = i
		return
	}
	if len(p.types) > maxTypes {
		p.curType = 0
		return
	}
	s := asciiName(name)
	i := len(p.types)
	p.types = append(p.types, s)
	p.typeIdx[string(name)] = i
	if strings.EqualFold(s, "Custom") {
		p.customType = i
	}
	p.curType = i
}

// asciiName keeps a type name printable ASCII and at most 64 bytes.
func asciiName(b []byte) string {
	if len(b) > 64 {
		b = b[:64]
	}
	out := make([]byte, len(b))
	for i, c := range b {
		if c < 0x20 || c > 0x7e {
			c = '?'
		}
		out[i] = c
	}
	return string(out)
}

// parseUint reads leading decimal digits; n is the number of bytes consumed.
func parseUint(b []byte) (v, n int) {
	for n < len(b) && b[n] >= '0' && b[n] <= '9' {
		if v < 1<<20 {
			v = v*10 + int(b[n]-'0')
		}
		n++
	}
	return v, n
}

var pow10tab = [...]float64{1, 1e1, 1e2, 1e3, 1e4, 1e5, 1e6, 1e7, 1e8, 1e9, 1e10, 1e11, 1e12, 1e13, 1e14, 1e15, 1e16, 1e17, 1e18, 1e19, 1e20, 1e21, 1e22}

// parseFloat reads a decimal number with optional sign and fraction without
// allocating. n is the number of bytes consumed; 0 means no number.
func parseFloat(b []byte) (float64, int) {
	i := 0
	neg := false
	if i < len(b) && (b[i] == '+' || b[i] == '-') {
		neg = b[i] == '-'
		i++
	}
	var mant uint64
	digits, exp10 := 0, 0
	saw := false
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		if digits < 15 {
			mant = mant*10 + uint64(b[i]-'0')
			digits++
		} else {
			exp10++
		}
		i++
		saw = true
	}
	if i < len(b) && b[i] == '.' {
		i++
		for i < len(b) && b[i] >= '0' && b[i] <= '9' {
			if digits < 15 {
				mant = mant*10 + uint64(b[i]-'0')
				digits++
				exp10--
			}
			i++
			saw = true
		}
	}
	if !saw {
		return 0, 0
	}
	// No exponent form: slicers never emit one, and "Y1E1" must read as Y=1 E=1 the
	// way Klipper's word splitter does.
	v := float64(mant)
	switch {
	case exp10 > 0 && exp10 < len(pow10tab):
		v *= pow10tab[exp10]
	case exp10 < 0 && -exp10 < len(pow10tab):
		v /= pow10tab[-exp10]
	case exp10 != 0:
		v *= math.Pow10(exp10)
	}
	if neg {
		v = -v
	}
	return v, i
}

const (
	hasX = 1 << iota
	hasY
	hasZ
	hasE
	hasI
	hasJ
)

type words struct {
	x, y, z, e, i, j float64
	has              int
}

// parseWords collects the X Y Z E I J parameters of a move. Letters are matched case
// insensitively; words without a number and other letters (F, S, P) are skipped.
func parseWords(b []byte) words {
	var w words
	i := 0
	for i < len(b) {
		for i < len(b) && isSpace(b[i]) {
			i++
		}
		if i >= len(b) {
			break
		}
		c := b[i] &^ 0x20
		i++
		v, n := parseFloat(b[i:])
		if n == 0 {
			for i < len(b) && !isSpace(b[i]) && (b[i]|0x20 < 'a' || b[i]|0x20 > 'z') {
				i++
			}
			continue
		}
		i += n
		switch c {
		case 'X':
			w.x, w.has = v, w.has|hasX
		case 'Y':
			w.y, w.has = v, w.has|hasY
		case 'Z':
			w.z, w.has = v, w.has|hasZ
		case 'E':
			w.e, w.has = v, w.has|hasE
		case 'I':
			w.i, w.has = v, w.has|hasI
		case 'J':
			w.j, w.has = v, w.has|hasJ
		}
	}
	return w
}

func (p *parser) command(b []byte, off int64) {
	switch b[0] &^ 0x20 {
	case 'T':
		if t, n := parseUint(b[1:]); n > 0 && (1+n == len(b) || isSpace(b[1+n])) {
			if t > 255 {
				t = 255
			}
			p.curTool = t
		}
	case 'M':
		code, n := parseUint(b[1:])
		if n == 0 {
			return
		}
		switch code {
		case 82:
			p.absE = true
		case 83:
			p.absE = false
		}
	case 'G':
		code, n := parseUint(b[1:])
		if n == 0 {
			return
		}
		args := b[1+n:]
		switch code {
		case 90:
			p.absXYZ, p.absE = true, true
		case 91:
			p.absXYZ, p.absE = false, false
		case 92:
			w := parseWords(args)
			if w.has&hasE != 0 {
				p.e = w.e
			}
			if w.has&hasX != 0 {
				p.x = w.x
			}
			if w.has&hasY != 0 {
				p.y = w.y
			}
			if w.has&hasZ != 0 {
				p.z = w.z
			}
		case 0, 1, 2, 3:
			p.move(code, args, off)
		}
	}
}

func (p *parser) move(code int, args []byte, off int64) {
	w := parseWords(args)
	nx, ny, nz := p.x, p.y, p.z
	if w.has&hasX != 0 {
		if p.absXYZ {
			nx = w.x
		} else {
			nx = p.x + w.x
		}
	}
	if w.has&hasY != 0 {
		if p.absXYZ {
			ny = w.y
		} else {
			ny = p.y + w.y
		}
	}
	if w.has&hasZ != 0 {
		if p.absXYZ {
			nz = w.z
		} else {
			nz = p.z + w.z
		}
	}
	de := 0.0
	if w.has&hasE != 0 {
		if p.absE {
			de = w.e - p.e
			p.e = w.e
		} else {
			de = w.e
			p.e += w.e
		}
	}
	motion := w.has&(hasX|hasY|hasZ) != 0
	if code >= 2 {
		motion = motion || w.has&(hasI|hasJ) != 0
	}
	if de > 1e-6 && motion {
		if code >= 2 && w.has&(hasI|hasJ) != 0 {
			p.arc(code == 3, w, nx, ny, nz, off)
		} else if nx != p.x || ny != p.y || nz != p.z {
			p.extrude(p.x, p.y, p.z, nx, ny, nz, off)
		}
	}
	p.x, p.y, p.z = nx, ny, nz
}

// arc splits a G2/G3 arc around centre (x+I, y+J) into chords of about arcChordMM.
func (p *parser) arc(ccw bool, w words, tx, ty, tz float64, off int64) {
	cx, cy := p.x+w.i, p.y+w.j
	r := math.Hypot(w.i, w.j)
	a0 := math.Atan2(p.y-cy, p.x-cx)
	a1 := math.Atan2(ty-cy, tx-cx)
	sweep := a1 - a0
	if ccw && sweep <= 0 {
		sweep += 2 * math.Pi
	}
	if !ccw && sweep >= 0 {
		sweep -= 2 * math.Pi
	}
	n := int(math.Ceil(math.Abs(sweep) * r / arcChordMM))
	if n < 1 {
		n = 1
	}
	if n > maxArcChords {
		n = maxArcChords
	}
	px, py, pz := p.x, p.y, p.z
	for k := 1; k <= n; k++ {
		var qx, qy, qz float64
		if k == n {
			qx, qy, qz = tx, ty, tz
		} else {
			t := float64(k) / float64(n)
			a := a0 + sweep*t
			qx, qy, qz = cx+r*math.Cos(a), cy+r*math.Sin(a), p.z+(tz-p.z)*t
		}
		if qx != px || qy != py || qz != pz {
			p.extrude(px, py, pz, qx, qy, qz, off)
		}
		px, py, pz = qx, qy, qz
	}
}

func bbAdd(bb *[6]float32, set *bool, x, y, z float32) {
	if !*set {
		*bb = [6]float32{x, y, z, x, y, z}
		*set = true
		return
	}
	if x < bb[0] {
		bb[0] = x
	}
	if y < bb[1] {
		bb[1] = y
	}
	if z < bb[2] {
		bb[2] = z
	}
	if x > bb[3] {
		bb[3] = x
	}
	if y > bb[4] {
		bb[4] = y
	}
	if z > bb[5] {
		bb[5] = z
	}
}

func (p *parser) extrude(x0, y0, z0, x1, y1, z1 float64, off int64) {
	if p.zLayer < 0 {
		p.zLayer = 0
		p.lastLayerZ = z1
	} else if p.markerLayers == 0 && z1 > p.lastLayerZ+zLayerStepMM {
		p.zLayer++
		p.lastLayerZ = z1
	}
	layer := p.markerLayer
	if layer < 0 {
		layer = 0
	}
	if layer > maxLayer {
		layer = maxLayer
	}
	zl := p.zLayer
	if zl > maxLayer {
		zl = maxLayer
	}
	s := Segment{
		X1: float32(x0), Y1: float32(y0), Z1: float32(z0),
		X2: float32(x1), Y2: float32(y1), Z2: float32(z1),
		Layer: uint16(layer), Tool: uint8(p.curTool), Type: uint8(p.curType), Offset: off,
	}
	bbAdd(&p.bbAll, &p.bbAllSet, s.X1, s.Y1, s.Z1)
	bbAdd(&p.bbAll, &p.bbAllSet, s.X2, s.Y2, s.Z2)
	if p.curType != p.customType {
		bbAdd(&p.bb, &p.bbSet, s.X1, s.Y1, s.Z1)
		bbAdd(&p.bb, &p.bbSet, s.X2, s.Y2, s.Z2)
	}
	if p.curTool > p.maxTool {
		p.maxTool = p.curTool
	}
	p.add(s, uint16(zl))
}

// add appends a segment, merging it into the previous one when the rules allow, and
// re-merges the buffer with a longer merge length whenever it is full.
func (p *parser) add(s Segment, zl uint16) {
	if k := len(p.segs); k > 0 && tryMerge(&p.segs[k-1], p.zl[k-1], &s, zl, p.mergeLen) {
		return
	}
	for len(p.segs) >= p.opt.MaxSegments {
		if p.mergeLen >= p.opt.MaxMergeMM {
			p.truncated = true
			return
		}
		p.mergeLen = math.Min(p.mergeLen*2, p.opt.MaxMergeMM)
		p.compact()
		if k := len(p.segs); k > 0 && tryMerge(&p.segs[k-1], p.zl[k-1], &s, zl, p.mergeLen) {
			return
		}
	}
	if len(p.segs) == cap(p.segs) {
		nc := 2 * cap(p.segs)
		if nc < 4096 {
			nc = 4096
		}
		if nc > p.opt.MaxSegments {
			nc = p.opt.MaxSegments
		}
		ns := make([]Segment, len(p.segs), nc)
		copy(ns, p.segs)
		p.segs = ns
		nz := make([]uint16, len(p.zl), nc)
		copy(nz, p.zl)
		p.zl = nz
	}
	p.segs = append(p.segs, s)
	p.zl = append(p.zl, zl)
}

// compact re-runs the merge rule over the buffered segments in place.
func (p *parser) compact() {
	if len(p.segs) == 0 {
		return
	}
	k := 0
	for i := 1; i < len(p.segs); i++ {
		if tryMerge(&p.segs[k], p.zl[k], &p.segs[i], p.zl[i], p.mergeLen) {
			continue
		}
		k++
		p.segs[k] = p.segs[i]
		p.zl[k] = p.zl[i]
	}
	p.segs = p.segs[:k+1]
	p.zl = p.zl[:k+1]
}

func absf(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

// tryMerge folds n into s when both are part of one continuous path in the same
// layer, tool and type, and either the merged chord is short (every piece at most
// mergeLen) or n continues s in a straight line. It returns true after merging.
func tryMerge(s *Segment, szl uint16, n *Segment, nzl uint16, mergeLen float64) bool {
	if s.Layer != n.Layer || szl != nzl || s.Tool != n.Tool || s.Type != n.Type {
		return false
	}
	if absf(s.X2-n.X1) > joinTolMM || absf(s.Y2-n.Y1) > joinTolMM || absf(s.Z2-n.Z1) > joinTolMM {
		return false
	}
	ax, ay, az := float64(s.X1), float64(s.Y1), float64(s.Z1)
	bx, by, bz := float64(s.X2), float64(s.Y2), float64(s.Z2)
	cx, cy, cz := float64(n.X2), float64(n.Y2), float64(n.Z2)
	vx, vy, vz := cx-ax, cy-ay, cz-az // merged chord
	wx, wy, wz := bx-ax, by-ay, bz-az // first piece
	ux, uy, uz := cx-bx, cy-by, cz-bz // second piece
	chord2 := vx*vx + vy*vy + vz*vz
	m2 := mergeLen * mergeLen
	short := chord2 <= m2 && wx*wx+wy*wy+wz*wz <= m2 && ux*ux+uy*uy+uz*uz <= m2
	if !short {
		dot := wx*vx + wy*vy + wz*vz
		if dot < 0 || dot > chord2 || chord2 == 0 {
			return false
		}
		px, py, pz := wy*vz-wz*vy, wz*vx-wx*vz, wx*vy-wy*vx
		if (px*px+py*py+pz*pz)/chord2 > collinearTolMM*collinearTolMM {
			return false
		}
	}
	s.X2, s.Y2, s.Z2 = n.X2, n.Y2, n.Z2
	s.Offset = n.Offset
	return true
}

func (p *parser) finish() *Path {
	if p.markerLayers == 0 {
		for i := range p.segs {
			p.segs[i].Layer = p.zl[i]
		}
	}
	p.zl = nil
	path := &Path{
		Segments:  p.segs,
		Types:     p.types,
		Truncated: p.truncated,
		FileBytes: p.bytes,
	}
	if n := len(p.segs); n > 0 {
		path.Layers = int(p.segs[n-1].Layer) + 1
		path.Tools = p.maxTool + 1
	}
	if p.bbSet {
		path.BBox = p.bb
	} else if p.bbAllSet {
		path.BBox = p.bbAll
	}
	path.Colors = parseColors(p.filColors)
	if len(path.Colors) == 0 {
		path.Colors = parseColors(p.extColors)
	}
	path.Materials = splitList(p.materials)
	return path
}

func splitList(v []byte) []string {
	if len(v) == 0 {
		return nil
	}
	parts := strings.FieldsFunc(string(v), func(r rune) bool { return r == ';' || r == ',' })
	out := make([]string, 0, len(parts))
	for _, s := range parts {
		s = strings.Trim(strings.TrimSpace(s), "\"")
		if s != "" {
			out = append(out, asciiName([]byte(s)))
		}
	}
	return out
}

// parseColors turns "#FF4D6D;#FFFFFF" (or "#RRGGBBAA", or comma separated) into
// normalised "#rrggbb" strings. Entries that are not a colour are skipped.
func parseColors(v []byte) []string {
	var out []string
	for _, s := range splitList(v) {
		if rgb, ok := parseHexColor(s); ok {
			out = append(out, rgbString(rgb))
			if len(out) == maxColors {
				break
			}
		}
	}
	return out
}

func parseHexColor(s string) ([3]byte, bool) {
	s = strings.TrimSpace(s)
	if len(s) == 0 || s[0] != '#' {
		return [3]byte{}, false
	}
	h := s[1:]
	if len(h) != 6 && len(h) != 8 {
		return [3]byte{}, false
	}
	var rgb [3]byte
	for i := 0; i < 3; i++ {
		hi, ok1 := hexVal(h[2*i])
		lo, ok2 := hexVal(h[2*i+1])
		if !ok1 || !ok2 {
			return [3]byte{}, false
		}
		rgb[i] = hi<<4 | lo
	}
	for i := 6; i < len(h); i++ {
		if _, ok := hexVal(h[i]); !ok {
			return [3]byte{}, false
		}
	}
	return rgb, true
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

func rgbString(rgb [3]byte) string {
	const digits = "0123456789abcdef"
	b := [7]byte{'#'}
	for i, c := range rgb {
		b[1+2*i] = digits[c>>4]
		b[2+2*i] = digits[c&15]
	}
	return string(b[:])
}
