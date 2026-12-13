package main

import (
	"bufio"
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
	"slices"
	"strings"
	"testing"
	"time"

	"sessionhub/local-proxy/startupmail"
)

// The test process stands in for Tencent's CLI. Only the two documented
// commands are accepted. Do not contact a real account during regression tests.
func fakeAgently() int {
	dir := os.Getenv("SESSIONHUB_TEST_AGENTLY")
	mode := os.Getenv("SESSIONHUB_TEST_MAIL_MODE")
	if os.Getenv("SESSIONHUB_TOKEN") != "" || os.Getenv("SESSIONHUB_PROXY_TOKEN") != "" ||
		os.Getenv("SESSIONHUB_MAIL_CONFIG") != "" || os.Getenv("AGENTLY_WORKSPACE") != "test-monitor" {
		return 1
	}
	if mode == "https" && (os.Getenv("HUB_TEST_DESKTOP_KEY") != "" || os.Getenv("Hub_Test_Laptop_Key") != "") {
		return 1
	}
	if os.Args[1] == "+me" {
		if mode == "expired" {
			fmt.Fprintln(os.Stderr, "private-provider-diagnostic")
			return 3
		}
		fmt.Printf(`{"ok":true,"data":{"aliases":[{"email":"sender@agent.qq.com","is_primary":%t},{"email":"other@agent.qq.com","is_primary":%t}]}}`, mode != "mismatch", mode == "mismatch")
		return 0
	}
	want := []string{"message", "+send", "--to", "owner@example.test", "--subject", "SessionHub 启动通知", "--body-file", "./body.txt", "--body-format", "plain", "--confirmed"}
	if !slices.Equal(os.Args[1:], want) {
		return 2
	}
	body, err := os.ReadFile("./body.txt")
	if err != nil || strings.Contains(string(body), "test-proxy-only") {
		return 2
	}
	info, err := os.Stat("./body.txt")
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return 2
	}
	cwd, _ := os.Getwd()
	if err := os.WriteFile(filepath.Join(dir, "body-dir"), []byte(cwd), 0600); err != nil {
		return 2
	}
	out, err := os.OpenFile(filepath.Join(dir, "deliveries"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return 3
	}
	defer out.Close()
	fmt.Fprintln(out, string(body))
	switch mode {
	case "failure":
		fmt.Fprintln(os.Stderr, "private-provider-diagnostic", string(body))
		return 3
	case "confirmation":
		fmt.Println(`{"ok":true,"data":{"confirmation_required":true,"confirmation_token":"private-provider-diagnostic"}}`)
	case "missing":
		fmt.Println(`{"ok":true,"data":{}}`)
	case "flat":
		fmt.Println(`{"queued":true}`)
	case "rejected":
		fmt.Println(`{"ok":false,"queued":true}`)
	case "pending":
		fmt.Println(`{"queued":true,"confirmation_required":true}`)
	default:
		fmt.Println(`{"ok":true,"data":{"queued":true}}`)
	}
	return 0
}

func testMailSettings(t *testing.T, mode string) string {
	t.Helper()
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]string{"from": "sender@agent.qq.com", "to": "owner@example.test", "cli": exe, "workspace": "test-monitor"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "startup-mail.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SESSIONHUB_MAIL_CONFIG", path)
	t.Setenv("SESSIONHUB_TOKEN", "test-proxy-only")
	t.Setenv("SESSIONHUB_PROXY_TOKEN", testProxyToken)
	t.Setenv("AGENTLY_WORKSPACE", "unrelated-default")
	t.Setenv("SESSIONHUB_TEST_AGENTLY", dir)
	t.Setenv("SESSIONHUB_TEST_MAIL_MODE", mode)
	return dir
}

