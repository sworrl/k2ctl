// Package relay is k2share: the listener for the printer's sealed feed, the store
// of the latest status and pictures per channel, and the read-only web side that
// serves them (plus the widget) to browsers. It never opens a connection to
// anything: the printer pushes, browsers pull, and the only packets the relay
// sends unasked are UDP acks back to a sender it just heard from.
package relay

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sworrl/k2ctl/internal/share/wire"
)

// Storage limits from docs/share.md.
const (
	DefaultMaxLapseFrames = 600
	DefaultMaxBytes       = 64 << 20
	MaxLapseIndex         = 599
	MaxStatusBytes        = 16 << 10
)

// Liveness thresholds (docs/share.md, "What the listener knows about liveness").
const (
	liveWindow     = 10 * time.Second
	liveIdleWindow = 30 * time.Second // an idle printer heartbeats every 20 s
	staleWindow    = 60 * time.Second
	offWindow      = 10 * time.Minute
)

var (
	ErrNoChannel = errors.New("relay: no such channel")
	ErrTooLarge  = errors.New("relay: over the channel's storage cap")
)

// Channel is channel.json: identity, keys and the session state the listener needs
// across a restart. The channel key is stored in clear because the relay has to
// decrypt with it; the file is 0600 and the data dir should be too.
type Channel struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Key         string    `json:"key"`                     // K_... channel key
	ViewKeyHash string    `json:"view_key_hash,omitempty"` // hex SHA-256 of v_...
	PubKey      string    `json:"pubkey,omitempty"`        // pinned printer key, base64url
	Created     time.Time `json:"created"`

	// Session state, saved on every accepted datagram so a restarted relay cannot
	// be fed a replay of the current session.
	Session  string    `json:"session,omitempty"` // base64url S
	LastSeq  uint64    `json:"last_seq"`
	LastSeen time.Time `json:"last_seen,omitempty"`
	Lost     uint64    `json:"lost"`
	Job      uint32    `json:"job"`
	Ended    string    `json:"ended,omitempty"` // job_end state while heartbeats continue
	Bye      bool      `json:"bye,omitempty"`
	Pubs     uint64    `json:"pubs"` // statuses accepted; the status ETag
}

// Private reports whether the channel needs a view key.
func (c *Channel) Private() bool { return c.ViewKeyHash != "" }

// storedStatus is status.json: the allow-listed status plus the printer's signature
// and the exact bytes it signed, so a widget can verify without trusting the relay.
type storedStatus struct {
	wire.Status
	Sig    string `json:"sig,omitempty"`
	Signed string `json:"signed,omitempty"`
}

// blobMeta sits next to a blob as <file>.sig: everything a verifier needs to
// rebuild the signed bytes (wire.BlobAAD || data).
type blobMeta struct {
	Sig     string `json:"sig"`
	Session string `json:"session"`
	Seq     uint64 `json:"seq"`
	Kind    string `json:"kind"`
	Index   uint32 `json:"index"`
	Job     uint32 `json:"job"`
	Size    int64  `json:"size"`
	ETag    string `json:"etag"` // hex prefix of SHA-256(data)
	Gzip    bool   `json:"gzip,omitempty"`
}

// channel is a loaded Channel with its runtime state. mu guards everything.
type channel struct {
	mu sync.Mutex
	Channel
	dir    string
	key    [32]byte
	ks     [32]byte // session key of Channel.Session
	pub    ed25519.PublicKey
	size   int64    // bytes of blobs on disk
	frames []uint32 // lapse indices present, ascending
	dgrams uint64   // datagrams since the last ack
	// blobSeqs holds seqs that arrived as blobs above LastSeq: they share the
	// datagram counter, so without this a path upload would look like lost packets.
	blobSeqs map[uint64]struct{}
	status   *storedStatus
	subs     map[chan struct{}]struct{}
}

// Store owns the data directory.
type Store struct {
	Dir            string
	MaxLapseFrames int
	MaxBytes       int64
	Now            func() time.Time
	Log            *log.Logger

	mu    sync.RWMutex
	chans map[string]*channel
}

