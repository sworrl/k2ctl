// Package timelapse records one keyframe per layer during a print and turns them into an
// MP4 at the end (camera-ai.md section 7).
//
// Only IDR keyframes are stored, each with its SPS/PPS, so every frame decodes on its own
// and the stock bug of mixing P-frames into the keyframe file (section 9, bug 6) cannot
// happen. Frames go to disk as they arrive (Annex-B work file plus an index), so a crash or
// power cut mid-print loses at most the frame being written; the job resumes on restart.
// The MP4 is written in pure Go (no ffmpeg, no re-encoding): the samples are the camera's
// own keyframes.
package timelapse

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/pmp4"

	"github.com/sworrl/k2ctl/os/media/internal/h264x"
	"github.com/sworrl/k2ctl/os/media/internal/hub"
)

// Config for timelapse recording.
type Config struct {
	Dir          string        // finished MP4s
	WorkDir      string        // in-progress frames (default Dir/.k2cam)
	FPS          int           // output frame rate (default 30)
	MinFreeMB    int           // refuse frames below this much free space (default 200)
	MaxFrames    int           // per job (default 20000)
	KeepRaw      bool          // keep the .h264 work file after rendering
	FrameTimeout time.Duration // wait this long for the next keyframe (default 3 s)
	StaleKey     time.Duration // fallback: accept the last keyframe if younger (default 5 s)
	// Width and Height are reported by Progress when no stored frame has an SPS to read
	// them from (default 1280x720, the camera's format).
	Width, Height int
}

// Status for /status and the Moonraker agent.
type Status struct {
	Active    bool      `json:"active"`
	Name      string    `json:"name,omitempty"`
	Started   time.Time `json:"started,omitempty"`
	Frames    int       `json:"frames"`
	Missed    int       `json:"missed"`
	LastFrame time.Time `json:"last_frame,omitempty"`
	Trigger   string    `json:"trigger,omitempty"` // macro, layer, http
	Rendering bool      `json:"rendering"`
	Last      *Result   `json:"last_result,omitempty"`
}

// Result of a render.
type Result struct {
	Name     string    `json:"name"`
	File     string    `json:"file,omitempty"`
	Frames   int       `json:"frames"`
	Bytes    int64     `json:"bytes"`
	Seconds  float64   `json:"seconds"`
	Finished time.Time `json:"finished"`
	Error    string    `json:"error,omitempty"`
}

// Manager runs at most one job at a time.
type Manager struct {
	cfg Config
	hub *hub.Hub

	frameMu sync.Mutex // serialises frame grabs and finish
	mu      sync.Mutex
	job     *job
	last    *Result
	render  bool

	dimsMu   sync.Mutex // picture size read from a job's first stored frame, per job
	dimsName string
	dimsW    int
	dimsH    int
}

type job struct {
	Name      string    `json:"name"`
	Started   time.Time `json:"started"`
	Frames    int       `json:"frames"`
	Missed    int       `json:"missed"`
	LastFrame time.Time `json:"last_frame"`
	Trigger   string    `json:"trigger"`
	MacroSeen bool      `json:"macro_seen"`
	lastSeq   uint64
	lastGen   uint64
	raw       *os.File
	idx       *os.File
	size      int64
}

// New creates the manager and resumes an unfinished job if one is on disk.
func New(cfg Config, h *hub.Hub) (*Manager, error) {
	if cfg.Dir == "" {
		return nil, errors.New("timelapse dir not set")
	}
	if cfg.WorkDir == "" {
		cfg.WorkDir = filepath.Join(cfg.Dir, ".k2cam")
	}
	if cfg.FPS <= 0 {
		cfg.FPS = 30
	}
	if cfg.MinFreeMB <= 0 {
		cfg.MinFreeMB = 200
	}
	if cfg.MaxFrames <= 0 {
		cfg.MaxFrames = 20000
	}
	if cfg.FrameTimeout <= 0 {
		cfg.FrameTimeout = 3 * time.Second
	}
	if cfg.StaleKey <= 0 {
		cfg.StaleKey = 5 * time.Second
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		cfg.Width, cfg.Height = 1280, 720
	}
	m := &Manager{cfg: cfg, hub: h}
	if err := os.MkdirAll(cfg.WorkDir, 0o755); err != nil {
		return nil, err
	}
	if err := m.resume(); err != nil {
		log.Printf("timelapse: could not resume unfinished job: %v", err)
	}
	return m, nil
}

