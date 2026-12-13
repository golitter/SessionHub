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
	"sessionhub/local-proxy/internal/relay"
	"sessionhub/local-proxy/internal/session"
	"sessionhub/local-proxy/startupmail"
	"sessionhub/web"
)

const usage = `SessionHub local session proxy

  sessionhub serve [-listen 127.0.0.1:3210] [-lan PRIVATE_IP] [-projects FILE | -project DIR ...] [-codex-socket PATH] [-server URL -proxy-id NAME]
  sessionhub list [-cwd DIR] [-limit N] [-cursor CURSOR]
  sessionhub history [-limit N] [-cursor CURSOR] SESSION_ID
  sessionhub send [-request-id ID] SESSION_ID "MESSAGE"

  All commands accept -agent codex (default) or -agent dsh.
  Use -codex EXE or -dsh EXE before positional arguments.
  Only DSH supports -request-id. Reuse it with the same message on retry.
  -lan adds a private IP on the same port. Use HTTP only on a trusted LAN.
  Independent sessions use ~/.sessionhub/<agent>/<date>-<random>.
  Add projects beyond session history in sessionhub/projects.json in your user config directory.
  Override it with -projects FILE or one or more -project DIR flags.
  Relative paths in a file are resolved from its directory.
  -codex-socket uses an existing Codex Unix socket instead of starting -codex.
  serve uses SESSIONHUB_TOKEN or prints a newly generated token to stderr.
  -server connects to a loopback ws:// address or a wss:// server.
  Pair it with -proxy-id and set SESSIONHUB_PROXY_TOKEN to at least 32
  visible ASCII characters, distinct from SESSIONHUB_TOKEN.
  Optional Agently Mail startup notifications use sessionhub/startup-mail.json
  in your user config directory. SESSIONHUB_MAIL_CONFIG accepts an absolute path or off.`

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
	var cwd, projectFile, codexSocket, server, proxyID string
	var projectDirs []string
	var cfg serveConfig
	var connect bool
	if command == "serve" {
		flags.Func("server", "SessionHub server WebSocket URL", func(value string) error {
			server, connect = value, true
			return nil
		})
		flags.Func("proxy-id", "proxy name on the server", func(value string) error {
			proxyID, connect = value, true
			return nil
		})
		flags.Func("codex-socket", "absolute path to an existing shared Codex Unix socket", func(path string) error {
			if codexSocket != "" || strings.TrimSpace(path) == "" {
				return errors.New("provide a single -codex-socket path")
			}
			codexSocket = path
			return nil
		})
		flags.Func("projects", "project configuration file", func(path string) error {
			if projectFile != "" || strings.TrimSpace(path) == "" {
				return errors.New("provide a single -projects file path")
			}
			projectFile = path
			return nil
		})
		flags.Func("project", "extra project directory for new sessions (repeatable)", func(dir string) error {
			projectDirs = append(projectDirs, dir)
			return nil
		})
		flags.StringVar(&cfg.listen, "listen", "127.0.0.1:3210", "loopback IP and port")
		flags.Func("lan", "also listen on this private IP on a trusted LAN", func(value string) error {
			ip := net.ParseIP(value)
			if !ip.IsPrivate() {
				return errors.New("use a private IP without a port, for example 192.168.1.5")
			}
			cfg.lanIP = ip.String()
			return nil
		})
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
		host, _, err := net.SplitHostPort(cfg.listen)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			return errors.New("-listen requires a loopback IP address and port, for example 127.0.0.1:3210")
		}
		if connect {
			token := os.Getenv("SESSIONHUB_PROXY_TOKEN")
			cfg.relay, err = relay.New(server, proxyID, *agent, token)
			if err != nil {
				return err
			}
			if token == os.Getenv("SESSIONHUB_TOKEN") {
				return errors.New("SESSIONHUB_PROXY_TOKEN must differ from SESSIONHUB_TOKEN")
			}
		}
		if codexSocket != "" {
			if *agent != "codex" || *codexPath != "" {
				return errors.New("-codex-socket requires -agent codex and cannot be combined with -codex")
			}
			if err := codex.CheckSocket(ctx, codexSocket); err != nil {
				return err
			}
		}
		cfg.projects, err = loadProjects(*agent, projectFile, projectDirs)
		if err != nil {
			return err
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
		adapter = codex.Adapter{Executable: *codexPath, Stderr: stderr, SocketPath: codexSocket}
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
		return serve(ctx, adapter, cfg, stderr, hostExit)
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

func privateClients(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		ip := net.ParseIP(host)
		if err != nil || !(ip.IsLoopback() || ip.IsPrivate()) {
			http.Error(w, "SessionHub requires a local or private client address", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type serveConfig struct {
	listen   string
	lanIP    string
	projects []httpapi.Project
	relay    *relay.Client
}

func serve(ctx context.Context, adapter session.Adapter, cfg serveConfig, stderr io.Writer, hostExit <-chan error) error {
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
	listener, err := net.Listen("tcp", cfg.listen)
	if err != nil {
		return err
	}
	listeners := []net.Listener{listener}
	if cfg.lanIP != "" {
		// Reuse the port actually assigned, even when -listen specifies :0.
		_, port, _ := net.SplitHostPort(listener.Addr().String())
		lan, err := net.Listen("tcp", net.JoinHostPort(cfg.lanIP, port))
		if err != nil {
			listener.Close()
			return fmt.Errorf("listen on LAN: %w", err)
		}
		listeners = append(listeners, lan)
	}
	mailer, mailErr := startupmail.Load()
	var login *httpapi.MailLogin
	var code string
	if mailer != nil {
		login, code, mailErr = httpapi.NewMailLogin()
	}
	// All transports share per-session writes and queue offers. Login and
	// browser endpoints are available only through the HTTP listeners.
	routes := httpapi.NewRoutes(adapter, cfg.projects...)
	handler := web.WithAPI(httpapi.WithAuthentication(routes, token, login))
	if cfg.lanIP != "" {
		handler = privateClients(handler)
	}
	lifetime, stop := context.WithCancel(ctx)
	defer stop()
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       time.Minute,
		BaseContext:       func(net.Listener) context.Context { return lifetime },
	}
	fmt.Fprintf(stderr, "SessionHub listening at http://%s\n", listener.Addr())
	if cfg.lanIP != "" {
		fmt.Fprintf(stderr, "SessionHub LAN at http://%s\n", listeners[1].Addr())
		fmt.Fprintln(stderr, "HTTP is unencrypted. Only share access on a trusted LAN.")
	}
	if generated {
		fmt.Fprintf(stderr, "SessionHub bearer token: %s\n", token)
	}
	remaining := len(listeners)
	serveErr := make(chan error, remaining)
	for _, listener := range listeners {
		go func() { serveErr <- server.Serve(listener) }()
	}
	if cfg.relay != nil {
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			cfg.relay.Run(lifetime, routes)
		}()
		defer func() { <-finished }()
	}
	if mailErr != nil {
		fmt.Fprintf(stderr, "SessionHub startup email skipped: %v\n", mailErr)
	} else if mailer != nil && ctx.Err() == nil {
		// The LAN listener, when present, is last. Use its assigned port,
		// including when the caller requested port zero.
		target := "http://" + listeners[len(listeners)-1].Addr().String() + "/"
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			if err := mailer.Send(lifetime, target, cfg.lanIP != "", code); err != nil {
				login.Revoke()
				if lifetime.Err() == nil {
					fmt.Fprintf(stderr, "SessionHub startup email failed: %v\n", err)
				}
			} else {
				fmt.Fprintln(stderr, "SessionHub startup email accepted by provider")
			}
		}()
		defer func() { <-finished }()
	}
	var failure error
	select {
	case failure = <-serveErr:
		remaining--
	case <-ctx.Done():
	case exitErr := <-hostExit:
		if ctx.Err() == nil {
			failure = errors.New("DSH Web Host exited unexpectedly. Restart the proxy with the original serve command")
			if exitErr != nil {
				failure = fmt.Errorf("%v (%w)", failure, exitErr)
			}
		}
	}
	// A failed listener or Host can stop the proxy before the process context
	// is canceled. Stop outstanding work before waiting for HTTP shutdown.
	stop()
	deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(deadline); err != nil {
		_ = server.Close()
	}
	for range remaining {
		if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) && failure == nil {
			failure = err
		}
	}
	return failure
}
