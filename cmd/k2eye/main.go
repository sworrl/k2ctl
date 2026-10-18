// k2eye lets AI agents see the Creality K2's camera and judge the print, securely.
//
//	k2eye init -printer 192.168.13.215     write ~/.config/k2eye/config.json
//	k2eye token add claude view,analyze    make a token (printed once)
//	k2eye serve                            run the daemon (API + MCP + watcher)
//	k2eye mcp                              stdio MCP bridge for Claude Code / Antigravity
//	k2eye snap out.jpg                     save a frame (no daemon needed)
//	k2eye analyze [check] [provider...]    one verdict on the terminal (no daemon needed)
//
// See docs/vision.md.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/sworrl/k2ctl/internal/vision/eye"
)

var version = "dev"

func usage() {
	fmt.Fprintf(os.Stderr, `k2eye %s: camera + vision-model print checks for the Creality K2

  k2eye init -printer <ip> [-force]         write the config (%s)
  k2eye token add <name> <scopes>           scopes: view,analyze,control (comma list)
  k2eye token list | revoke <name>
  k2eye serve                               run the daemon
  k2eye mcp [-url URL] [-token-file F]      stdio MCP bridge (token from K2EYE_TOKEN or the file)
  k2eye snap [-source auto|live|printer] <out.jpg>
  k2eye analyze [-check print] [-policy all] [provider ...]

`, version, eye.Dir())
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	dir := eye.Dir()
	logger := log.New(os.Stderr, "k2eye ", log.LstdFlags)
	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "init":
		fs := flag.NewFlagSet("init", flag.ExitOnError)
		printer := fs.String("printer", "", "printer IP or hostname")
		force := fs.Bool("force", false, "overwrite an existing config")
		_ = fs.Parse(args)
		if *printer == "" {
			die("init needs -printer <ip>")
		}
		path := filepath.Join(dir, "config.json")
		if _, err := os.Stat(path); err == nil && !*force {
			die(path + " exists (use -force to overwrite)")
		}
		c := eye.Defaults()
		c.Printer = *printer
		c.SetDir(dir)
		check(c.Save())
		fmt.Printf("wrote %s\nnext: k2eye token add claude view,analyze\n", path)

	case "token":
		tok, err := eye.LoadTokens(dir)
		check(err)
		if len(args) == 0 {
			usage()
		}
		switch args[0] {
		case "add":
			if len(args) != 3 {
				die("token add <name> <scopes>   e.g. token add claude view,analyze")
			}
			secret, err := tok.Add(args[1], strings.Split(args[2], ","))
			check(err)
			fmt.Fprintf(os.Stderr, "token %q created. It is shown once; store it now (it is not saved in readable form):\n", args[1])
			fmt.Println(secret)
		case "list":
			for _, t := range tok.List() {
				fmt.Printf("%-16s %-24s %s\n", t.Name, strings.Join(t.Scopes, ","), t.Created.Local().Format("2006-01-02 15:04"))
			}
		case "revoke":
			if len(args) != 2 {
				die("token revoke <name>")
			}
			check(tok.Revoke(args[1]))
			fmt.Println("revoked", args[1], "(a running daemon picks this up on restart)")
		default:
			usage()
		}

	case "serve":
		cfg, err := eye.Load(dir)
		check(err)
		tok, err := eye.LoadTokens(dir)
		check(err)
		if len(tok.List()) == 0 {
			logger.Printf("warning: no tokens yet, every request will be refused (k2eye token add ...)")
		}
		e := eye.New(cfg, tok, logger)
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		go e.RunWatch(ctx)
		go e.RunFeed(ctx)
		srv := &http.Server{Addr: cfg.Listen, Handler: e.Handler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			<-ctx.Done()
			sctx, c := context.WithTimeout(context.Background(), 3*time.Second)
			defer c()
			_ = srv.Shutdown(sctx)
		}()
		scheme := "http"
		if cfg.TLSCert != "" && cfg.TLSKey != "" {
			scheme = "https"
		}
		logger.Printf("version %s, %s://%s, printer %s, k2ctl %s", version, scheme, cfg.Listen, cfg.Printer, cfg.K2ctl)
		if !strings.HasPrefix(cfg.Listen, "127.0.0.1:") && !strings.HasPrefix(cfg.Listen, "localhost:") && scheme == "http" {
			logger.Printf("warning: listening beyond this machine without TLS; tokens cross the network in clear text")
		}
		if scheme == "https" {
			err = srv.ListenAndServeTLS(cfg.TLSCert, cfg.TLSKey)
		} else {
			err = srv.ListenAndServe()
		}
		if err != nil && err != http.ErrServerClosed {
			die(err.Error())
		}

	case "mcp":
		fs := flag.NewFlagSet("mcp", flag.ExitOnError)
		url := fs.String("url", "", "daemon URL (default: from config listen)")
		tf := fs.String("token-file", filepath.Join(dir, "mcp.token"), "file holding the token (chmod 600)")
		_ = fs.Parse(args)
		if *url == "" {
			if cfg, err := eye.Load(dir); err == nil {
				*url = "http://" + cfg.Listen
				if cfg.TLSCert != "" {
					*url = "https://" + cfg.Listen
				}
			} else {
				*url = "http://127.0.0.1:8090"
			}
		}
		token, err := eye.ReadToken(*tf)
		check(err)
		check(eye.Bridge(*url, token, os.Stdin, os.Stdout))

	case "snap":
		fs := flag.NewFlagSet("snap", flag.ExitOnError)
		source := fs.String("source", "auto", "auto, http, live or printer")
		_ = fs.Parse(args)
		if fs.NArg() != 1 {
			die("snap <out.jpg>")
		}
		e := local(dir, logger)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		f, err := e.Frame(ctx, *source, 0)
		check(err)
		check(os.WriteFile(fs.Arg(0), f.JPEG, 0o600))
		fmt.Printf("%s: %dx%d, %d bytes, from %s, stale=%v\n", fs.Arg(0), f.Width, f.Height, f.Bytes, f.Source, f.Stale)

	case "analyze":
		fs := flag.NewFlagSet("analyze", flag.ExitOnError)
		chk := fs.String("check", "print", "print, first_layer, bed_clear or nozzle")
		policy := fs.String("policy", "", "any or all (default from config)")
		source := fs.String("source", "auto", "auto, http, live or printer")
		_ = fs.Parse(args)
		e := local(dir, logger)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		ev, err := e.Analyze(ctx, "cli", *chk, fs.Args(), *policy, *source)
		check(err)
		b, _ := json.MarshalIndent(ev, "", "  ")
		fmt.Println(string(b))

	case "version", "-v", "--version":
		fmt.Println(version)
	default:
		usage()
	}
}

// local builds an Eye for one-shot commands that do not need the daemon.
func local(dir string, logger *log.Logger) *eye.Eye {
	cfg, err := eye.Load(dir)
	check(err)
	tok, err := eye.LoadTokens(dir)
	check(err)
	return eye.New(cfg, tok, logger)
}

func check(err error) {
	if err != nil {
		die(err.Error())
	}
}

func die(msg string) {
	fmt.Fprintln(os.Stderr, "k2eye:", msg)
	os.Exit(1)
}
