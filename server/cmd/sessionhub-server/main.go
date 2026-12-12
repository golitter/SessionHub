// Command sessionhub-server hosts one browser workspace for multiple agents.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"sessionhub/internal/bridge"
	"sessionhub/server/internal/gateway"
	"sessionhub/server/internal/registry"
	"sessionhub/server/internal/relay"
	"sessionhub/web"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("sessionhub-server", flag.ContinueOnError)
	flags.SetOutput(out)
	addr := flags.String("listen", "127.0.0.1:3220", "HTTP address (TLS required outside loopback)")
	config := flags.String("config", "", "proxy registry JSON file (required)")
	db := flags.String("db", "", "SQLite file (default sessionhub.db next to config)")
	cert := flags.String("tls-cert", "", "HTTPS certificate chain file")
	key := flags.String("tls-key", "", "HTTPS private key file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	if *config == "" {
		return errors.New("provide -config with the proxy registry JSON file")
	}
	if *db == "" {
		*db = filepath.Join(filepath.Dir(*config), "sessionhub.db")
	}
	if (*cert == "") != (*key == "") {
		return errors.New("provide both -tls-cert and -tls-key")
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		return err
	}
	if *cert == "" && !net.ParseIP(host).IsLoopback() {
		return errors.New("non-loopback listeners require TLS; use -tls-cert and -tls-key")
	}
	token := os.Getenv("SESSIONHUB_TOKEN")
	if !bridge.ValidToken(token) {
		return errors.New("set SESSIONHUB_TOKEN to a separate browser token of at least 32 visible ASCII characters")
	}

	srv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       90 * time.Second,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}
	scheme := "http"
	if *cert != "" {
		pair, err := tls.LoadX509KeyPair(*cert, *key)
		if err != nil {
			return err
		}
		srv.TLSConfig.Certificates = []tls.Certificate{pair}
		scheme = "https"
	}
	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	records, err := registry.Open(*config, *db, token)
	if err != nil {
		return err
	}
	defer records.Close()
	hub := relay.New(records.Connected)
	defer hub.Close()
	srv.Handler = web.WithAPI(gateway.New(token, records, hub))
	fmt.Fprintf(out, "SessionHub server %s://%s/\n", scheme, listener.Addr())
	done := make(chan error, 1)
	go func() {
		if scheme == "https" {
			done <- srv.ServeTLS(listener, "", "")
		} else {
			done <- srv.Serve(listener)
		}
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		hub.Close()
		deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(deadline); err != nil {
			return srv.Close()
		}
		return nil
	}
}
