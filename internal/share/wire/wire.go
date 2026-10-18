// Package wire is the sealed feed format between the k2ctl publisher on the printer
// and the k2share relay (docs/share.md, "The feed: sealed datagrams and sealed blobs").
// Both sides import it, so the two never disagree on a byte.
//
// Every message is encrypted and authenticated with XChaCha20-Poly1305 under a
// session key Ks = HKDF-SHA256(K, salt = S, info = "k2share-v2 session"), where K is
// the 32-byte channel key from the pairing link and S the publisher's random 16-byte
// session id. The nonce is S || seq (seq a big-endian u64, strictly increasing within
// a session, starting at 1), so a nonce never repeats and a replay is a lower seq.
// Inside the ciphertext the body is followed by the printer's Ed25519 signature, so a
// party holding K alone (a hacked relay) still cannot forge a message.
//
// Datagram (UDP, at most MaxDatagram bytes):
//
//	"K2S2" u8 ver=2 u8 type channel(16) session(16) seq(u64 BE)   = 46 bytes, the AEAD aad
//	XChaCha20-Poly1305(Ks, nonce = S||seq, aad = header, plaintext = body || sig(64))
//
// The signature covers header || body. An ack (type 7, relay to printer) has no
// signature: the relay owns no signing key and an ack carries no authority. Its
// nonce is S || (seq with the top bit set), because both directions share Ks and
// the printer already used S || seq: an AEAD nonce must never be used twice.
//
// Blob (one TCP PUT per blob): the body on the wire is
//
//	XChaCha20-Poly1305(Ks, nonce = S||seq, aad = BlobAAD, plaintext = data || sig(64))
//	BlobAAD = "blob" || channel(16) || S(16) || seq(u64 BE) || u8 len(kind) || kind || index(u32 BE) || job(u32 BE)
//
// and the signature covers BlobAAD || data. The blob id in the URL is BlobID(data):
// the first 16 bytes of SHA-256(data), base64url, so a resend is idempotent.
package wire

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

const (
	Magic       = "K2S2"
	Version     = 2
	HeaderLen   = 46 // 4 magic + 1 ver + 1 type + 16 channel + 16 session + 8 seq
	MaxDatagram = 1200
	SigLen      = ed25519.SignatureSize
	Overhead    = chacha20poly1305.Overhead
	NonceLen    = chacha20poly1305.NonceSizeX
	BlobMagic   = "blob"
	SessionInfo = "k2share-v2 session"
	LinkScheme  = "k2share2"

	// MaxDatagramBody is the largest body SealDatagram accepts: the datagram cap less
	// the header, the signature and the AEAD tag.
	MaxDatagramBody = MaxDatagram - HeaderLen - SigLen - Overhead
)

// Message types (Header.Type).
const (
	TypeHello     uint8 = 1
	TypeStatus    uint8 = 2
	TypeJobStart  uint8 = 3
	TypeJobEnd    uint8 = 4
	TypeBye       uint8 = 5
	TypeBlobReady uint8 = 6
	TypeAck       uint8 = 7 // relay to printer
	// TypeBlob is the Type a publisher puts in the Header it seals a blob with. A
	// blob carries no type byte on the wire (its kind is in the aad), so the value
	// is a convention, not a format detail.
	TypeBlob uint8 = 0
)

// Blob kinds (X-K2S2-Kind). KindStatus is the TCP fallback for the status datagram
// body when UDP cannot get through.
const (
	KindPath   = "path"
	KindCamera = "camera"
	KindLapse  = "lapse"
	KindStatus = "status"
)

// Body caps per blob kind, in plaintext bytes. The relay answers 413 above them.
var BlobCaps = map[string]int64{
	KindPath:   8 << 20,
	KindCamera: 400 << 10,
	KindLapse:  400 << 10,
	KindStatus: 16 << 10,
}

// Feed header names of the TCP blob PUT.
const (
	HeaderSession = "X-K2S2-Session"
	HeaderSeq     = "X-K2S2-Seq"
	HeaderKind    = "X-K2S2-Kind"
	HeaderIndex   = "X-K2S2-Index"
	HeaderJob     = "X-K2S2-Job"
	HeaderSig     = "X-K2S2-Sig" // relay to widget, on GET
)

