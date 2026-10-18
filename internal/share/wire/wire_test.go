package wire

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type party struct {
	k    [32]byte
	s    [16]byte
	ks   [32]byte
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
	ch   [16]byte
}

func newParty(t *testing.T) *party {
	t.Helper()
	p := &party{}
	rand.Read(p.k[:])
	rand.Read(p.s[:])
	rand.Read(p.ch[:])
	var err error
	p.pub, p.priv, err = ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p.ks = SessionKey(p.k, p.s)
	return p
}

func (p *party) hdr(typ uint8, seq uint64) Header {
	return Header{Type: typ, Channel: p.ch, Session: p.s, Seq: seq}
}

func TestHeaderRoundTrip(t *testing.T) {
	p := newParty(t)
	h := p.hdr(TypeStatus, 0x0102030405060708)
	b := h.Marshal()
	if len(b) != HeaderLen {
		t.Fatalf("header is %d bytes, want %d", len(b), HeaderLen)
	}
	if string(b[:4]) != Magic || b[4] != Version || b[5] != TypeStatus {
		t.Fatalf("header prefix %x", b[:6])
	}
	got, err := ParseHeader(b)
	if err != nil {
		t.Fatal(err)
	}
	got.Ver = 0 // Marshal filled it in
	if got != h {
		t.Fatalf("parsed %+v, want %+v", got, h)
	}
	if !bytes.Equal(b[38:], []byte{1, 2, 3, 4, 5, 6, 7, 8}) {
		t.Fatalf("seq is not big-endian: %x", b[38:])
	}
	if _, err := ParseHeader(b[:HeaderLen-1]); !errors.Is(err, ErrFormat) {
		t.Fatalf("short header: %v", err)
	}
	bad := append([]byte(nil), b...)
	bad[4] = 1
	if _, err := ParseHeader(bad); !errors.Is(err, ErrVersion) {
		t.Fatalf("version 1: %v", err)
	}
}

func TestSessionKeyAndNonce(t *testing.T) {
	p := newParty(t)
	if SessionKey(p.k, p.s) != p.ks {
		t.Fatal("SessionKey is not deterministic")
	}
	var s2 [16]byte
	rand.Read(s2[:])
	if SessionKey(p.k, s2) == p.ks {
		t.Fatal("different sessions gave the same key")
	}
	n := Nonce(p.s, 1)
	if !bytes.Equal(n[:16], p.s[:]) || !bytes.Equal(n[16:], []byte{0, 0, 0, 0, 0, 0, 0, 1}) {
		t.Fatalf("nonce %x", n)
	}
}

func TestDatagramRoundTrip(t *testing.T) {
	p := newParty(t)
	body := []byte(`{"state":"printing","progress":12.3}`)
	pkt, err := SealDatagram(p.ks, p.priv, p.hdr(TypeStatus, 7), body)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkt) != HeaderLen+len(body)+SigLen+Overhead {
		t.Fatalf("packet is %d bytes", len(pkt))
	}
	hdr, got, sig, err := OpenDatagram(p.ks, p.pub, pkt)
	if err != nil {
		t.Fatal(err)
	}
	if hdr.Seq != 7 || hdr.Type != TypeStatus || hdr.Channel != p.ch || hdr.Session != p.s {
		t.Fatalf("header %+v", hdr)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("body %q", got)
	}
	if !VerifyDatagram(p.pub, hdr, got, sig) {
		t.Fatal("returned signature does not verify")
	}
	// Unverified open (first hello) hands the signature back for the caller.
	_, got2, sig2, err := OpenDatagram(p.ks, nil, pkt)
	if err != nil || !bytes.Equal(got2, body) || !bytes.Equal(sig2, sig) {
		t.Fatalf("open without key: %v", err)
	}
}

func TestDatagramTamper(t *testing.T) {
	p := newParty(t)
	pkt, _ := SealDatagram(p.ks, p.priv, p.hdr(TypeStatus, 1), []byte(`{}`))
	for _, i := range []int{5, 10, 30, 45, HeaderLen + 1, len(pkt) - 1} {
		bad := append([]byte(nil), pkt...)
		bad[i] ^= 0x01
		if _, _, _, err := OpenDatagram(p.ks, p.pub, bad); err == nil {
			t.Fatalf("flipped byte %d still opened", i)
		}
	}
}

