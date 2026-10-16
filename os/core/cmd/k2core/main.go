// Command k2core is the open replacement for the K2's closed core daemons (master-server and
// friends). It runs as a Moonraker agent. See os/core/DESIGN.md.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/sworrl/k2ctl/os/core/internal/config"
	"github.com/sworrl/k2ctl/os/core/internal/core"
	"github.com/sworrl/k2ctl/os/core/internal/klippy"
)

var version = "0.1.0"

func main() {
	cfgPath := flag.String("config", config.DefaultPath, "config file")
	printDefault := flag.Bool("print-default-config", false, "print the default config and exit")
	showVersion := flag.Bool("version", false, "print the version and exit")
	stderr := flag.Bool("stderr", false, "log to stderr instead of the log file")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}
	if *printDefault {
		b, _ := json.MarshalIndent(config.Default(), "", "  ")
		fmt.Println(string(b))
		return
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "k2core:", err)
		os.Exit(2)
	}

	var out io.Writer = os.Stderr
	if !*stderr && cfg.Log.File != "" {
		rw, err := newRotWriter(cfg.Log.File, cfg.Log.MaxBytes)
		if err != nil {
			fmt.Fprintln(os.Stderr, "k2core: log:", err)
		} else {
			out = rw
		}
	}
	l := log.New(out, "", log.LstdFlags)
	l.Printf("k2core %s starting, config %s", version, *cfgPath)

	// Log the signal that stops k2core: a running print prep is aborted by it, and the log
	// must say so.
	ctx, stop := context.WithCancelCause(context.Background())
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigs
		l.Printf("k2core: got %v, stopping (a running print prep or CFS load is aborted)", sig)
		stop(fmt.Errorf("signal %v", sig))
	}()
	svc := core.New(cfg, l, version, klippy.New(cfg.KlippyUDS))
	svc.Run(ctx)
	l.Printf("k2core stopped")
}

// rotWriter keeps one old file (<path>.1) and starts a new one past maxBytes.
type rotWriter struct {
	mu   sync.Mutex
	path string
	max  int64
	f    *os.File
	size int64
}

func newRotWriter(path string, max int64) (*rotWriter, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	w := &rotWriter{path: path, max: max}
	return w, w.open()
}

func (w *rotWriter) open() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	st, _ := f.Stat()
	w.f, w.size = f, st.Size()
	return nil
}

func (w *rotWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.max > 0 && w.size+int64(len(p)) > w.max {
		w.f.Close()
		os.Rename(w.path, w.path+".1")
		if err := w.open(); err != nil {
			return 0, err
		}
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}