var (
	ErrFormat    = errors.New("wire: malformed message")
	ErrVersion   = errors.New("wire: unsupported version")
	ErrSeal      = errors.New("wire: seal does not open")
	ErrSignature = errors.New("wire: bad signature")
	ErrTooLarge  = errors.New("wire: message too large")
	ErrType      = errors.New("wire: wrong message type")
)

// B64 is the encoding of every base64 string in the feed: URL-safe, no padding.
var B64 = base64.RawURLEncoding

// TypeName returns the documented name of a message type, for logs.
func TypeName(t uint8) string {
	switch t {
	case TypeHello:
		return "hello"
	case TypeStatus:
		return "status"
	case TypeJobStart:
		return "job_start"
	case TypeJobEnd:
		return "job_end"
	case TypeBye:
		return "bye"
	case TypeBlobReady:
		return "blob_ready"
	case TypeAck:
		return "ack"
	}
	return fmt.Sprintf("type%d", t)
}

// Header is the 46-byte plaintext prefix of a datagram and the identity of a blob.
type Header struct {
	Ver, Type uint8
	Channel   [16]byte
	Session   [16]byte
	Seq       uint64
}

// Marshal returns the HeaderLen wire bytes. Ver is written as Version when zero.
func (h Header) Marshal() []byte {
	b := make([]byte, 0, HeaderLen)
	b = append(b, Magic...)
	ver := h.Ver
	if ver == 0 {
		ver = Version
	}
	b = append(b, ver, h.Type)
	b = append(b, h.Channel[:]...)
	b = append(b, h.Session[:]...)
	b = binary.BigEndian.AppendUint64(b, h.Seq)
	return b
}

// ParseHeader reads the prefix of a datagram. It does not touch the ciphertext, so
// a listener can route by channel and session before paying for the AEAD.
func ParseHeader(b []byte) (Header, error) {
	if len(b) < HeaderLen {
		return Header{}, fmt.Errorf("%w: %d bytes", ErrFormat, len(b))
	}
	if string(b[:4]) != Magic {
		return Header{}, fmt.Errorf("%w: magic %q", ErrFormat, b[:4])
	}
	h := Header{Ver: b[4], Type: b[5]}
	if h.Ver != Version {
		return Header{}, fmt.Errorf("%w: %d", ErrVersion, h.Ver)
	}
	copy(h.Channel[:], b[6:22])
	copy(h.Session[:], b[22:38])
	h.Seq = binary.BigEndian.Uint64(b[38:46])
	return h, nil
}

// SessionKey derives Ks from the channel key and the session id.
func SessionKey(k [32]byte, s [16]byte) [32]byte {
	var ks [32]byte
	r := hkdf.New(sha256.New, k[:], s[:], []byte(SessionInfo))
	if _, err := io.ReadFull(r, ks[:]); err != nil {
		panic("wire: hkdf: " + err.Error()) // cannot fail for 32 bytes
	}
	return ks
}

// Nonce is S || seq, the 24-byte XChaCha20 nonce of message seq.
func Nonce(s [16]byte, seq uint64) [NonceLen]byte {
	var n [NonceLen]byte
	copy(n[:16], s[:])
	binary.BigEndian.PutUint64(n[16:], seq)
	return n
}

// AckNonce is the nonce of the relay's ack for seq: S || (seq | 1<<63). The
// printer's own seq never reaches 2^63, so the two directions cannot collide.
func AckNonce(s [16]byte, seq uint64) [NonceLen]byte {
	return Nonce(s, seq|1<<63)
}

func aead(ks [32]byte) *chacha20poly1305Cipher {
	c, err := chacha20poly1305.NewX(ks[:])
	if err != nil {
		panic("wire: " + err.Error()) // key length is fixed
	}
	return &chacha20poly1305Cipher{c}
}

// SealDatagram encrypts body under ks, signed by priv, for the printer-to-relay
// direction. hdr.Type must not be TypeAck (see SealAck).
func SealDatagram(ks [32]byte, priv ed25519.PrivateKey, hdr Header, body []byte) ([]byte, error) {
	if hdr.Type == TypeAck {
		return nil, fmt.Errorf("%w: acks are not signed, use SealAck", ErrType)
	}
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("wire: need an Ed25519 private key")
	}
	if len(body) > MaxDatagramBody {
		return nil, fmt.Errorf("%w: body %d > %d", ErrTooLarge, len(body), MaxDatagramBody)
	}
	h := hdr.Marshal()
	signed := append(append(make([]byte, 0, len(h)+len(body)), h...), body...)
	sig := ed25519.Sign(priv, signed)
	plain := append(append(make([]byte, 0, len(body)+SigLen), body...), sig...)
	n := Nonce(hdr.Session, hdr.Seq)
	out := aead(ks).Seal(h, n[:], plain, h)
	return out, nil
}