func (m *Manager) statePath() string { return filepath.Join(m.cfg.WorkDir, "current.json") }
func (m *Manager) rawPath(n string) string {
	return filepath.Join(m.cfg.WorkDir, n+".h264")
}
func (m *Manager) idxPath(n string) string { return filepath.Join(m.cfg.WorkDir, n+".idx") }

// Status returns the current state.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := Status{Rendering: m.render, Last: m.last}
	if j := m.job; j != nil {
		st.Active = true
		st.Name, st.Started, st.Frames, st.Missed, st.LastFrame, st.Trigger = j.Name, j.Started, j.Frames, j.Missed, j.LastFrame, j.Trigger
	}
	return st
}

// Active reports whether a job is running, and whether it has seen explicit frame calls.
func (m *Manager) Active() (active, macroSeen bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.job == nil {
		return false, false
	}
	return true, m.job.MacroSeen
}

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// JobName builds a file-safe job name from a print file name and a time.
func JobName(printFile string, t time.Time) string {
	base := filepath.Base(printFile)
	for _, ext := range []string{".gcode", ".3mf", ".bgcode", ".g"} {
		base = strings.TrimSuffix(base, ext)
	}
	base = strings.Trim(unsafeChars.ReplaceAllString(base, "_"), "._")
	if base == "" || base == "." {
		base = "print"
	}
	if len(base) > 80 {
		base = base[:80]
	}
	return base + "_" + t.Format("20060102-150405")
}

// Start begins a job. If a job with another name is running it is finished first.
func (m *Manager) Start(ctx context.Context, name string) error {
	name = strings.Trim(unsafeChars.ReplaceAllString(name, "_"), "._")
	if name == "" {
		name = JobName("", time.Now())
	}
	m.frameMu.Lock()
	defer m.frameMu.Unlock()
	m.mu.Lock()
	cur := m.job
	m.mu.Unlock()
	if cur != nil {
		if cur.Name == name {
			return nil
		}
		m.finishLocked(ctx)
	}
	return m.open(&job{Name: name, Started: time.Now()})
}