// Open loads every channel under dir/channels, creating dir when missing.
func Open(dir string) (*Store, error) {
	s := &Store{Dir: dir, MaxLapseFrames: DefaultMaxLapseFrames, MaxBytes: DefaultMaxBytes, Now: time.Now, chans: map[string]*channel{}}
	root := filepath.Join(dir, "channels")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, e := range ents {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "c_") {
			continue
		}
		c, err := loadChannel(filepath.Join(root, e.Name()))
		if err != nil {
			if s.Log != nil {
				s.Log.Printf("channel %s: %v (skipped)", e.Name(), err)
			}
			continue
		}
		s.chans[c.ID] = c
	}
	return s, nil
}

func loadChannel(dir string) (*channel, error) {
	b, err := os.ReadFile(filepath.Join(dir, "channel.json"))
	if err != nil {
		return nil, err
	}
	c := &channel{dir: dir, subs: map[chan struct{}]struct{}{}}
	if err := json.Unmarshal(b, &c.Channel); err != nil {
		return nil, err
	}
	if c.key, err = wire.ParseKey(c.Key); err != nil {
		return nil, err
	}
	if c.PubKey != "" {
		if c.pub, err = (wire.Hello{PubKey: c.PubKey}).PublicKey(); err != nil {
			return nil, err
		}
	}
	if c.Session != "" {
		var s [16]byte
		if sb, err := wire.B64.DecodeString(c.Session); err == nil && len(sb) == 16 {
			copy(s[:], sb)
			c.ks = wire.SessionKey(c.key, s)
		} else {
			c.Session = ""
		}
	}
	c.rescan()
	return c, nil
}

// rescan recomputes the on-disk size and the lapse frame list.
func (c *channel) rescan() {
	c.size = 0
	c.frames = c.frames[:0]
	for _, name := range []string{"camera.jpg", "path.bin"} {
		if fi, err := os.Stat(filepath.Join(c.dir, name)); err == nil {
			c.size += fi.Size()
		}
	}
	ents, _ := os.ReadDir(filepath.Join(c.dir, "lapse"))
	for _, e := range ents {
		var n uint32
		if _, err := fmt.Sscanf(e.Name(), "%04d.jpg", &n); err != nil || e.Name() != frameName(n) {
			continue
		}
		if fi, err := e.Info(); err == nil {
			c.size += fi.Size()
		}
		c.frames = append(c.frames, n)
	}
	sort.Slice(c.frames, func(i, j int) bool { return c.frames[i] < c.frames[j] })
}

func frameName(n uint32) string { return fmt.Sprintf("%04d.jpg", n) }

// Create mints a channel: a random id, a random channel key and, when private, a
// view key. The view key is returned once and only its hash is kept.
func (s *Store) Create(name string, private bool) (*Channel, string, error) {
	var id [16]byte
	var key [32]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, "", err
	}
	if _, err := rand.Read(key[:]); err != nil {
		return nil, "", err
	}
	c := &channel{
		Channel: Channel{ID: wire.FormatChannel(id), Name: name, Key: wire.FormatKey(key), Created: s.Now().UTC()},
		key:     key,
		subs:    map[chan struct{}]struct{}{},
	}
	c.dir = filepath.Join(s.Dir, "channels", c.ID)
	var viewKey string
	if private {
		var v [16]byte
		if _, err := rand.Read(v[:]); err != nil {
			return nil, "", err
		}
		viewKey = "v_" + wire.B64.EncodeToString(v[:])
		c.ViewKeyHash = hashKey(viewKey)
	}
	if err := os.MkdirAll(filepath.Join(c.dir, "lapse"), 0o700); err != nil {
		return nil, "", err
	}
	if err := c.save(); err != nil {
		return nil, "", err
	}
	s.mu.Lock()
	s.chans[c.ID] = c
	s.mu.Unlock()
	ch := c.Channel
	return &ch, viewKey, nil
}

func hashKey(k string) string {
	sum := sha256.Sum256([]byte(k))
	return hex.EncodeToString(sum[:])
}