// OpenDatagram decrypts a datagram and verifies its signature with pub. With a nil
// pub (the first hello of a channel that has no pinned key yet) the signature is
// returned unverified so the caller can check it against the key inside the hello
// with VerifyDatagram. The returned body aliases pkt's decrypted copy, not pkt.
func OpenDatagram(ks [32]byte, pub ed25519.PublicKey, pkt []byte) (Header, []byte, []byte, error) {
	hdr, err := ParseHeader(pkt)
	if err != nil {
		return Header{}, nil, nil, err
	}
	if hdr.Type == TypeAck {
		return hdr, nil, nil, fmt.Errorf("%w: ack, use OpenAck", ErrType)
	}
	if len(pkt) > MaxDatagram {
		return hdr, nil, nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, len(pkt))
	}
	n := Nonce(hdr.Session, hdr.Seq)
	plain, err := aead(ks).Open(nil, n[:], pkt[HeaderLen:], pkt[:HeaderLen])
	if err != nil {
		return hdr, nil, nil, ErrSeal
	}
	if len(plain) < SigLen {
		return hdr, nil, nil, fmt.Errorf("%w: plaintext shorter than a signature", ErrFormat)
	}
	body, sig := plain[:len(plain)-SigLen], plain[len(plain)-SigLen:]
	if pub != nil && !VerifyDatagram(pub, hdr, body, sig) {
		return hdr, nil, nil, ErrSignature
	}
	return hdr, body, sig, nil
}

// VerifyDatagram checks sig over header || body.
func VerifyDatagram(pub ed25519.PublicKey, hdr Header, body, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sig) != SigLen {
		return false
	}
	return ed25519.Verify(pub, SignedDatagram(hdr, body), sig)
}

// SignedDatagram returns the exact bytes a datagram signature covers: header || body.
// The relay publishes them as status.json's "signed" so a widget can re-verify.
func SignedDatagram(hdr Header, body []byte) []byte {
	h := hdr.Marshal()
	return append(h, body...)
}

// SealAck encrypts an ack (relay to printer): same framing, no signature.
func SealAck(ks [32]byte, hdr Header, body []byte) ([]byte, error) {
	if hdr.Type != TypeAck {
		return nil, fmt.Errorf("%w: SealAck is for acks", ErrType)
	}
	if len(body) > MaxDatagram-HeaderLen-Overhead {
		return nil, ErrTooLarge
	}
	h := hdr.Marshal()
	n := AckNonce(hdr.Session, hdr.Seq)
	return aead(ks).Seal(h, n[:], body, h), nil
}

// OpenAck decrypts an ack from the relay.
func OpenAck(ks [32]byte, pkt []byte) (Header, []byte, error) {
	hdr, err := ParseHeader(pkt)
	if err != nil {
		return Header{}, nil, err
	}
	if hdr.Type != TypeAck {
		return hdr, nil, fmt.Errorf("%w: %s is not an ack", ErrType, TypeName(hdr.Type))
	}
	n := AckNonce(hdr.Session, hdr.Seq)
	body, err := aead(ks).Open(nil, n[:], pkt[HeaderLen:], pkt[:HeaderLen])
	if err != nil {
		return hdr, nil, ErrSeal
	}
	return hdr, body, nil
}

// BlobAAD is the associated data of a blob and the prefix of what its signature
// covers. kind must be at most 255 bytes; index is 0 for everything but lapse.
func BlobAAD(hdr Header, kind string, index, job uint32) []byte {
	b := make([]byte, 0, 4+16+16+8+1+len(kind)+8)
	b = append(b, BlobMagic...)
	b = append(b, hdr.Channel[:]...)
	b = append(b, hdr.Session[:]...)
	b = binary.BigEndian.AppendUint64(b, hdr.Seq)
	b = append(b, byte(len(kind)))
	b = append(b, kind...)
	b = binary.BigEndian.AppendUint32(b, index)
	b = binary.BigEndian.AppendUint32(b, job)
	return b
}