func TestDatagramWrongKey(t *testing.T) {
	p := newParty(t)
	pkt, _ := SealDatagram(p.ks, p.priv, p.hdr(TypeStatus, 1), []byte(`{}`))
	var other [32]byte
	rand.Read(other[:])
	if _, _, _, err := OpenDatagram(other, p.pub, pkt); !errors.Is(err, ErrSeal) {
		t.Fatalf("wrong session key: %v", err)
	}
	// Right Ks (a hacked relay) but a signature from another printer.
	q := newParty(t)
	pkt2, _ := SealDatagram(p.ks, q.priv, p.hdr(TypeStatus, 1), []byte(`{}`))
	if _, _, _, err := OpenDatagram(p.ks, p.pub, pkt2); !errors.Is(err, ErrSignature) {
		t.Fatalf("foreign signature: %v", err)
	}
}

func TestDatagramReplayIsANonceReuse(t *testing.T) {
	// The format gives a replay no new bytes: the same seq produces the same packet
	// prefix, so a listener's "seq <= last" rule is all it needs. Two different
	// bodies under one seq must still differ in ciphertext.
	p := newParty(t)
	a, _ := SealDatagram(p.ks, p.priv, p.hdr(TypeStatus, 3), []byte(`{"a":1}`))
	b, _ := SealDatagram(p.ks, p.priv, p.hdr(TypeStatus, 3), []byte(`{"a":1}`))
	if !bytes.Equal(a, b) {
		t.Fatal("sealing is not deterministic for a fixed seq")
	}
	c, _ := SealDatagram(p.ks, p.priv, p.hdr(TypeStatus, 4), []byte(`{"a":1}`))
	if bytes.Equal(a[HeaderLen:], c[HeaderLen:]) {
		t.Fatal("seq is not part of the nonce")
	}
}