func TestStartupMailRequiresExplicitValidSettings(t *testing.T) {
	dir := testMailSettings(t, "")
	t.Setenv("SESSIONHUB_MAIL_CONFIG", "off")
	if m, err := startupmail.Load(); m != nil || err != nil {
		t.Fatal("disabled mail was enabled")
	}
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
	t.Setenv("HOME", dir)
	t.Setenv("SESSIONHUB_MAIL_CONFIG", "")
	if m, err := startupmail.Load(); m != nil || err != nil {
		t.Fatal("absent settings must leave email disabled")
	}
	root, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(root, "sessionhub")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(folder, "startup-mail.json")
	if err := os.Rename(filepath.Join(dir, "startup-mail.json"), path); err != nil {
		t.Fatal(err)
	}
	if m, err := startupmail.Load(); err != nil || m == nil {
		t.Fatal("user settings were ignored")
	}
	for _, cfg := range []string{
		`{"to":"owner@example.test"}`,
		`{"from":"sender@agent.qq.com","to":"first@example.test,second@example.test"}`,
		`{"from":"sender@agent.qq.com","to":"first@example.test\\nsecond@example.test"}`,
		`{"from":"sender@agent.qq.com","to":"owner@example.test","cli":"./local-program"}`,
		`{"from":"sender@agent.qq.com","to":"owner@example.test","cc":"another@example.test"}`,
	} {
		if err := os.WriteFile(path, []byte(cfg), 0600); err != nil {
			t.Fatal(err)
		}
		if m, err := startupmail.Load(); m != nil || err == nil {
			t.Fatalf("invalid settings accepted: %s", cfg)
		}
	}
}

func TestStartupMailChecksIdentityAndActualSubmission(t *testing.T) {
	for _, mode := range []string{"expired", "mismatch", "failure", "confirmation", "missing", "rejected", "pending", "flat", "ok"} {
		t.Run(mode, func(t *testing.T) {
			dir := testMailSettings(t, mode)
			m, err := startupmail.Load()
			if err != nil || m == nil {
				t.Fatalf("load: %v", err)
			}
			err = m.Send(context.Background(), "http://127.0.0.1:1234/", false, "SHM-test-code")
			if (err == nil) != (mode == "ok" || mode == "flat") || (err != nil && (strings.Contains(err.Error(), "private-provider-diagnostic") || strings.Contains(err.Error(), "SHM-"))) {
				t.Fatalf("missing, incorrect or unsafe submission result for %s", mode)
			}
			data, readErr := os.ReadFile(filepath.Join(dir, "deliveries"))
			if mode == "expired" || mode == "mismatch" {
				if !errors.Is(readErr, os.ErrNotExist) {
					t.Fatal("sent mail with an unverified sender")
				}
				return
			}
			if readErr != nil || !strings.Contains(string(data), "http://127.0.0.1:1234/") || !strings.Contains(string(data), "仅限本机") || strings.Count(string(data), "SHM-test-code") != 1 {
				t.Fatal("unexpected notification count, address, login code or scope")
			}
			if !strings.Contains(string(data), "登录页") || strings.Contains(string(data), "网页底部") {
				t.Fatal("email should direct users to the dedicated login page")
			}
			cwd, err := os.ReadFile(filepath.Join(dir, "body-dir"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(string(cwd)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("temporary email left on disk")
			}
		})
	}
}

func TestStartupMailHTTPSAndProxyCredentials(t *testing.T) {
	dir := testMailSettings(t, "https")
	t.Setenv("HUB_TEST_DESKTOP_KEY", "private-desktop")
	t.Setenv("Hub_Test_Laptop_Key", "private-laptop")
	m, err := startupmail.Load()
	if err != nil || m == nil {
		t.Fatalf("load: %v", err)
	}
	const target = "https://192.168.1.10:3220/"
	if err := m.Send(context.Background(), target, true, "SHM-test-code", "HUB_TEST_DESKTOP_KEY", "HUB_TEST_LAPTOP_KEY"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "deliveries"))
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	if strings.Count(body, "\n"+target+"\n") != 1 || strings.Contains(body, "未加密") || strings.Contains(body, "仅限本机") {
		t.Fatal("expected a single usable HTTPS address without local HTTP warnings")
	}
	for _, want := range []string{"登录密钥", "一次性登录码", "SHM-test-code", "10 分钟", "只能使用一次", "1 小时"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing login instructions: %s", want)
		}
	}
}