// SignedBlob returns the bytes a blob signature covers: BlobAAD || data.
func SignedBlob(hdr Header, kind string, index, job uint32, data []byte) []byte {
	return append(BlobAAD(hdr, kind, index, job), data...)
}

// SealBlob produces the body of PUT /p/{id}/blob/{BlobID(data)}. hdr.Type is ignored
// (a blob has no type byte; the kind is in the aad). The seq comes from the same
// counter as the datagrams.
func SealBlob(ks [32]byte, priv ed25519.PrivateKey, hdr Header, kind string, index, job uint32, data []byte) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("wire: need an Ed25519 private key")
	}
	if len(kind) == 0 || len(kind) > 255 {
		return nil, fmt.Errorf("%w: kind %q", ErrFormat, kind)
	}
	if cap, ok := BlobCaps[kind]; ok && int64(len(data)) > cap {
		return nil, fmt.Errorf("%w: %s %d > %d", ErrTooLarge, kind, len(data), cap)
	}
	aad := BlobAAD(hdr, kind, index, job)
	sig := ed25519.Sign(priv, append(append(make([]byte, 0, len(aad)+len(data)), aad...), data...))
	plain := append(append(make([]byte, 0, len(data)+SigLen), data...), sig...)
	n := Nonce(hdr.Session, hdr.Seq)
	return aead(ks).Seal(nil, n[:], plain, aad), nil
}

// OpenBlob decrypts a blob body and verifies its signature with pub (required: a
// blob is never accepted before a hello pinned the key). It returns the data and
// the signature the relay stores beside it.
func OpenBlob(ks [32]byte, pub ed25519.PublicKey, hdr Header, kind string, index, job uint32, body []byte) ([]byte, []byte, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, nil, fmt.Errorf("%w: no public key", ErrSignature)
	}
	if len(body) < SigLen+Overhead {
		return nil, nil, fmt.Errorf("%w: blob body %d bytes", ErrFormat, len(body))
	}
	aad := BlobAAD(hdr, kind, index, job)
	n := Nonce(hdr.Session, hdr.Seq)
	plain, err := aead(ks).Open(nil, n[:], body, aad)
	if err != nil {
		return nil, nil, ErrSeal
	}
	data, sig := plain[:len(plain)-SigLen], plain[len(plain)-SigLen:]
	if !VerifyBlob(pub, hdr, kind, index, job, data, sig) {
		return nil, nil, ErrSignature
	}
	return data, sig, nil
}

// VerifyBlob checks sig over BlobAAD || data.
func VerifyBlob(pub ed25519.PublicKey, hdr Header, kind string, index, job uint32, data, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sig) != SigLen {
		return false
	}
	return ed25519.Verify(pub, SignedBlob(hdr, kind, index, job, data), sig)
}

// BlobID names a blob by its plaintext: the first 16 bytes of SHA-256, base64url.
func BlobID(data []byte) string {
	sum := sha256.Sum256(data)
	return B64.EncodeToString(sum[:16])
}

// JSON bodies.

// Hello is the body of TypeHello. PubKey is the printer's Ed25519 public key, base64url.
type Hello struct {
	PubKey  string   `json:"pubkey"`
	Printer string   `json:"printer"`
	Version string   `json:"version"`
	Caps    []string `json:"caps"`
}

// PublicKey decodes PubKey.
func (h Hello) PublicKey() (ed25519.PublicKey, error) {
	b, err := B64.DecodeString(h.PubKey)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%w: pubkey is not 32 bytes base64url", ErrFormat)
	}
	return ed25519.PublicKey(b), nil
}

// Filament is one tool's material and colour, from the file header.
type Filament struct {
	Type  string `json:"type"`
	Color string `json:"color"`
}

// Model is the toolpath's extent.
type Model struct {
	Layers   int     `json:"layers"`
	HeightMM float64 `json:"height_mm"`
}