// viewKeyOK compares a presented view key with the stored hash in constant time.
func (c *Channel) viewKeyOK(presented string) bool {
	if c.ViewKeyHash == "" {
		return true
	}
	if presented == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(hashKey(presented)), []byte(c.ViewKeyHash)) == 1
}

// get returns the loaded channel or nil. A channel minted by `k2share channel new` while
// the server was already running is on disk but not in the map yet, so a miss looks at the
// directory once before saying no (2026-10-17: the first real pairing got 404s for that).
func (s *Store) get(id string) *channel {
	s.mu.RLock()
	c := s.chans[id]
	s.mu.RUnlock()
	if c != nil || !strings.HasPrefix(id, "c_") || strings.ContainsAny(id, "/\\.") {
		return c
	}
	dir := filepath.Join(s.Dir, "channels", id)
	if _, err := os.Stat(filepath.Join(dir, "channel.json")); err != nil {
		return nil
	}
	loaded, err := loadChannel(dir)
	if err != nil {
		if s.Log != nil {
			s.Log.Printf("channel %s: %v (skipped)", id, err)
		}
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c = s.chans[id]; c != nil { // lost a race with another loader
		return c
	}
	s.chans[id] = loaded
	return loaded
}

// Get returns a copy of the channel record.
func (s *Store) Get(id string) (Channel, bool) {
	c := s.get(id)
	if c == nil {
		return Channel{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Channel, true
}

// List returns every channel, oldest first.
func (s *Store) List() []Channel {
	s.mu.RLock()
	out := make([]Channel, 0, len(s.chans))
	for _, c := range s.chans {
		c.mu.Lock()
		out = append(out, c.Channel)
		c.mu.Unlock()
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

// Revoke deletes a channel and everything it stored. The printer paired to it
// gets no answer any more; pair again to move it.
func (s *Store) Revoke(id string) error {
	s.mu.Lock()
	c, ok := s.chans[id]
	delete(s.chans, id)
	s.mu.Unlock()
	if !ok {
		return ErrNoChannel
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for ch := range c.subs {
		close(ch)
	}
	c.subs = nil
	return os.RemoveAll(c.dir)
}

// save writes channel.json atomically. Caller holds c.mu.
func (c *channel) save() error {
	b, err := json.MarshalIndent(c.Channel, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(c.dir, "channel.json"), b, 0o600)
}

// writeAtomic writes to a temp file in the same directory and renames it over
// path, so a reader never sees a half-written file and a crash leaves the old one.
func writeAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Chmod(perm); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// Status.

// loadStatus returns the cached status, reading status.json once. Caller holds c.mu.
func (c *channel) loadStatus() *storedStatus {
	if c.status != nil {
		return c.status
	}
	st := &storedStatus{}
	st.State = "idle"
	if b, err := os.ReadFile(filepath.Join(c.dir, "status.json")); err == nil {
		var on storedStatus
		if json.Unmarshal(b, &on) == nil {
			st = &on
		}
	}
	c.status = st
	return st
}

// putStatus stores an accepted status. Caller holds c.mu.
func (c *channel) putStatus(st wire.Status, sig, signed []byte) error {
	s := &storedStatus{Status: st}
	if sig != nil {
		s.Sig = wire.B64.EncodeToString(sig)
		s.Signed = wire.B64.EncodeToString(signed)
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(c.dir, "status.json"), b, 0o644); err != nil {
		return err
	}
	c.status = s
	c.Pubs++
	return nil
}

// resetStatus is what the viewers see after a full clear: idle, unsigned.
func (c *channel) resetStatus() error {
	return c.putStatus(wire.Status{State: "idle", Updated: time.Now().UTC().Format(time.RFC3339)}, nil, nil)
}

// link derives the liveness state. Caller holds c.mu.
func (c *channel) link(now time.Time) string {
	if c.Bye || c.LastSeen.IsZero() {
		return "off"
	}
	age := now.Sub(c.LastSeen)
	switch {
	case age > offWindow:
		return "off"
	case age > staleWindow:
		return "lost"
	case c.Ended != "":
		return "ended"
	}
	window := liveWindow
	if st := c.loadStatus(); st.State != "printing" && st.State != "paused" {
		window = liveIdleWindow
	}
	if age > window {
		return "stale"
	}
	return "live"
}

// inventory is the relay's own account of what GET will return, as opposed to
// the publisher's signed has_path/has_camera/lapse_frames, which describe what it
// sent. The widget fetches by this.
type inventory struct {
	HasPath     bool   `json:"has_path"`
	HasCamera   bool   `json:"has_camera"`
	LapseFrames uint32 `json:"lapse_frames"` // highest index + 1
	LapseFirst  uint32 `json:"lapse_first"`  // lowest index still stored
	PathETag    string `json:"path_etag,omitempty"`
	CameraETag  string `json:"camera_etag,omitempty"`
}

func (c *channel) inventory() inventory {
	var inv inventory
	if m, ok := c.readMeta(wire.KindPath, 0); ok {
		inv.HasPath, inv.PathETag = true, m.ETag
	}
	if m, ok := c.readMeta(wire.KindCamera, 0); ok {
		inv.HasCamera, inv.CameraETag = true, m.ETag
	}
	if n := len(c.frames); n > 0 {
		inv.LapseFrames = c.frames[n-1] + 1
		inv.LapseFirst = c.frames[0]
	}
	return inv
}

// viewStatus is GET /c/{id}/status.json: the stored status plus the relay's view.
type viewStatus struct {
	*storedStatus
	Link      string    `json:"link"`
	LastSeen  string    `json:"last_seen,omitempty"`
	Job       uint32    `json:"job"`
	Lost      uint64    `json:"lost"`
	Ended     string    `json:"ended,omitempty"`
	Inventory inventory `json:"inventory"`
	PubKey    string    `json:"pubkey,omitempty"`
}

// view renders status.json and its ETag. Caller holds c.mu.
func (c *channel) view(now time.Time) ([]byte, string) {
	v := viewStatus{
		storedStatus: c.loadStatus(),
		Link:         c.link(now),
		Job:          c.Job,
		Lost:         c.Lost,
		Ended:        c.Ended,
		Inventory:    c.inventory(),
		PubKey:       c.PubKey,
	}
	if !c.LastSeen.IsZero() {
		v.LastSeen = c.LastSeen.UTC().Format(time.RFC3339)
	}
	b, _ := json.Marshal(v)
	// The link changes with the clock while seq does not, so it is part of the tag.
	return b, fmt.Sprintf(`"%d-%s"`, c.Pubs, v.Link)
}

// advance moves LastSeq to seq and counts the gap as lost packets, less the seqs
// that arrived as blobs meanwhile. Caller holds c.mu.
func (c *channel) advance(seq uint64) {
	gap := seq - c.LastSeq - 1
	for s := range c.blobSeqs {
		if s <= seq {
			if s > c.LastSeq && gap > 0 {
				gap--
			}
			delete(c.blobSeqs, s)
		}
	}
	c.Lost += gap
	c.LastSeq = seq
}

// sawBlob records a blob's seq for advance. Caller holds c.mu.
func (c *channel) sawBlob(seq uint64) {
	if seq <= c.LastSeq {
		return
	}
	if c.blobSeqs == nil {
		c.blobSeqs = map[uint64]struct{}{}
	}
	c.blobSeqs[seq] = struct{}{}
}

// Subscriptions (SSE). A subscriber gets a poke, not the payload: it renders the
// view itself so a slow client never holds the channel lock.

func (c *channel) subscribe() chan struct{} {
	ch := make(chan struct{}, 1)
	c.mu.Lock()
	if c.subs != nil {
		c.subs[ch] = struct{}{}
	} else {
		close(ch)
	}
	c.mu.Unlock()
	return ch
}

func (c *channel) unsubscribe(ch chan struct{}) {
	c.mu.Lock()
	delete(c.subs, ch)
	c.mu.Unlock()
}

// poke wakes every subscriber. Caller holds c.mu.
func (c *channel) poke() {
	for ch := range c.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Blobs.

func (c *channel) blobFile(kind string, index uint32) string {
	switch kind {
	case wire.KindCamera:
		return filepath.Join(c.dir, "camera.jpg")
	case wire.KindPath:
		return filepath.Join(c.dir, "path.bin")
	case wire.KindLapse:
		return filepath.Join(c.dir, "lapse", frameName(index))
	}
	return ""
}

func (c *channel) readMeta(kind string, index uint32) (blobMeta, bool) {
	var m blobMeta
	b, err := os.ReadFile(c.blobFile(kind, index) + ".sig")
	if err != nil || json.Unmarshal(b, &m) != nil {
		return m, false
	}
	return m, true
}

// putBlob stores data and its meta, evicting the oldest lapse frames to stay under
// the frame and byte caps. Caller holds c.mu. s is needed for the caps.
func (s *Store) putBlob(c *channel, kind string, index uint32, m blobMeta, data []byte) error {
	file := c.blobFile(kind, index)
	if file == "" {
		return fmt.Errorf("relay: unknown blob kind %q", kind)
	}
	var old int64
	if fi, err := os.Stat(file); err == nil {
		old = fi.Size()
	}
	need := c.size - old + int64(len(data))
	isNewFrame := kind == wire.KindLapse && old == 0
	for len(c.frames) > 0 && (need > s.MaxBytes || (isNewFrame && len(c.frames) >= s.MaxLapseFrames)) {
		oldest := c.frames[0]
		if kind == wire.KindLapse && oldest >= index && !(isNewFrame && len(c.frames) >= s.MaxLapseFrames) {
			break // never evict newer frames to fit an older one
		}
		need -= c.removeFrame(oldest)
	}
	if need > s.MaxBytes {
		return ErrTooLarge
	}
	mb, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := writeAtomic(file, data, 0o644); err != nil {
		return err
	}
	if err := writeAtomic(file+".sig", mb, 0o644); err != nil {
		return err
	}
	c.size = need
	if isNewFrame {
		c.frames = append(c.frames, index)
		sort.Slice(c.frames, func(i, j int) bool { return c.frames[i] < c.frames[j] })
	}
	return nil
}

// removeFrame deletes one lapse frame and returns the bytes freed. Caller holds c.mu.
func (c *channel) removeFrame(n uint32) int64 {
	file := c.blobFile(wire.KindLapse, n)
	var freed int64
	if fi, err := os.Stat(file); err == nil {
		freed = fi.Size()
	}
	os.Remove(file)
	os.Remove(file + ".sig")
	for i, f := range c.frames {
		if f == n {
			c.frames = append(c.frames[:i], c.frames[i+1:]...)
			break
		}
	}
	c.size -= freed
	return freed
}

// clearJob removes the path, the camera picture and every lapse frame. Caller holds c.mu.
func (c *channel) clearJob() {
	for _, kind := range []string{wire.KindCamera, wire.KindPath} {
		f := c.blobFile(kind, 0)
		os.Remove(f)
		os.Remove(f + ".sig")
	}
	os.RemoveAll(filepath.Join(c.dir, "lapse"))
	os.MkdirAll(filepath.Join(c.dir, "lapse"), 0o700)
	c.frames = c.frames[:0]
	c.size = 0
}

// clearAll is clearJob plus an idle status and a forgotten session: what revoke
// without deletion looks like.
func (c *channel) clearAll() error {
	c.clearJob()
	c.Session, c.LastSeq, c.Lost, c.Job, c.Ended, c.Bye = "", 0, 0, 0, "", false
	c.LastSeen = time.Time{}
	if err := c.resetStatus(); err != nil {
		return err
	}
	return c.save()
}

// Clear empties a channel's data without deleting it (`k2share channel clear`).
func (s *Store) Clear(id string) error {
	c := s.get(id)
	if c == nil {
		return ErrNoChannel
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.clearAll()
	c.poke()
	return err
}

func etagOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}
