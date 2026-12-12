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
	"sessionhub/local-proxy/internal/dsh"
	"sessionhub/local-proxy/internal/httpapi"
	"sessionhub/local-proxy/internal/session"
)

const usage = `SessionHub local session proxy

  sessionhub serve [-listen 127.0.0.1:3210]
  sessionhub list [-cwd DIR] [-limit N] [-cursor CURSOR]
  sessionhub history [-limit N] [-cursor CURSOR] SESSION_ID
  sessionhub send [-request-id ID] SESSION_ID "MESSAGE"

  All commands accept -agent codex (default) or -agent dsh.
  Use -codex EXE or -dsh EXE before positional arguments.
  Only DSH supports -request-id. Reuse it with the same message on retry.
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
	agent := flags.String("agent", "codex", "codex or dsh")
	codexPath := flags.String("codex", "", "path to the Codex executable")
	dshPath := flags.String("dsh", "", "path to the DSH executable")
	var requestID *string
	if command == "send" {
		flags.Func("request-id", "DSH request ID for retries", func(id string) error {
			requestID = &id
			return session.ValidateRequestID(id)
		})
	}
	var page session.PageOptions
	var listen, cwd string
	if command == "serve" {
		flags.StringVar(&listen, "listen", "127.0.0.1:3210", "local address")
	}
	if command == "list" {
		flags.StringVar(&cwd, "cwd", "", "session working directory")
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
	switch command {
	case "serve":
		if len(positionals) != 0 {
			return errors.New("serve takes flags only")
		}
		host, _, err := net.SplitHostPort(listen)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			return errors.New("-listen requires a loopback IP address and port, for example 127.0.0.1:3210")
		}
	case "list":
		if len(positionals) != 0 || page.Limit < 1 {
			return errors.New("list takes flags only and requires a positive limit")
		}
	case "history":
		if len(positionals) != 1 || page.Limit < 1 {
			return errors.New("history requires one session ID and a positive limit")
		}
	case "send":
		if len(positionals) != 2 {
			return errors.New("send requires a session ID and one quoted message")
		}
	default:
		return fmt.Errorf("unknown command %q; run sessionhub help", command)
	}
	var adapter session.Adapter
	var hostExit <-chan error
	switch *agent {
	case "codex":
		if *dshPath != "" || requestID != nil {
			return errors.New("-dsh and -request-id require -agent dsh")
		}
		adapter = codex.Adapter{Executable: *codexPath, Stderr: stderr}
	case "dsh":
		if *codexPath != "" {
			return errors.New("-codex requires -agent codex")
		}
		host, err := dsh.Start(ctx, *dshPath)
		if err != nil {
			return err
		}
		defer host.Close()
		adapter = host
		hostExit = host.Exited()
	default:
		return errors.New("-agent must be codex or dsh")
	}

	encoder := json.NewEncoder(stdout)
	var result any
	var err error
	switch command {
	case "serve":
		return serve(ctx, adapter, listen, stderr, hostExit)
	case "list":
		result, err = adapter.ListSessions(ctx, cwd, page)
	case "history":
		result, err = adapter.ReadSessionHistory(ctx, positionals[0], page)
	case "send":
		return session.Send(ctx, adapter, positionals[0], positionals[1], requestID, func(event session.Event) error {
			return encoder.Encode(event)
		})
	}
	if err != nil {
		return err
	}
	encoder.SetIndent("", "  ")
	return encoder.Encode(result)
}

func serve(ctx context.Context, adapter session.Adapter, address string, stderr io.Writer, hostExit <-chan error) error {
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
	var failure error
	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	case exitErr := <-hostExit:
		if ctx.Err() == nil {
			failure = errors.New("DSH Web Host exited unexpectedly. Restart the proxy with the original serve command")
			if exitErr != nil {
				failure = fmt.Errorf("%v (%w)", failure, exitErr)
			}
		}
	}
	deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(deadline); err != nil {
		_ = server.Close()
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return failure
}