// Status is the allow-list from docs/share.md: decoding a status body into it drops
// every other key, and Normalize bounds the values. Nothing else is ever stored.
type Status struct {
	Seq         int64      `json:"seq"`
	Updated     string     `json:"updated"`
	State       string     `json:"state"`
	Progress    float64    `json:"progress"`
	Layer       int        `json:"layer"`
	TotalLayers int        `json:"total_layers"`
	ElapsedS    int64      `json:"elapsed_s"`
	TimeLeftS   int64      `json:"time_left_s"`
	NozzleC     int        `json:"nozzle_c"`
	BedC        int        `json:"bed_c"`
	ChamberC    int        `json:"chamber_c"`
	Filament    []Filament `json:"filament"`
	Model       *Model     `json:"model,omitempty"`
	HasPath     bool       `json:"has_path"`
	HasCamera   bool       `json:"has_camera"`
	LapseFrames int        `json:"lapse_frames"`
}

// States a status may carry.
var States = []string{"idle", "printing", "paused", "complete", "cancelled", "error"}

// ValidState reports whether s is one of States.
func ValidState(s string) bool {
	for _, v := range States {
		if v == s {
			return true
		}
	}
	return false
}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// Normalize clamps the values to the documented ranges: an unknown state becomes
// "idle", progress is 0..100 with one decimal, counts are non-negative, filament
// types are short ASCII and colours "#rrggbb" (an "#rrggbbaa" loses its alpha).
func (s *Status) Normalize() {
	if !ValidState(s.State) {
		s.State = "idle"
	}
	if math.IsNaN(s.Progress) || s.Progress < 0 {
		s.Progress = 0
	}
	if s.Progress > 100 {
		s.Progress = 100
	}
	s.Progress = math.Round(s.Progress*10) / 10
	s.Layer = max(s.Layer, 0)
	s.TotalLayers = max(s.TotalLayers, 0)
	s.ElapsedS = max(s.ElapsedS, 0)
	s.TimeLeftS = max(s.TimeLeftS, 0)
	s.LapseFrames = max(s.LapseFrames, 0)
	if len(s.Filament) > 16 {
		s.Filament = s.Filament[:16]
	}
	for i := range s.Filament {
		f := &s.Filament[i]
		f.Type = cleanName(f.Type, 24)
		if len(f.Color) == 9 && hexColor.MatchString(f.Color[:7]) {
			f.Color = f.Color[:7]
		}
		if !hexColor.MatchString(f.Color) {
			f.Color = ""
		} else {
			f.Color = strings.ToLower(f.Color)
		}
	}
	if s.Model != nil {
		s.Model.Layers = max(s.Model.Layers, 0)
		if math.IsNaN(s.Model.HeightMM) || s.Model.HeightMM < 0 {
			s.Model.HeightMM = 0
		}
		s.Model.HeightMM = math.Round(s.Model.HeightMM*100) / 100
	}
}

// cleanName keeps printable ASCII up to n bytes; a material name never needs more.
func cleanName(v string, n int) string {
	var b strings.Builder
	for i := 0; i < len(v) && b.Len() < n; i++ {
		if c := v[i]; c >= 0x20 && c < 0x7f {
			b.WriteByte(c)
		}
	}
	return strings.TrimSpace(b.String())
}

// Equal reports whether two statuses would publish the same thing. Status holds a
// slice and a pointer, so == does not compile; this is the comparison to use for
// "only when changed".
func (s Status) Equal(o Status) bool {
	if len(s.Filament) != len(o.Filament) || (s.Model == nil) != (o.Model == nil) {
		return false
	}
	for i := range s.Filament {
		if s.Filament[i] != o.Filament[i] {
			return false
		}
	}
	if s.Model != nil && *s.Model != *o.Model {
		return false
	}
	return s.Seq == o.Seq && s.Updated == o.Updated && s.State == o.State && s.Progress == o.Progress &&
		s.Layer == o.Layer && s.TotalLayers == o.TotalLayers && s.ElapsedS == o.ElapsedS && s.TimeLeftS == o.TimeLeftS &&
		s.NozzleC == o.NozzleC && s.BedC == o.BedC && s.ChamberC == o.ChamberC &&
		s.HasPath == o.HasPath && s.HasCamera == o.HasCamera && s.LapseFrames == o.LapseFrames
}

// ParseStatus applies the allow-list to a raw status body: unknown keys are dropped
// and the values normalised. A body that is not a JSON object is an error.
func ParseStatus(raw []byte) (Status, error) {
	var s Status
	if err := json.Unmarshal(raw, &s); err != nil {
		return Status{}, fmt.Errorf("%w: status: %v", ErrFormat, err)
	}
	s.Normalize()
	return s, nil
}

