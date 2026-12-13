package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Re-execute the test binary as Agently. No real account or external service
// is needed, even when the host has startup mail configured.
func TestMain(m *testing.M) {
	if path := os.Getenv("SESSIONHUB_TEST_OUTBOX"); path != "" && len(os.Args) > 1 && (os.Args[1] == "+me" || os.Args[1] == "message") {
		if os.Getenv("SESSIONHUB_TOKEN") != "" || os.Getenv("UNIFIED_TEST_KEY") != "" {
			os.Exit(1)
		}
		switch os.Args[1] {
		case "+me":
			fmt.Print(`{"ok":true,"data":{"aliases":[{"email":"sender@example.test","is_primary":true}]}}`)
		case "message":
			body, err := os.ReadFile("body.txt")
			f, openErr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil || openErr != nil {
				os.Exit(1)
			}
			if _, err := f.Write(body); err != nil || f.Close() != nil {
				os.Exit(1)
			}
			fmt.Printf(`{"queued":%t}`, os.Getenv("SESSIONHUB_TEST_REJECT") == "")
		}
		return
	}
	// No test may inherit an actual user's mail settings.
	os.Setenv("SESSIONHUB_MAIL_CONFIG", "off")
	os.Exit(m.Run())
}

func TestStartupMailAddress(t *testing.T) {
	for _, tc := range []struct{ host, ip, want string }{
		{"desk.example.test", "192.0.2.5", "https://desk.example.test:45210/"},
		{"192.0.2.5", "192.0.2.5", "https://192.0.2.5:45210/"},
		{"::1", "::1", "https://[::1]:45210/"},
	} {
		addr := &net.TCPAddr{IP: net.ParseIP(tc.ip), Port: 45210}
		if got := browserAddress("https", tc.host, addr); got != tc.want {
			t.Errorf("got %s, want %s", got, tc.want)
		}
	}
}

func TestStartupMailSkipsWildcard(t *testing.T) {
	t.Setenv("SESSIONHUB_MAIL_CONFIG", "off")
	for _, ip := range []net.IP{net.IPv4zero, net.IPv6zero} {
		login, send, err := prepareMail(&net.TCPAddr{IP: ip}, "", nil, "", true)
		if login != nil || send != nil || err == nil || !strings.Contains(err.Error(), "-listen") {
			t.Fatalf("expected a specific IP warning for %v", ip)
		}
	}
}

type startupLog chan string

func (s startupLog) Write(p []byte) (int, error) {
	s <- string(p)
	return len(p), nil
}