func TestStartupMailPersistentLogin(t *testing.T) {
	const target = "https://192.168.1.10:3220/"
	const key = "SHK-test-key"
	for _, mode := range []string{"https", "failure", "confirmation", "mismatch"} {
		t.Run(mode, func(t *testing.T) {
			dir := testMailSettings(t, mode)
			t.Setenv("HUB_TEST_DESKTOP_KEY", key)
			m, err := startupmail.Load()
			if err != nil || m == nil {
				t.Fatalf("load: %v", err)
			}
			err = m.SendPersistent(context.Background(), target, true, key, "HUB_TEST_DESKTOP_KEY")
			if (err == nil) != (mode == "https") {
				t.Fatal("unexpected persistent login mail result")
			}
			if err != nil && (strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "private-provider-diagnostic") || strings.Contains(err.Error(), "revoked")) {
				t.Fatal("mail failure leaked details or incorrectly claimed to revoke a persistent key")
			}
			data, err := os.ReadFile(filepath.Join(dir, "deliveries"))
			if mode == "mismatch" {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatal("sent a persistent key with an unverified sender")
				}
				return
			}
			body := string(data)
			if err != nil || strings.Count(body, "\n"+target+"\n") != 1 || strings.Count(body, key) != 1 || strings.Contains(body, "一次性") {
				t.Fatal("expected a single address and persistent login key")
			}
			for _, want := range []string{"长期登录密钥", "可重复", "不会自动过期", "更换", "7 天", "重启", "重新登录", "请勿转发"} {
				if !strings.Contains(body, want) {
					t.Errorf("missing persistent login instructions: %s", want)
				}
			}
		})
	}
}

func TestServeEmailsOnlyAfterBothBinds(t *testing.T) {
	for _, mode := range []string{"ok", "failure"} {
		t.Run(mode, func(t *testing.T) {
			probe, err := net.Listen("tcp", "[::1]:0")
			if err != nil {
				t.Skipf("IPv6 loopback unavailable: %v", err)
			}
			probe.Close()
			dir := testMailSettings(t, mode)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := serve(ctx, nil, serveConfig{listen: "127.0.0.1:0", lanIP: "127.0.0.1"}, io.Discard, nil); err == nil {
				t.Fatal("second bind unexpectedly succeeded")
			}
			if _, err := os.Stat(filepath.Join(dir, "deliveries")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("email sent on failed startup")
			}
			reader, writer := io.Pipe()
			done := make(chan error, 1)
			go func() {
				defer writer.Close()
				done <- serve(ctx, nil, serveConfig{listen: "127.0.0.1:0", lanIP: "::1"}, writer, nil)
			}()
			defer func() {
				cancel()
				reader.Close()
				if err := <-done; err != nil {
					t.Error(err)
				}
			}()
			lines := bufio.NewScanner(reader)
			var base, notice string
			for lines.Scan() {
				line := lines.Text()
				if value, ok := strings.CutPrefix(line, "SessionHub LAN at "); ok {
					base = value
				}
				if strings.Contains(line, "SHM-") || strings.Contains(line, "test-proxy-only") || strings.Contains(line, "private-provider-diagnostic") {
					t.Fatal("sensitive diagnostics")
				}
				if strings.Contains(line, "startup email") {
					notice = line
					break
				}
			}
			if !strings.HasPrefix(base, "http://[::1]:") || strings.HasSuffix(base, ":0") || (mode == "ok" && !strings.Contains(notice, "accepted")) || (mode == "failure" && !strings.Contains(notice, "failed")) {
				t.Fatalf("unexpected address or outcome: %s %s", base, notice)
			}
			data, err := os.ReadFile(filepath.Join(dir, "deliveries"))
			if err != nil || strings.Count(string(data), base+"/") != 1 || !strings.Contains(string(data), "10 分钟") {
				t.Fatal("expected one email with actual LAN address and expiry")
			}
			code := regexp.MustCompile(`SHM-[A-Za-z0-9_-]{24}`).FindString(string(data))
			if code == "" {
				t.Fatal("missing single-use code")
			}
			client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 2 * time.Second}
			first := http.StatusOK
			if mode == "failure" {
				first = http.StatusUnauthorized
			}
			for _, want := range []int{first, 401} {
				req, err := http.NewRequestWithContext(ctx, "POST", base+"/api/v1/mail-login", nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+code)
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != want {
					t.Fatalf("login got HTTP %d, want %d", resp.StatusCode, want)
				}
			}
		})
	}
}
