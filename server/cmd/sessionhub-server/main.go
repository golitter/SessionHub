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
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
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

// A TLS certificate may cover the configured DNS name only. Keep that
// name in both the console and the email, even when the port was dynamic.
func browserAddress(scheme, host string, bound *net.TCPAddr) string {
	authority := bound.String()
	if host != "" {
		authority = net.JoinHostPort(host, strconv.Itoa(bound.Port))
	}
	return (&url.URL{Scheme: scheme, Host: authority, Path: "/"}).String()
}

func run(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("sessionhub-server", flag.ContinueOnError)
	flags.SetOutput(out)
	addr := flags.String("listen", "127.0.0.1:3220", "HTTP address (TLS required outside loopback)")
	config := flags.String("config", "", "proxy registry JSON file (required)")
	db := flags.String("db", "", "SQLite file (default sessionhub.db next to config)")
	cert := flags.String("tls-cert", "", "HTTPS certificate chain file")
	key := flags.String("tls-key", "", "HTTPS private key file")
	notify := flags.Bool("startup-mail", false, "email the browser URL and login credential via Agently Mail (single-use by default)")
	var mailKeyFile string
	flags.Func("mail-key-file", "absolute path to a reusable browser login key; -startup-mail sends this key when configured", func(path string) error {
		if path == "" {
			return errors.New("empty -mail-key-file path")
		}
		mailKeyFile = path
		return nil
	})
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
	var mailKey string
	if mailKeyFile != "" {
		mailKey, err = readMailKey(mailKeyFile)
		if err != nil {
			return err
		}
		if mailKey == token {
			return errors.New("the mail login key must differ from SESSIONHUB_TOKEN")
		}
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
	records, err := registry.Open(*config, *db, token, mailKey)
	if err != nil {
		return err
	}
	defer records.Close()
	hub := relay.New(records.Connected)
	defer hub.Close()
	addrTCP := listener.Addr().(*net.TCPAddr)
	address := browserAddress(scheme, host, addrTCP)
	login, send, err := prepareMail(addrTCP, address, records.TokenEnvNames(), mailKey, *notify)
	if err != nil {
		fmt.Fprintf(out, "SessionHub startup email skipped: %v\n", err)
	}
	srv.Handler = web.WithAPI(gateway.NewWithMailLogin(token, records, hub, login))
	fmt.Fprintf(out, "SessionHub server %s\n", address)
	done := make(chan error, 1)
	go func() {
		if scheme == "https" {
			done <- srv.ServeTLS(listener, "", "")
		} else {
			done <- srv.Serve(listener)
		}
	}()
	if send != nil && ctx.Err() == nil {
		// Accept browser and proxy connections while Agently verifies the sender.
		mailCtx, cancel := context.WithCancel(ctx)
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			if err := send(mailCtx); err != nil {
				if !login.Persistent() {
					login.Revoke()
				}
				if mailCtx.Err() == nil {
					fmt.Fprintf(out, "SessionHub startup email failed: %v\n", err)
				}
			} else {
				fmt.Fprintln(out, "SessionHub startup email accepted by provider")
			}
		}()
		defer func() { cancel(); <-finished }()
	}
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