func TestUnifiedStartupMail(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if errors.Is(err, os.ErrPermission) {
		t.Skipf("loopback sockets unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	probe.Close()
	dir := t.TempDir()
	cli, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "proxies.json")
	settings := filepath.Join(dir, "startup-mail.json")
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(config, `{"proxies":[{"proxyId":"desk","agent":"codex","name":"Desk","tokenEnv":"UNIFIED_TEST_KEY"}]}`)
	mail, _ := json.Marshal(map[string]string{"from": "sender@example.test", "to": "owner@example.test", "cli": cli})
	write(settings, string(mail))
	token := strings.Repeat("B", 32)
	t.Setenv("SESSIONHUB_TOKEN", token)
	t.Setenv("UNIFIED_TEST_KEY", strings.Repeat("P", 32))
	t.Setenv("SESSIONHUB_MAIL_CONFIG", settings)
	longKey := "SHK-" + strings.Repeat("ab", 32)
	keyPath := filepath.Join(dir, "browser.key")
	write(keyPath, longKey+"\n")
	previous := ""
	for _, mode := range []string{"default", "enabled", "restart", "rejected", "persistent", "persistent-restart", "persistent-rejected", "persistent-no-mail", "persistent-rotated"} {
		t.Run(mode, func(t *testing.T) {
			outbox := filepath.Join(dir, mode)
			t.Setenv("SESSIONHUB_TEST_OUTBOX", outbox)
			rejected := strings.HasSuffix(mode, "rejected")
			if rejected {
				t.Setenv("SESSIONHUB_TEST_REJECT", "yes")
			}
			args := []string{"-config", config, "-listen", "127.0.0.1:0", "-db", ":memory:"}
			notify := mode != "default" && mode != "persistent-no-mail"
			if notify {
				args = append(args, "-startup-mail")
			}
			persistent := strings.HasPrefix(mode, "persistent")
			key := longKey
			if persistent {
				if mode == "persistent-rotated" {
					key = "SHK-" + strings.Repeat("cd", 32)
					write(keyPath, key+"\n")
				}
				args = append(args, "-mail-key-file", keyPath)
			}
			ctx, stop := context.WithCancel(context.Background())
			log := make(startupLog, 32)
			done := make(chan error, 1)
			go func() { done <- run(ctx, args, log); close(log) }()
			defer func() {
				stop()
				for line := range log {
					t.Errorf("unexpected extra startup output (%d bytes)", len(line))
				}
				if err := <-done; err != nil {
					t.Error(err)
				}
				if data, err := os.ReadFile(keyPath); err != nil || string(data) != key+"\n" {
					t.Error("server changed the configured key file")
				}
				if !notify {
					if _, err := os.Stat(outbox); !os.IsNotExist(err) {
						t.Error("mail sent without opting in")
					}
				}
			}()
			line := func() string {
				t.Helper()
				select {
				case text := <-log:
					if strings.Contains(text, "SHM-") || strings.Contains(text, "SHK-") || strings.Contains(text, token) {
						t.Fatal("logged a credential")
					}
					return strings.TrimSpace(text)
				case <-time.After(15 * time.Second):
					t.Fatal("timed out waiting for startup")
					return ""
				}
			}
			url := strings.TrimPrefix(line(), "SessionHub server ")
			if !strings.HasPrefix(url, "http://127.0.0.1:") {
				t.Fatal("server did not announce its bound address")
			}
			check := func(method, key string, status int) *http.Response {
				t.Helper()
				req, err := http.NewRequest(method, url+"api/v1/browser-session", nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("X-SessionHub", "web")
				if key != "" {
					req.Header.Set("Authorization", "Bearer "+key)
				}
				res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
				if err != nil {
					t.Fatal(err)
				}
				res.Body.Close()
				if res.StatusCode != status {
					t.Fatalf("login returned %d, want %d", res.StatusCode, status)
				}
				return res
			}
			header := check("GET", "", 204).Header.Get("X-SessionHub-Mail-Login")
			check("POST", token, 200)
			if mode == "default" {
				if header != "" {
					t.Error("mail login advertised without opting in")
				}
				return
			}
			if persistent {
				if header != "persistent" {
					t.Fatal("expected persistent login on the web page")
				}
				if notify {
					result := line()
					if rejected != strings.Contains(result, "failed") || (!rejected && !strings.Contains(result, "accepted by provider")) {
						t.Fatal("incorrect submission status")
					}
					body, err := os.ReadFile(outbox)
					if err != nil || strings.Count(string(body), key) != 1 || !strings.Contains(string(body), url) ||
						strings.Contains(string(body), token) || strings.Contains(string(body), "SHM-") {
						t.Fatal("email must include the configured key and actual address")
					}
				}
				if key != longKey {
					check("POST", longKey, 401)
				}
				for range 2 {
					cookies := check("POST", key, 200).Cookies()
					if len(cookies) != 1 || cookies[0].MaxAge != 7*86400 || cookies[0].Value == key || !cookies[0].HttpOnly {
						t.Fatal("expected a separate 7-day cookie")
					}
				}
				return
			}
			result := line()
			body, err := os.ReadFile(outbox)
			code := regexp.MustCompile(`SHM-[A-Za-z0-9_-]{24}`).FindString(string(body))
			if err != nil || code == "" || !strings.Contains(string(body), url) || strings.Contains(string(body), token) {
				t.Fatal("expected one-time code and actual listener URL only")
			}
			if mode == "rejected" {
				if !strings.Contains(result, "failed") {
					t.Fatal("missing failure notice")
				}
				check("POST", code, 401)
				return
			}
			if header != "enabled" || !strings.Contains(result, "accepted by provider") {
				t.Fatal("expected mail capability and submission receipt")
			}
			if previous != "" {
				check("POST", previous, 401)
			}
			previous = code
			cookies := check("POST", code, 200).Cookies()
			if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].MaxAge != 3600 {
				t.Fatal("invalid temporary browser session")
			}
			check("POST", code, 401)
		})
	}
}

func TestStartupMailKeyValidation(t *testing.T) {
	config := filepath.Join(t.TempDir(), "proxies.json")
	if err := os.WriteFile(config, []byte(`{"proxies":[{"proxyId":"desk","agent":"codex","name":"Desk","tokenEnv":"UNIFIED_TEST_KEY"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	key := "SHK-" + strings.Repeat("a", 64)
	t.Setenv("SESSIONHUB_TOKEN", strings.Repeat("b", 32))
	t.Setenv("UNIFIED_TEST_KEY", strings.Repeat("c", 32))
	for _, mode := range []string{"missing", "empty", "relative", "directory", "permissions", "short", "malformed", "master", "proxy"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "browser.key")
			file, data, want := path, key, "-mail-key-file"
			switch mode {
			case "empty":
				file = ""
			case "relative":
				file = "browser.key"
			case "directory":
				file = dir
			case "permissions":
				if runtime.GOOS == "windows" {
					t.Skip("Unix permissions")
				}
			case "short":
				data = "SHK-abcd"
			case "malformed":
				data = "SHK-" + strings.Repeat("z", 64)
			case "master":
				t.Setenv("SESSIONHUB_TOKEN", key)
				want = "differ from SESSIONHUB_TOKEN"
			case "proxy":
				t.Setenv("UNIFIED_TEST_KEY", key)
				want = "tokenEnv must supply an independent token"
			}
			if mode != "missing" {
				if err := os.WriteFile(path, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
				if mode == "permissions" {
					if err := os.Chmod(path, 0644); err != nil {
						t.Fatal(err)
					}
					defer os.Chmod(path, 0600)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			db := filepath.Join(dir, "sessionhub.db")
			err := run(ctx, []string{"-listen", "127.0.0.1:0", "-config", config, "-db", db, "-mail-key-file", file}, io.Discard)
			if mode == "proxy" && errors.Is(err, os.ErrPermission) {
				t.Skipf("loopback sockets unavailable: %v", err)
			}
			if err == nil || strings.Contains(err.Error(), data) || !strings.Contains(err.Error(), want) {
				t.Fatalf("expected a credential-safe validation error containing %q", want)
			}
			if _, err := os.Stat(db); !os.IsNotExist(err) {
				t.Fatal("validation must precede database changes")
			}
		})
	}
}