func (m *Manager) open(j *job) error {
	raw, err := os.OpenFile(m.rawPath(j.Name), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	idx, err := os.OpenFile(m.idxPath(j.Name), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		raw.Close()
		return err
	}
	// make the work file agree with the index (a crash can leave a partial frame)
	entries, err := readIndex(idx)
	if err != nil {
		raw.Close()
		idx.Close()
		return err
	}
	var end int64
	if n := len(entries); n > 0 {
		end = entries[n-1].off + int64(entries[n-1].size)
	}
	if fi, err := raw.Stat(); err == nil && fi.Size() < end {
		// index points past the data: drop index entries that are not fully on disk
		for len(entries) > 0 && entries[len(entries)-1].off+int64(entries[len(entries)-1].size) > fi.Size() {
			entries = entries[:len(entries)-1]
		}
		end = 0
		if n := len(entries); n > 0 {
			end = entries[n-1].off + int64(entries[n-1].size)
		}
		_ = idx.Truncate(int64(len(entries)) * idxRecord)
	}
	_ = raw.Truncate(end)
	if _, err := raw.Seek(end, io.SeekStart); err != nil {
		raw.Close()
		idx.Close()
		return err
	}
	if _, err := idx.Seek(int64(len(entries))*idxRecord, io.SeekStart); err != nil {
		raw.Close()
		idx.Close()
		return err
	}
	j.raw, j.idx, j.size, j.Frames = raw, idx, end, len(entries)
	m.mu.Lock()
	m.job = j
	m.mu.Unlock()
	m.saveState()
	log.Printf("timelapse: job %s started (%d frames on disk)", j.Name, j.Frames)
	return nil
}

func (m *Manager) saveState() {
	m.mu.Lock()
	j := m.job
	var b []byte
	if j != nil {
		b, _ = json.Marshal(j)
	}
	m.mu.Unlock()
	if j == nil {
		_ = os.Remove(m.statePath())
		return
	}
	tmp := m.statePath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err == nil {
		_ = os.Rename(tmp, m.statePath())
	}
}

func (m *Manager) resume() error {
	b, err := os.ReadFile(m.statePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var j job
	if err := json.Unmarshal(b, &j); err != nil || j.Name == "" {
		_ = os.Remove(m.statePath())
		return fmt.Errorf("bad state file: %v", err)
	}
	return m.open(&j)
}

// ErrNoFrame means no keyframe could be captured in time (camera down).
var ErrNoFrame = errors.New("no keyframe from camera")

// Frame captures one keyframe into the running job. With no job running it starts one,
// so a bare M5001 in a print still produces a timelapse.
func (m *Manager) Frame(ctx context.Context, trigger string) error {
	m.frameMu.Lock()
	defer m.frameMu.Unlock()
	m.mu.Lock()
	j := m.job
	m.mu.Unlock()
	if j == nil {
		if err := m.open(&job{Name: JobName("", time.Now()), Started: time.Now()}); err != nil {
			return err
		}
		m.mu.Lock()
		j = m.job
		m.mu.Unlock()
	}
	m.mu.Lock()
	j.Trigger = trigger
	if trigger == "macro" {
		j.MacroSeen = true
	}
	m.mu.Unlock()

	if j.Frames >= m.cfg.MaxFrames {
		return fmt.Errorf("frame limit %d reached", m.cfg.MaxFrames)
	}
	if free, ok := freeMB(m.cfg.WorkDir); ok && free < uint64(m.cfg.MinFreeMB) {
		m.missed(j)
		return fmt.Errorf("only %d MB free", free)
	}

	// the next keyframe shows the print as it is now; the camera sends one a second
	wctx, cancel := context.WithTimeout(ctx, m.cfg.FrameTimeout)
	f, err := m.hub.NextKey(wctx)
	cancel()
	if err != nil {
		if k := m.hub.LastKey(); k != nil && time.Since(k.Time) < m.cfg.StaleKey {
			f = k
		} else {
			m.missed(j)
			return ErrNoFrame
		}
	}
	if f.Seq == j.lastSeq && f.Gen == j.lastGen {
		return nil // same keyframe as the last call (layers faster than the GOP)
	}
	// Order matters: the frame bytes go to the work file (and to disk) before the index
	// record that points at them. Readers of the files while the job runs (ReadFrame,
	// /timelapse/frame) rely on it: every whole index record is a frame they can read.
	data := f.AnnexB()
	if _, err := j.raw.Write(data); err != nil {
		m.missed(j)
		return err
	}
	_ = j.raw.Sync()
	var rec [idxRecord]byte
	binary.LittleEndian.PutUint64(rec[0:8], uint64(j.size))
	binary.LittleEndian.PutUint32(rec[8:12], uint32(len(data)))
	if _, err := j.idx.Write(rec[:]); err != nil {
		m.missed(j)
		return err
	}
	_ = j.idx.Sync()
	m.mu.Lock()
	j.size += int64(len(data))
	j.Frames++
	j.LastFrame = time.Now()
	j.lastSeq, j.lastGen = f.Seq, f.Gen
	m.mu.Unlock()
	m.saveState()
	return nil
}

func (m *Manager) missed(j *job) {
	m.mu.Lock()
	j.Missed++
	m.mu.Unlock()
}

// Finish renders the running job to MP4.
func (m *Manager) Finish(ctx context.Context) (*Result, error) {
	m.frameMu.Lock()
	defer m.frameMu.Unlock()
	return m.finishLocked(ctx)
}

func (m *Manager) finishLocked(ctx context.Context) (*Result, error) {
	m.mu.Lock()
	j := m.job
	m.job = nil
	if j != nil {
		m.render = true
	}
	m.mu.Unlock()
	if j == nil {
		return nil, errors.New("no timelapse running")
	}
	m.saveState()
	_ = j.raw.Close()
	_ = j.idx.Close()

	t0 := time.Now()
	res := &Result{Name: j.Name, Frames: j.Frames, Finished: time.Now()}
	var err error
	if j.Frames == 0 {
		err = errors.New("no frames recorded")
	} else {
		res.File, res.Bytes, err = m.renderJob(j.Name)
	}
	res.Seconds = time.Since(t0).Seconds()
	if err != nil {
		res.Error = err.Error()
		log.Printf("timelapse: job %s: %v", j.Name, err)
	} else {
		log.Printf("timelapse: job %s rendered %s (%d frames, %d bytes, %.1fs)", j.Name, res.File, res.Frames, res.Bytes, res.Seconds)
	}
	if err == nil || j.Frames == 0 {
		if !m.cfg.KeepRaw || j.Frames == 0 {
			_ = os.Remove(m.rawPath(j.Name))
		}
		_ = os.Remove(m.idxPath(j.Name))
	}
	m.mu.Lock()
	m.render = false
	m.last = res
	m.mu.Unlock()
	return res, err
}

// Cancel drops the running job and its frames.
func (m *Manager) Cancel() error {
	m.frameMu.Lock()
	defer m.frameMu.Unlock()
	m.mu.Lock()
	j := m.job
	m.job = nil
	m.mu.Unlock()
	if j == nil {
		return errors.New("no timelapse running")
	}
	m.saveState()
	_ = j.raw.Close()
	_ = j.idx.Close()
	_ = os.Remove(m.rawPath(j.Name))
	_ = os.Remove(m.idxPath(j.Name))
	log.Printf("timelapse: job %s cancelled", j.Name)
	return nil
}

const idxRecord = 12 // offset uint64, size uint32

type idxEntry struct {
	off  int64
	size uint32
}

func readIndex(f *os.File) ([]idxEntry, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	n := len(b) / idxRecord
	out := make([]idxEntry, 0, n)
	for i := 0; i < n; i++ {
		r := b[i*idxRecord:]
		out = append(out, idxEntry{off: int64(binary.LittleEndian.Uint64(r[0:8])), size: binary.LittleEndian.Uint32(r[8:12])})
	}
	return out, nil
}

// renderJob writes <Dir>/<name>.mp4 from the work files.
func (m *Manager) renderJob(name string) (string, int64, error) {
	raw, err := os.Open(m.rawPath(name))
	if err != nil {
		return "", 0, err
	}
	defer raw.Close()
	idx, err := os.Open(m.idxPath(name))
	if err != nil {
		return "", 0, err
	}
	entries, err := readIndex(idx)
	idx.Close()
	if err != nil {
		return "", 0, err
	}
	if err := os.MkdirAll(m.cfg.Dir, 0o755); err != nil {
		return "", 0, err
	}
	out := uniquePath(filepath.Join(m.cfg.Dir, name+".mp4"))
	tmp := out + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return "", 0, err
	}
	err = writeMP4(f, raw, entries, m.cfg.FPS)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", 0, err
	}
	if err := os.Rename(tmp, out); err != nil {
		return "", 0, err
	}
	fi, _ := os.Stat(out)
	var size int64
	if fi != nil {
		size = fi.Size()
	}
	return out, size, nil
}