func TestDatagramSize(t *testing.T) {
	p := newParty(t)
	if _, err := SealDatagram(p.ks, p.priv, p.hdr(TypeStatus, 1), make([]byte, MaxDatagramBody)); err != nil {
		t.Fatalf("max body: %v", err)
	}
	if _, err := SealDatagram(p.ks, p.priv, p.hdr(TypeStatus, 1), make([]byte, MaxDatagramBody+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over max: %v", err)
	}
	pkt, _ := SealDatagram(p.ks, p.priv, p.hdr(TypeStatus, 1), make([]byte, MaxDatagramBody))
	if len(pkt) != MaxDatagram {
		t.Fatalf("largest packet is %d bytes, want %d", len(pkt), MaxDatagram)
	}
}

func TestAck(t *testing.T) {
	p := newParty(t)
	body, _ := json.Marshal(Ack{Seq: 10, Lost: 2})
	if _, err := SealAck(p.ks, p.hdr(TypeStatus, 10), body); !errors.Is(err, ErrType) {
		t.Fatalf("SealAck with a status type: %v", err)
	}
	pkt, err := SealAck(p.ks, p.hdr(TypeAck, 10), body)
	if err != nil {
		t.Fatal(err)
	}
	hdr, got, err := OpenAck(p.ks, pkt)
	if err != nil || hdr.Seq != 10 || !bytes.Equal(got, body) {
		t.Fatalf("OpenAck: %v %q", err, got)
	}
	if _, _, _, err := OpenDatagram(p.ks, p.pub, pkt); !errors.Is(err, ErrType) {
		t.Fatalf("OpenDatagram on an ack: %v", err)
	}
	// The ack for seq 10 and the printer's message 10 share Ks: their nonces must differ.
	a, b := Nonce(p.s, 10), AckNonce(p.s, 10)
	if a == b || b[16]&0x80 == 0 {
		t.Fatalf("ack nonce %x reuses the datagram nonce %x", b, a)
	}
	if _, err := SealDatagram(p.ks, p.priv, p.hdr(TypeAck, 1), body); !errors.Is(err, ErrType) {
		t.Fatalf("SealDatagram with the ack type: %v", err)
	}
}

func TestBlobRoundTrip(t *testing.T) {
	p := newParty(t)
	data := bytes.Repeat([]byte("K2TP"), 1000)
	hdr := p.hdr(0, 42)
	body, err := SealBlob(p.ks, p.priv, hdr, KindLapse, 7, 3, data)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) != len(data)+SigLen+Overhead {
		t.Fatalf("blob body is %d bytes", len(body))
	}
	got, sig, err := OpenBlob(p.ks, p.pub, hdr, KindLapse, 7, 3, body)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("OpenBlob: %v", err)
	}
	if !VerifyBlob(p.pub, hdr, KindLapse, 7, 3, got, sig) {
		t.Fatal("blob signature does not re-verify")
	}
	// Every aad field is bound.
	if _, _, err := OpenBlob(p.ks, p.pub, hdr, KindCamera, 7, 3, body); !errors.Is(err, ErrSeal) {
		t.Fatalf("kind swap: %v", err)
	}
	if _, _, err := OpenBlob(p.ks, p.pub, hdr, KindLapse, 8, 3, body); !errors.Is(err, ErrSeal) {
		t.Fatalf("index swap: %v", err)
	}
	if _, _, err := OpenBlob(p.ks, p.pub, hdr, KindLapse, 7, 4, body); !errors.Is(err, ErrSeal) {
		t.Fatalf("job swap: %v", err)
	}
	h2 := hdr
	h2.Seq = 43
	if _, _, err := OpenBlob(p.ks, p.pub, h2, KindLapse, 7, 3, body); !errors.Is(err, ErrSeal) {
		t.Fatalf("seq swap: %v", err)
	}
	bad := append([]byte(nil), body...)
	bad[100] ^= 0x80
	if _, _, err := OpenBlob(p.ks, p.pub, hdr, KindLapse, 7, 3, bad); !errors.Is(err, ErrSeal) {
		t.Fatalf("tampered: %v", err)
	}
	if _, _, err := OpenBlob(p.ks, nil, hdr, KindLapse, 7, 3, body); !errors.Is(err, ErrSignature) {
		t.Fatalf("no pinned key: %v", err)
	}
	q := newParty(t)
	forged, _ := SealBlob(p.ks, q.priv, hdr, KindLapse, 7, 3, data)
	if _, _, err := OpenBlob(p.ks, p.pub, hdr, KindLapse, 7, 3, forged); !errors.Is(err, ErrSignature) {
		t.Fatalf("forged signature: %v", err)
	}
	if _, err := SealBlob(p.ks, p.priv, hdr, KindCamera, 0, 1, make([]byte, 400<<10+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("camera over cap: %v", err)
	}
}

func TestBlobAADLayout(t *testing.T) {
	p := newParty(t)
	aad := BlobAAD(p.hdr(0, 5), "status", 0, 9)
	if len(aad) != 4+16+16+8+1+6+4+4 {
		t.Fatalf("aad is %d bytes", len(aad))
	}
	if string(aad[:4]) != "blob" || aad[44] != 6 || string(aad[45:51]) != "status" || aad[58] != 9 {
		t.Fatalf("aad layout %x", aad)
	}
}

func TestBlobID(t *testing.T) {
	id := BlobID([]byte("hello"))
	if len(id) != 22 || id != BlobID([]byte("hello")) || id == BlobID([]byte("hellp")) {
		t.Fatalf("BlobID %q", id)
	}
}

