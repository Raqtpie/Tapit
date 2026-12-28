package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"tapit/internal/pushgateway"
	"tapit/internal/release"
	"tapit/internal/server"
	"tapit/internal/transport"
)

// The minimal image contains no shell or curl. Check only the fixed local
// container port. Never send health checks through an ambient HTTP proxy.
func healthcheck() error {
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Get("http://127.0.0.1:7788/healthz")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var v struct{ Service, Status string }
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1024)).Decode(&v) != nil || v.Service != "tapit-server" || v.Status != "ok" {
		return fmt.Errorf("relay not ready")
	}
	return nil
}

func run() error {
	version := flag.Bool("version", false, "print the Tapit server version and exit")
	check := flag.Bool("healthcheck", false, "test the fixed local container health endpoint and exit")
	listen := flag.String("listen", "127.0.0.1:7788", "local relay address (loopback only)")
	container := flag.Bool("container", false, "listen on container port 7788 (requires --allow-host and a private container network)")
	var allowed []string
	flag.Func("allow-host", "admit a computer by its Tapit relay public key (repeatable)", func(value string) error { allowed = append(allowed, value); return nil })
	flag.Parse()
	if flag.NArg() != 0 {
		return fmt.Errorf("unexpected arguments")
	}
	if *version {
		fmt.Println("tapit-server version", release.Version)
		return nil
	}
	if *check {
		return healthcheck()
	}
	var hub *server.Hub
	var ln net.Listener
	var err error
	if len(allowed) > 0 {
		hub, err = server.NewRestricted(allowed)
		if err != nil {
			return err
		}
	} else {
		hub = server.New()
	}
	defer hub.Close()
	handler, err := pushgateway.Mount(hub.Handler(), os.Getenv)
	if err != nil {
		return err
	}
	if *container {
		if len(allowed) == 0 || *listen != "127.0.0.1:7788" {
			return fmt.Errorf("--container requires --allow-host and cannot override --listen")
		}
		ln, err = net.Listen("tcp4", "0.0.0.0:7788")
	} else {
		ln, err = transport.Listen(*listen)
	}
	if err != nil {
		return err
	}
	defer ln.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	fmt.Fprintf(os.Stderr, "tapit-server listening on %s (allowed hosts: %d, use a TLS reverse proxy)\n", ln.Addr(), len(allowed))
	return transport.Serve(ctx, ln, handler)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
