// Package dsh runs the installed DSH Web Host on loopback. Only this process
// sees the one-time launch URL and the Host's local session cookie.
package dsh

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sessionhub/local-proxy/internal/session"
)

type Adapter struct {
	client   *http.Client
	baseURL  string
	lifetime context.Context
	stop     func()
	exited   <-chan error
	// Each successful session/list publishes an immutable child-to-parent map.
	parents atomic.Pointer[subagentParents]
	// session/list reports a blocked approval as running.
	approving sync.Map
}

func (*Adapter) Agent() string { return "dsh" }

// Exited reports the child process result, including a clean but unexpected exit.
func (a *Adapter) Exited() <-chan error { return a.exited }

// Start owns one Host for the whole CLI operation or serve process. A lost
// HTTP client must not kill the Host while an accepted prompt is running.
func Start(ctx context.Context, executable string) (*Adapter, error) {
	if executable == "" {
		executable = "dsh"
	}
	path, err := exec.LookPath(executable)
	if err != nil {
		return nil, fmt.Errorf("find DSH: %w", err)
	}
	lifetime, cancel := context.WithCancel(ctx)
	cmd := hostCommand(lifetime, path, []string{"--profile", "web", "--no-open", "--host", "127.0.0.1", "--port", "0"})
	cmd.Env = session.AgentEnvironment(cmd.Environ())
	cmd.WaitDelay = 5 * time.Second
	reader, writer := io.Pipe()
	cmd.Stdout, cmd.Stderr = writer, writer
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start DSH: %w", err)
	}
	release, err := trackHost(lifetime, cmd.Process)
	if err != nil {
		cancel()
		reader.Close()
		_ = cmd.Wait()
		return nil, fmt.Errorf("track DSH process: %w", err)
	}
	done := make(chan error, 1)
	go func() {
		exitErr := cmd.Wait()
		writer.Close()
		release()
		done <- exitErr
		close(done)
	}()
	ready := make(chan string, 1)
	go func() {
		defer reader.Close()
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			if link, ok := strings.CutPrefix(scanner.Text(), "dsh web: http://127.0.0.1:"); ok {
				ready <- "http://127.0.0.1:" + link
				break
			}
		}
		// Keep draining output without logging any Host private data.
		_, _ = io.Copy(io.Discard, reader)
	}()
	stop := func() { cancel(); <-done }
	startup, end := context.WithTimeout(ctx, 30*time.Second)
	defer end()
	select {
	case <-startup.Done():
		err = fmt.Errorf("start DSH Web Host: %w", startup.Err())
	case <-done:
		err = errors.New("DSH Web Host exited before startup; check dsh --version and the web profile")
	case link := <-ready:
		var adapter *Adapter
		adapter, err = connect(startup, link)
		if err == nil {
			adapter.lifetime = lifetime
			adapter.stop = stop
			adapter.exited = done
			return adapter, nil
		}
	}
	stop()
	return nil, err
}

func connect(ctx context.Context, link string) (*Adapter, error) {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.User != nil || u.Path != "/" || u.RawQuery == "" {
		return nil, errors.New("invalid DSH Web Host startup URL")
	}
	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Transport: &http.Transport{IdleConnTimeout: time.Minute},
		Jar:       jar, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, errors.New("cannot construct DSH startup request")
	}
	res, err := client.Do(req)
	if err != nil {
		// url.Error would include the one-time launch URL.
		return nil, errors.New("cannot connect to DSH Web Host")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusSeeOther || len(jar.Cookies(u)) == 0 {
		return nil, errors.New("DSH Web Host did not accept its launch URL")
	}
	return &Adapter{client: client, baseURL: "http://" + u.Host}, nil
}

func (a *Adapter) Close() {
	a.client.CloseIdleConnections()
	a.stop()
}
