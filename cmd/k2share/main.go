// k2share is the relay for "share my print status" (docs/share.md): it listens for
// the printer's sealed feed on one port (UDP datagrams and TCP blob PUTs), keeps
// the latest status and pictures per channel, and serves them read-only, with the
// embeddable widget, on another. It never connects to anything.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/sworrl/k2ctl/internal/share/relay"
)

var version = "dev"

func usage() {
	fmt.Fprint(os.Stderr, `k2share: relay and widget for a shared print status

  k2share serve   [-feed :8787] [-listen :8788] [-data DIR] [-public-url URL] [-tls-cert F -tls-key F] [-log-ips] [-trust-proxy]
  k2share channel new -name NAME [-private] [-feed-host host:port] [-public-url URL] [-data DIR]
  k2share channel list   [-data DIR]
  k2share channel revoke ID [-data DIR]
  k2share channel clear  ID [-data DIR]
  k2share demo    [-feed 127.0.0.1:8787] [-listen 127.0.0.1:8788]

`)
}

func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(os.Args[2:])
	case "channel":
		err = channel(os.Args[2:])
	case "demo":
		err = demo(os.Args[2:])
	case "version":
		fmt.Println(version)
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatalf("k2share: %v", err)
	}
}

func dataFlag(fs *flag.FlagSet) *string {
	return fs.String("data", "/var/lib/k2share", "data directory (channels, status, pictures)")
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	feed := fs.String("feed", ":8787", "feed listen address: UDP datagrams and TCP blob PUTs from the printer")
	listen := fs.String("listen", ":8788", "web listen address: status, pictures, widget (put TLS in front, or use -tls-*)")
	data := dataFlag(fs)
	public := fs.String("public-url", "", "URL browsers reach the web side at, e.g. https://status.example.com (for /widget/{id})")
	tlsCert := fs.String("tls-cert", "", "PEM certificate chain: serve the web side over HTTPS directly")
	tlsKey := fs.String("tls-key", "", "PEM private key for -tls-cert")
	logIPs := fs.Bool("log-ips", false, "include client addresses in log lines (off: abuse debugging only)")
	trustProxy := fs.Bool("trust-proxy", false, "rate-limit by X-Forwarded-For (only behind your own reverse proxy)")
	fs.Parse(args)

	logger := log.New(os.Stderr, "k2share ", log.LstdFlags)
	store, err := relay.Open(*data)
	if err != nil {
		return err
	}
	store.Log = logger
	logger.Printf("version %s data=%s channels=%d feed=%s web=%s", version, *data, len(store.List()), *feed, *listen)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	f := &relay.Feed{Store: store, Log: logger, LogIPs: *logIPs}
	errc := make(chan error, 2)
	go func() { errc <- f.ListenAndServe(ctx, *feed) }()

	web := &http.Server{
		Addr:              *listen,
		Handler:           (&relay.Server{Store: store, Log: logger, PublicURL: *public, LogIPs: *logIPs, TrustProxy: *trustProxy}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdown, c := context.WithTimeout(context.Background(), 3*time.Second)
		defer c()
		_ = web.Shutdown(shutdown)
	}()
	go func() {
		var err error
		if *tlsCert != "" {
			err = web.ListenAndServeTLS(*tlsCert, *tlsKey)
		} else {
			err = web.ListenAndServe()
		}
		if err == http.ErrServerClosed {
			err = nil
		}
		errc <- err
	}()
	if err := <-errc; err != nil {
		return err
	}
	return nil
}

func channel(args []string) error {
	if len(args) < 1 {
		usage()
		os.Exit(2)
	}
	switch args[0] {
	case "new":
		fs := flag.NewFlagSet("channel new", flag.ExitOnError)
		name := fs.String("name", "", "a name for the channel (shown in the widget page title)")
		private := fs.Bool("private", false, "also mint a view key: the widget shows the channel only with it")
		feedHost := fs.String("feed-host", "", "host:port the printer sends the feed to (default: the -public-url host and port 8787)")
		public := fs.String("public-url", "", "URL browsers reach the web side at, for the printed widget page and embed")
		data := dataFlag(fs)
		fs.Parse(args[1:])
		if *feedHost == "" {
			if *public == "" {
				return fmt.Errorf("channel new needs -feed-host host:port (or -public-url to derive it)")
			}
			u, err := url.Parse(*public)
			if err != nil || u.Hostname() == "" {
				return fmt.Errorf("bad -public-url %q", *public)
			}
			*feedHost = net.JoinHostPort(u.Hostname(), "8787")
		}
		store, err := relay.Open(*data)
		if err != nil {
			return err
		}
		p, err := relay.NewChannel(store, *name, *feedHost, *private)
		if err != nil {
			return err
		}
		relay.PrintPairing(os.Stdout, p, *public)
		return nil
	case "list":
		fs := flag.NewFlagSet("channel list", flag.ExitOnError)
		data := dataFlag(fs)
		fs.Parse(args[1:])
		store, err := relay.Open(*data)
		if err != nil {
			return err
		}
		relay.ListChannels(os.Stdout, store, time.Now())
		return nil
	case "revoke", "clear":
		fs := flag.NewFlagSet("channel "+args[0], flag.ExitOnError)
		data := dataFlag(fs)
		fs.Parse(args[1:])
		if fs.NArg() != 1 {
			return fmt.Errorf("channel %s needs a channel id", args[0])
		}
		store, err := relay.Open(*data)
		if err != nil {
			return err
		}
		if args[0] == "revoke" {
			err = store.Revoke(fs.Arg(0))
		} else {
			err = store.Clear(fs.Arg(0))
		}
		if err != nil {
			return err
		}
		fmt.Printf("channel %s %sed\n", fs.Arg(0), args[0])
		return nil
	}
	usage()
	os.Exit(2)
	return nil
}
