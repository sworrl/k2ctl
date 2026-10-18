package api

import (
	"io"
	"log"
	"net/http/httptest"
	"testing"

	"github.com/sworrl/k2ctl/internal/state"
)

// Every route pattern must parse: Go's ServeMux panics at registration on a bad one, and
// on 2026-10-17 that took k2ctl down on the printer ("/frame/{n}.jpg" is not a legal
// wildcard segment). Build the whole handler and hit a few routes.
func TestHandlerBuilds(t *testing.T) {
	s := &Server{Store: state.New(), Log: log.New(io.Discard, "", 0), Version: "test"}
	h := s.Handler()
	for _, p := range []string{"/api/version", "/api/status", "/api/share", "/api/timelapse/frames", "/api/timelapse/frame/3.jpg", "/api/timelapse/frame/nope"} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", p, nil))
		if rr.Code == 0 {
			t.Fatalf("%s: no response", p)
		}
	}
}