// JobStart is the body of TypeJobStart.
type JobStart struct {
	Job      uint32     `json:"job"`
	Model    *Model     `json:"model,omitempty"`
	Filament []Filament `json:"filament,omitempty"`
}

// JobEnd is the body of TypeJobEnd. State is complete, cancelled or error.
type JobEnd struct {
	Job   uint32 `json:"job"`
	State string `json:"state"`
}

// BlobReady is the body of TypeBlobReady, sent after a blob was stored over TCP.
type BlobReady struct {
	Job    uint32 `json:"job"`
	Kind   string `json:"kind"`
	N      uint32 `json:"n"`
	ID     string `json:"id"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Ack is the body of TypeAck. Seq is the last seq the relay accepted in this
// session, Lost the gaps it has counted.
type Ack struct {
	Seq  uint64 `json:"seq"`
	Lost uint64 `json:"lost"`
}

// Pairing link: k2share2://host:port/c_<channel>#K_<key>.

// FormatLink builds the pairing link `k2share2 channel new` prints.
func FormatLink(host string, channel [16]byte, key [32]byte) string {
	return LinkScheme + "://" + host + "/" + FormatChannel(channel) + "#" + FormatKey(key)
}

// ParseLink reads a pairing link. host keeps its port (the feed port, UDP and TCP).
func ParseLink(s string) (host string, channel [16]byte, key [32]byte, err error) {
	s = strings.TrimSpace(s)
	rest, ok := strings.CutPrefix(s, LinkScheme+"://")
	if !ok {
		return "", channel, key, fmt.Errorf("%w: link must start with %s://", ErrFormat, LinkScheme)
	}
	path, frag, ok := strings.Cut(rest, "#")
	if !ok {
		return "", channel, key, fmt.Errorf("%w: link has no #K_ key", ErrFormat)
	}
	host, id, ok := strings.Cut(path, "/")
	if !ok || host == "" {
		return "", channel, key, fmt.Errorf("%w: link has no host", ErrFormat)
	}
	id = strings.TrimSuffix(id, "/")
	if channel, err = ParseChannel(id); err != nil {
		return "", channel, key, err
	}
	if key, err = ParseKey(frag); err != nil {
		return "", channel, key, err
	}
	return host, channel, key, nil
}

// ChannelID renders a channel id as "c_" + base64url (22 chars).
func FormatChannel(ch [16]byte) string { return "c_" + B64.EncodeToString(ch[:]) }

// ParseChannel is the inverse of ChannelID.
func ParseChannel(s string) ([16]byte, error) {
	var ch [16]byte
	b64, ok := strings.CutPrefix(s, "c_")
	if !ok {
		return ch, fmt.Errorf("%w: channel id must start with c_", ErrFormat)
	}
	b, err := B64.DecodeString(b64)
	if err != nil || len(b) != 16 {
		return ch, fmt.Errorf("%w: channel id is not 16 bytes base64url", ErrFormat)
	}
	copy(ch[:], b)
	return ch, nil
}

// FormatKey renders a channel key as "K_" + base64url (43 chars).
func FormatKey(k [32]byte) string { return "K_" + B64.EncodeToString(k[:]) }

// FormatSession renders a session id for the X-K2S2-Session header: base64url, 22 chars.
func FormatSession(s [16]byte) string { return B64.EncodeToString(s[:]) }

// ParseSession is the inverse of FormatSession.
func ParseSession(v string) ([16]byte, error) {
	var s [16]byte
	b, err := B64.DecodeString(v)
	if err != nil || len(b) != 16 {
		return s, fmt.Errorf("%w: session is not 16 bytes base64url", ErrFormat)
	}
	copy(s[:], b)
	return s, nil
}

// ParseKey is the inverse of FormatKey.
func ParseKey(s string) ([32]byte, error) {
	var k [32]byte
	b64, ok := strings.CutPrefix(s, "K_")
	if !ok {
		return k, fmt.Errorf("%w: channel key must start with K_", ErrFormat)
	}
	b, err := B64.DecodeString(b64)
	if err != nil || len(b) != 32 {
		return k, fmt.Errorf("%w: channel key is not 32 bytes base64url", ErrFormat)
	}
	copy(k[:], b)
	return k, nil
}
