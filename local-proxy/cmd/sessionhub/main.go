package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"sessionhub/local-proxy/internal/codex"
	"sessionhub/local-proxy/internal/httpapi"
	"sessionhub/local-proxy/internal/session"
)

const usage = `SessionHub local Codex proxy

  sessionhub serve [-listen 127.0.0.1:3210]
  sessionhub list [-cwd DIR] [-limit N] [-cursor CURSOR]
  sessionhub history [-limit N] [-cursor CURSOR] SESSION_ID
  sessionhub send SESSION_ID "MESSAGE"

  Each command accepts -codex EXE before positional arguments.
  serve uses SESSIONHUB_TOKEN or prints a newly generated token to stderr.`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(stdout, usage)
		return nil
	}
	command := args[0]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprintln(stderr, usage) }
	var adapter codex.Adapter
	adapter.Stderr = stderr
	flags.StringVar(&adapter.Executable, "codex", "", "path to the Codex executable")
	var page session.PageOptions
	var listen, cwd string
	if command == "serve" {
		flags.StringVar(&listen, "listen", "127.0.0.1:3210", "local address")
	}
	if command == "list" {
		flags.StringVar(&cwd, "cwd", "", "original working directory")
	}
	if command == "list" || command == "history" {
		flags.IntVar(&page.Limit, "limit", session.DefaultPageSize, "page size")
		flags.StringVar(&page.Cursor, "cursor", "", "cursor from the previous page")
	}
	if err := flags.Parse(args[1:]); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	positionals := flags.Args()
	encoder := json.NewEncoder(stdout)
	var result any
	var err error
	switch command {
	case "serve":
		if len(positionals) != 0 {
			return errors.New("serve takes flags only")
		}
		return serve(ctx, adapter, listen, stderr)
	case "list":
		if len(positionals) != 0 || page.Limit < 1 {
			return errors.New("list takes flags only and requires a positive limit")
		}
		result, err = adapter.ListSessions(ctx, cwd, page)
	case "history":
		if len(positionals) != 1 || page.Limit < 1 {
			return errors.New("history requires one session ID and a positive limit")
		}
		result, err = adapter.ReadSessionHistory(ctx, positionals[0], page)
	case "send":
		if len(positionals) != 2 {
			return errors.New("send requires a session ID and one quoted message")
		}
		return adapter.SendSessionMessage(ctx, positionals[0], positionals[1], func(event session.Event) error {
			return encoder.Encode(event)
		})
	default:
		return fmt.Errorf("unknown command %q; run sessionhub help", command)
	}
	if err != nil {
		return err
	}
	encoder.SetIndent("", "  ")
	return encoder.Encode(result)
}

func serve(ctx context.Context, adapter session.Adapter, address string, stderr io.Writer) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("-listen requires a loopback IP address and port, for example 127.0.0.1:3210")
	}
	token := os.Getenv("SESSIONHUB_TOKEN")
	generated := token == ""
	if generated {
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return err
		}
		token = base64.RawURLEncoding.EncodeToString(secret)
	}
	if strings.ContainsAny(token, " \t\r\n") {
		return errors.New("SESSIONHUB_TOKEN must be a single token without spaces")
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	server := &http.Server{
		Handler:           httpapi.NewHandler(adapter, token),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       time.Minute,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	fmt.Fprintf(stderr, "SessionHub listening at http://%s\n", listener.Addr())
	if generated {
		fmt.Fprintf(stderr, "SessionHub bearer token: %s\n", token)
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()
	select {
	case err = <-serveErr:
	case <-ctx.Done():
		deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(deadline); err != nil {
			_ = server.Close()
		}
		err = <-serveErr
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
