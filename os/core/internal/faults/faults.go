// Package faults maps Klipper keyNNN codes to readable messages, parses fault lines from the
// gcode output, and keeps the fault history file.
package faults

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed codes.json
var codesJSON []byte

// k2core's own fault codes.
const (
	CodeKlippyShutdown = 9001
	CodeRunout         = 9002
	CodePrepFailed     = 9003
	CodeHeatersOff     = 9004
	CodeJobCheck       = 9005
	CodeNotPaused      = 9006
	CodePowerLoss      = 9007
	CodeCFSOpFailed    = 9008
	CodeFlexInCFS      = 9009
	// A print k2core did not start began with the CFS on and an empty toolhead; paused.
	CodeEmptyHead = 9010
	// Feed watchdog (internal/feedwatch): a warning, and the watchdog acting.
	CodeFeedWarn    = 9020
	CodeFeedStopped = 9021
)

// Entry is one row of the table.
type Entry struct {
	Key      int    `json:"key,omitempty"`
	Code     int    `json:"code,omitempty"`
	Source   string `json:"source"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

var (
	byCode map[int]Entry
	loadMu sync.Once
)

func table() map[int]Entry {
	loadMu.Do(func() {
		var rows []Entry
		if err := json.Unmarshal(codesJSON, &rows); err != nil {
			panic("faults/codes.json: " + err.Error())
		}
		byCode = map[int]Entry{}
		for _, r := range rows {
			if r.Key != 0 {
				r.Code = 2000 + r.Key
			}
			byCode[r.Code] = r
		}
	})
	return byCode
}

// Table returns all entries sorted by code (for docs and tests).
func Table() []Entry {
	t := table()
	out := make([]Entry, 0, len(t))
	for _, e := range t {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}

// Lookup returns the entry for a code (2000+key or 9xxx). Unknown codes get a generic entry.
func Lookup(code int) Entry {
	if e, ok := table()[code]; ok {
		return e
	}
	e := Entry{Code: code, Source: "klipper", Severity: "error"}
	if code > 2000 && code < 3000 {
		e.Key = code - 2000
		e.Message = fmt.Sprintf("Klipper fault key%d.", e.Key)
		switch {
		case e.Key >= 761 && e.Key <= 769:
			e.Source = "prtouch"
		case e.Key >= 781 && e.Key <= 803:
			e.Source = "motor"
		case e.Key >= 831 && e.Key <= 890:
			e.Source = "box"
		}
	} else {
		e.Message = fmt.Sprintf("Fault %d.", code)
	}
	return e
}

// Raw is a fault line as Klipper printed it.
type Raw struct {
	Key    int
	Msg    string
	Values []any
}

var reKey = regexp.MustCompile(`^key(\d+)$`)

// ParseLine finds a fault in one gcode response line. Klipper prints them as
// `!! {"code":"key839","msg":"...","values":[1,"D"]}`. Lines starting `// {` are accepted too.
func ParseLine(line string) (*Raw, bool) {
	s := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(s, "!!"):
		s = strings.TrimSpace(s[2:])
	case strings.HasPrefix(s, "//"):
		s = strings.TrimSpace(s[2:])
	default:
		return nil, false
	}
	i := strings.IndexByte(s, '{')
	if i < 0 {
		return nil, false
	}
	var m struct {
		Code   any    `json:"code"`
		Msg    string `json:"msg"`
		Values any    `json:"values"`
	}
	if json.Unmarshal([]byte(s[i:]), &m) != nil {
		return nil, false
	}
	code, ok := m.Code.(string)
	if !ok {
		return nil, false
	}
	km := reKey.FindStringSubmatch(code)
	if km == nil {
		return nil, false
	}
	n, _ := strconv.Atoi(km[1])
	r := &Raw{Key: n, Msg: m.Msg}
	switch v := m.Values.(type) {
	case []any:
		r.Values = v
	case nil:
		r.Values = []any{}
	default:
		r.Values = []any{v}
	}
	return r, true
}

// Record is one fault as k2core reports and stores it (API.md "Fault record").
type Record struct {
	ID           string    `json:"id"`
	Time         time.Time `json:"time"`
	Code         int       `json:"code"`
	Key          string    `json:"key"`
	Source       string    `json:"source"`
	Severity     string    `json:"severity"`
	Message      string    `json:"message"`
	RawMsg       string    `json:"raw_msg"`
	Values       []any     `json:"values"`
	Printing     bool      `json:"printing"`
	Action       string    `json:"action"`
	Acknowledged bool      `json:"acknowledged"`
}

// NewRecord fills a record from the table.
func NewRecord(code int, now time.Time) Record {
	e := Lookup(code)
	r := Record{Time: now.UTC(), Code: code, Source: e.Source, Severity: e.Severity, Message: e.Message, Values: []any{}, Action: "none"}
	if e.Key != 0 {
		r.Key = fmt.Sprintf("key%d", e.Key)
	}
	return r
}

// Store keeps the fault history in a JSON file, newest last.
type Store struct {
	path string
	max  int
	mu   sync.Mutex
	recs []Record
	seq  int
}

func NewStore(path string, max int) *Store {
	if max <= 0 {
		max = 200
	}
	s := &Store{path: path, max: max}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &s.recs)
	}
	return s
}

// Add stores r and returns it with its id set.
func (s *Store) Add(r Record) Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	r.ID = fmt.Sprintf("f-%d-%d", r.Time.UnixMilli(), s.seq)
	if r.Values == nil {
		r.Values = []any{}
	}
	s.recs = append(s.recs, r)
	if len(s.recs) > s.max {
		s.recs = s.recs[len(s.recs)-s.max:]
	}
	s.saveLocked()
	return r
}

// Active returns unacknowledged records, newest first.
func (s *Store) Active() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Record{}
	for i := len(s.recs) - 1; i >= 0; i-- {
		if !s.recs[i].Acknowledged {
			out = append(out, s.recs[i])
		}
	}
	return out
}

// History returns up to limit records, newest first.
func (s *Store) History(limit int) []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Record{}
	for i := len(s.recs) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		out = append(out, s.recs[i])
	}
	return out
}

// Ack acknowledges one id, or all when id is "". Returns how many changed.
func (s *Store) Ack(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for i := range s.recs {
		if (id == "" || s.recs[i].ID == id) && !s.recs[i].Acknowledged {
			s.recs[i].Acknowledged = true
			n++
		}
	}
	if n > 0 {
		s.saveLocked()
	}
	return n
}

func (s *Store) saveLocked() {
	if s.path == "" {
		return
	}
	b, err := json.MarshalIndent(s.recs, "", " ")
	if err != nil {
		return
	}
	os.MkdirAll(filepath.Dir(s.path), 0o755)
	tmp := s.path + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		os.Rename(tmp, s.path)
	}
}