func uniquePath(p string) string {
	if _, err := os.Stat(p); err != nil {
		return p
	}
	ext := filepath.Ext(p)
	base := strings.TrimSuffix(p, ext)
	for i := 1; ; i++ {
		c := fmt.Sprintf("%s-%d%s", base, i, ext)
		if _, err := os.Stat(c); err != nil {
			return c
		}
	}
}

// writeMP4 writes a progressive MP4 with one H.264 track. Each index entry is one Annex-B
// keyframe with 4-byte start codes in r, which is exactly the size of the same frame with
// 4-byte length prefixes (the MP4 sample format). Frames are read one at a time, so memory
// use does not grow with the length of the print.
func writeMP4(w io.Writer, r io.ReaderAt, entries []idxEntry, fps int) error {
	if len(entries) == 0 {
		return errors.New("no frames")
	}
	readFrame := func(e idxEntry) ([][]byte, error) {
		buf := make([]byte, e.size)
		if _, err := r.ReadAt(buf, e.off); err != nil {
			return nil, err
		}
		return h264x.SplitAnnexB(buf), nil
	}
	// parameter sets for the sample description come from the first frame that has them
	var sps, pps []byte
	for _, e := range entries {
		nalus, err := readFrame(e)
		if err != nil {
			return err
		}
		if s, p := h264x.ParamSets(nalus); s != nil && p != nil {
			sps, pps = append([]byte(nil), s...), append([]byte(nil), p...)
			break
		}
	}
	if sps == nil {
		return errors.New("no SPS/PPS in recorded frames")
	}
	const timescale = 90000
	dur := uint32(timescale / fps)
	samples := make([]*pmp4.Sample, 0, len(entries))
	for _, e := range entries {
		e := e
		samples = append(samples, &pmp4.Sample{
			Duration:    dur,
			PayloadSize: e.size,
			GetPayload: func() ([]byte, error) {
				n, err := readFrame(e)
				if err != nil {
					return nil, err
				}
				b := h264x.JoinAVCC(n)
				if uint32(len(b)) != e.size {
					return nil, fmt.Errorf("frame at %d: %d bytes after conversion, expected %d", e.off, len(b), e.size)
				}
				return b, nil
			},
		})
	}
	p := pmp4.Presentation{Tracks: []*pmp4.Track{{
		ID:        1,
		TimeScale: timescale,
		Codec:     &mp4.CodecH264{SPS: sps, PPS: pps},
		Samples:   samples,
	}}}
	return p.Marshal(w)
}