func TestStatusAllowList(t *testing.T) {
	raw := []byte(`{"seq":5,"state":"printing","progress":133.33,"layer":-2,"filament":[{"type":"PLA\u0000 Silk","color":"#1E88E5FF"},{"type":"x","color":"red"}],
		"model":{"layers":50,"height_mm":10.004},"file":"secret.gcode","host":"printer.lan","nozzle_c":215}`)
	s, err := ParseStatus(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(s)
	for _, k := range []string{"file", "host", "secret", "printer.lan"} {
		if strings.Contains(string(out), k) {
			t.Fatalf("%q leaked into %s", k, out)
		}
	}
	if s.Progress != 100 || s.Layer != 0 || s.NozzleC != 215 || s.State != "printing" {
		t.Fatalf("normalised %+v", s)
	}
	if s.Filament[0].Color != "#1e88e5" || s.Filament[0].Type != "PLA Silk" || s.Filament[1].Color != "" {
		t.Fatalf("filament %+v", s.Filament)
	}
	if s.Model.HeightMM != 10 {
		t.Fatalf("height %v", s.Model.HeightMM)
	}
	bad, _ := ParseStatus([]byte(`{"state":"exploded"}`))
	if bad.State != "idle" {
		t.Fatalf("unknown state kept: %q", bad.State)
	}
	if _, err := ParseStatus([]byte(`[1,2]`)); err == nil {
		t.Fatal("array accepted as status")
	}
}

func TestLinks(t *testing.T) {
	p := newParty(t)
	link := FormatLink("status.example.com:8787", p.ch, p.k)
	if !strings.HasPrefix(link, "k2share2://status.example.com:8787/c_") || !strings.Contains(link, "#K_") {
		t.Fatalf("link %q", link)
	}
	host, ch, k, err := ParseLink(link + "\n")
	if err != nil || host != "status.example.com:8787" || ch != p.ch || k != p.k {
		t.Fatalf("ParseLink: %v %q", err, host)
	}
	for _, bad := range []string{
		"k2share://h/c_x#K_y",
		"k2share2://h/c_short#" + FormatKey(p.k),
		"k2share2://h/" + FormatChannel(p.ch),
		"k2share2://" + FormatChannel(p.ch) + "#" + FormatKey(p.k),
		"k2share2://h/" + FormatChannel(p.ch) + "#s_notakey",
	} {
		if _, _, _, err := ParseLink(bad); err == nil {
			t.Fatalf("%q parsed", bad)
		}
	}
	if len(FormatChannel(p.ch)) != 24 || len(FormatKey(p.k)) != 45 {
		t.Fatalf("id %d key %d chars", len(FormatChannel(p.ch)), len(FormatKey(p.k)))
	}
}

func TestStatusEqual(t *testing.T) {
	a := Status{State: "printing", Progress: 1, Filament: []Filament{{"PLA", "#112233"}}, Model: &Model{Layers: 3}}
	b := Status{State: "printing", Progress: 1, Filament: []Filament{{"PLA", "#112233"}}, Model: &Model{Layers: 3}}
	if !a.Equal(b) || !b.Equal(a) {
		t.Fatal("equal statuses compare unequal")
	}
	b.Model.Layers = 4
	if a.Equal(b) {
		t.Fatal("model change missed")
	}
	b.Model.Layers = 3
	b.Filament[0].Color = "#000000"
	if a.Equal(b) {
		t.Fatal("filament change missed")
	}
	b.Filament = nil
	if a.Equal(b) || (Status{}).Equal(a) {
		t.Fatal("length change missed")
	}
	if !(Status{}).Equal(Status{}) {
		t.Fatal("zero statuses differ")
	}
}

func TestSession(t *testing.T) {
	p := newParty(t)
	s, err := ParseSession(FormatSession(p.s))
	if err != nil || s != p.s || len(FormatSession(p.s)) != 22 {
		t.Fatalf("session round trip: %v", err)
	}
	if _, err := ParseSession("short"); err == nil {
		t.Fatal("short session parsed")
	}
}

func TestHelloPublicKey(t *testing.T) {
	p := newParty(t)
	h := Hello{PubKey: B64.EncodeToString(p.pub)}
	pk, err := h.PublicKey()
	if err != nil || !pk.Equal(p.pub) {
		t.Fatalf("PublicKey: %v", err)
	}
	if _, err := (Hello{PubKey: "nope"}).PublicKey(); err == nil {
		t.Fatal("bad key accepted")
	}
}