// File is one finished timelapse.
type File struct {
	Name     string    `json:"name"`
	Bytes    int64     `json:"bytes"`
	Modified time.Time `json:"modified"`
}

// Files lists finished MP4s, newest first.
func (m *Manager) Files() []File {
	ents, _ := os.ReadDir(m.cfg.Dir)
	var out []File
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".mp4") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, File{Name: e.Name(), Bytes: fi.Size(), Modified: fi.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Modified.After(out[j].Modified) })
	return out
}

// Dir returns the output directory.
func (m *Manager) Dir() string { return m.cfg.Dir }

// WorkDir returns the directory holding the in-progress frame files.
func (m *Manager) WorkDir() string { return m.cfg.WorkDir }

// --- frames of the print in progress ---
//
// Other programs can fetch the timelapse "so far" (k2screen's progress view, k2eye,
// anything that wants a per-layer picture) without waiting for the MP4. The frames are
// the stored keyframes themselves: each is a self-contained Annex-B access unit (SPS, PPS,
// IDR) that any decoder turns into a picture. Reading is safe while the recorder appends
// because Frame writes a frame's bytes before its index record (see there): the reader
// takes the index length at call time, rounds down to whole records, and every record it
// sees points at bytes already in the work file.

// ErrNoSuchFrame means the requested frame index is past the end of the recording.
var ErrNoSuchFrame = errors.New("no such frame")

// Current describes the job whose frames ReadFrame serves: the live job, or when none is
// running, the newest set of work files still on disk (a job being rendered, or kept raw
// frames). Name is "" and Frames 0 when there is nothing.
type Current struct {
	Name   string
	Active bool
	Frames int // whole index records on disk right now
	Width  int // picture size from the first stored frame's SPS, else Config.Width/Height
	Height int
}

// Progress is the state of the recording in progress (or the last one left on disk).
type Progress struct {
	Current
	Missed    int
	Started   time.Time // zero when no job is live
	LastFrame time.Time // from the recorder when live, else the index file's mtime
}

// StoredFrame is one recorded keyframe.
type StoredFrame struct {
	Name  string
	Index int // 0-based
	Count int // frames on disk when it was read
	Data  []byte
}

// Current reports the job whose frames are readable now and how many there are.
func (m *Manager) Current() Current {
	m.mu.Lock()
	j := m.job
	m.mu.Unlock()
	var c Current
	if j != nil {
		c.Name, c.Active = j.Name, true
	} else {
		c.Name = m.newestWorkJob()
	}
	if c.Name != "" {
		c.Frames, _ = m.frameCount(c.Name)
	}
	c.Width, c.Height = m.dims(c.Name, c.Frames)
	return c
}

// Progress is Current plus the recorder's counters and times.
func (m *Manager) Progress() Progress {
	p := Progress{Current: m.Current()}
	m.mu.Lock()
	j := m.job
	if j != nil && j.Name == p.Name {
		p.Missed, p.Started, p.LastFrame = j.Missed, j.Started, j.LastFrame
	}
	m.mu.Unlock()
	if !p.Active && p.Frames > 0 {
		if fi, err := os.Stat(m.idxPath(p.Name)); err == nil {
			p.LastFrame = fi.ModTime()
		}
	}
	return p
}

// ReadFrame returns stored keyframe n (0-based; n < 0 means the newest) of job name as
// Annex-B bytes with its SPS/PPS. ErrNoSuchFrame when n is past the end or nothing is
// recorded. Safe to call while the recorder appends.
func (m *Manager) ReadFrame(name string, n int) (*StoredFrame, error) {
	if name == "" || name != filepath.Base(name) {
		return nil, ErrNoSuchFrame
	}
	idx, err := os.Open(m.idxPath(name))
	if err != nil {
		return nil, ErrNoSuchFrame
	}
	defer idx.Close()
	count, err := countRecords(idx)
	if err != nil {
		return nil, err
	}
	if n < 0 {
		n = count - 1
	}
	if n < 0 || n >= count {
		return nil, fmt.Errorf("%w: %d of %d", ErrNoSuchFrame, n, count)
	}
	var rec [idxRecord]byte
	if _, err := idx.ReadAt(rec[:], int64(n)*idxRecord); err != nil {
		return nil, err
	}
	e := idxEntry{off: int64(binary.LittleEndian.Uint64(rec[0:8])), size: binary.LittleEndian.Uint32(rec[8:12])}
	if e.size == 0 || e.size > 16<<20 {
		return nil, fmt.Errorf("frame %d: bad index record (size %d)", n, e.size)
	}
	raw, err := os.Open(m.rawPath(name))
	if err != nil {
		return nil, err
	}
	defer raw.Close()
	buf := make([]byte, e.size)
	if _, err := raw.ReadAt(buf, e.off); err != nil {
		return nil, fmt.Errorf("frame %d: %w", n, err)
	}
	return &StoredFrame{Name: name, Index: n, Count: count, Data: buf}, nil
}

// frameCount is the number of whole index records on disk for name.
func (m *Manager) frameCount(name string) (int, error) {
	fi, err := os.Stat(m.idxPath(name))
	if err != nil {
		return 0, err
	}
	return int(fi.Size() / idxRecord), nil
}

func countRecords(idx *os.File) (int, error) {
	fi, err := idx.Stat()
	if err != nil {
		return 0, err
	}
	return int(fi.Size() / idxRecord), nil
}

// newestWorkJob returns the job name of the most recently written index file in the
// work directory, "" if there is none.
func (m *Manager) newestWorkJob() string {
	ents, _ := os.ReadDir(m.cfg.WorkDir)
	var name string
	var newest time.Time
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".idx") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		if name == "" || fi.ModTime().After(newest) {
			name, newest = strings.TrimSuffix(e.Name(), ".idx"), fi.ModTime()
		}
	}
	return name
}

// dims returns the picture size of job name, read once from the SPS of its first stored
// frame; Config.Width/Height when there is no frame or no SPS to parse.
func (m *Manager) dims(name string, frames int) (int, int) {
	if name == "" || frames == 0 {
		return m.cfg.Width, m.cfg.Height
	}
	m.dimsMu.Lock()
	defer m.dimsMu.Unlock()
	if m.dimsName == name {
		return m.dimsW, m.dimsH
	}
	w, h := m.cfg.Width, m.cfg.Height
	if f, err := m.ReadFrame(name, 0); err == nil {
		if sps, _ := h264x.ParamSets(h264x.SplitAnnexB(f.Data)); sps != nil {
			var s h264.SPS
			if err := s.Unmarshal(sps); err == nil && s.Width() > 0 && s.Height() > 0 {
				w, h = s.Width(), s.Height()
			}
		}
	}
	m.dimsName, m.dimsW, m.dimsH = name, w, h
	return w, h
}
