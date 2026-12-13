// Package startupmail sends a SessionHub startup address and login credential via Agently Mail.
package startupmail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"sessionhub/local-proxy/internal/httpapi"
	"sessionhub/local-proxy/internal/session"
)

// Config identifies the sender, recipient, and local Agently Mail installation.
// Agently Mail owns the OAuth credentials.
type Config struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Workspace string `json:"workspace"`
	CLI       string `json:"cli"`
}

// Load reads only user-level settings, never a config supplied by the project
// being viewed. A nil Config with no error means startup email is disabled.
func Load() (*Config, error) {
	path := os.Getenv("SESSIONHUB_MAIL_CONFIG")
	if path == "off" {
		return nil, nil
	}
	explicit := path != ""
	if !explicit {
		root, err := os.UserConfigDir()
		if err != nil {
			return nil, nil
		}
		path = filepath.Join(root, "sessionhub", "startup-mail.json")
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("SESSIONHUB_MAIL_CONFIG must be an absolute file path or off")
	}
	info, err := os.Stat(path)
	if !explicit && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	// A mistaken FIFO path must not block HTTP startup waiting for a writer.
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("startup-mail.json must be a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot read startup-mail.json")
	}
	defer f.Close()
	var m Config
	if err := m.decode(f); err != nil {
		return nil, err
	}
	for _, value := range []string{m.To, m.From} {
		addr, err := mail.ParseAddress(value)
		if err != nil || addr.Address != value || addr.Name != "" || strings.HasPrefix(value, "-") {
			return nil, errors.New("configure one sender and one recipient address")
		}
	}
	if m.CLI != "" && !filepath.IsAbs(m.CLI) {
		return nil, errors.New("cli must be an absolute path to agently-cli")
	}
	if m.Workspace == "." || m.Workspace == ".." || strings.ContainsAny(m.Workspace, "/\\ \t\r\n") {
		return nil, errors.New("invalid Agently workspace name")
	}
	if m.CLI == "" {
		m.CLI = "agently-cli"
	}
	m.CLI, err = exec.LookPath(m.CLI)
	if err != nil {
		return nil, errors.New("cannot find agently-cli, check the cli path in startup-mail.json")
	}
	return &m, nil
}

// Decoding directly into a struct lets later fields silently replace a
// recipient, even when the two spellings differ only in case.
func (m *Config) decode(r io.Reader) error {
	const maxSize = 64 << 10
	input := &io.LimitedReader{R: r, N: maxSize + 1}
	dec := json.NewDecoder(input)
	invalid := errors.New("invalid startup-mail.json: use a single object with unique lowercase string fields, up to 64 KiB")
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return invalid
	}
	fields := map[string]*string{"from": &m.From, "to": &m.To, "workspace": &m.Workspace, "cli": &m.CLI}
	for dec.More() {
		name, err := dec.Token()
		key, ok := name.(string)
		if err != nil || !ok || fields[key] == nil {
			return invalid
		}
		value, err := dec.Token()
		s, ok := value.(string)
		if err != nil || !ok {
			return invalid
		}
		*fields[key] = s
		delete(fields, key)
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return invalid
	}
	if _, err := dec.Token(); err != io.EOF || input.N == 0 {
		return invalid
	}
	return nil
}

func (m *Config) run(ctx context.Context, dir string, excludeEnv []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, m.CLI, args...)
	cmd.Dir = dir
	cmd.Env = session.AgentEnvironment(cmd.Environ())
	cmd.Env = slices.DeleteFunc(cmd.Env, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.ContainsFunc(excludeEnv, func(key string) bool { return strings.EqualFold(name, key) })
	})
	if m.Workspace != "" {
		cmd.Env = append(cmd.Env, "AGENTLY_WORKSPACE="+m.Workspace)
	}
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 2 * time.Second
	return cmd.Output()
}

func (m *Config) verifySender(ctx context.Context, dir string, excludeEnv []string) error {
	out, err := m.run(ctx, dir, excludeEnv, "+me")
	var profile struct {
		OK   bool `json:"ok"`
		Data struct {
			Aliases []struct {
				Email   string `json:"email"`
				Primary bool   `json:"is_primary"`
			} `json:"aliases"`
		} `json:"data"`
	}
	if err != nil || json.Unmarshal(out, &profile) != nil || !profile.OK {
		return errors.New("cannot verify the Agently account, check agently-cli +me in the configured workspace")
	}
	for _, alias := range profile.Data.Aliases {
		if alias.Primary && strings.EqualFold(alias.Email, m.From) {
			return nil
		}
	}
	return errors.New("Agently primary sender does not match startup-mail.json")
}

// Send submits one notification with the full browser URL and a single-use
// code in a private file. Pass proxy token variable names in excludeEnv to
// keep them out of both CLI invocations. Never retry an uncertain send.
func (m *Config) Send(ctx context.Context, url string, lan bool, code string, excludeEnv ...string) error {
	content := fmt.Sprintf(`登录密钥（一次性登录码）
%s

请打开上方网址，在登录页粘贴登录码并连接。登录码自启动起 %d 分钟内有效，只能使用一次。登录后可使用 1 小时，请勿转发。`, code, int(httpapi.MailCodeLifetime/time.Minute))
	return m.submit(ctx, url, lan, content, excludeEnv)
}

// SendPersistent sends the reusable web login key. A failed or uncertain
// submission does not revoke this key.
func (m *Config) SendPersistent(ctx context.Context, url string, lan bool, key string, excludeEnv ...string) error {
	content := fmt.Sprintf(`长期登录密钥
%s

请打开上方网址，在登录页粘贴密钥并连接。密钥可重复使用，不会自动过期，更换后旧密钥失效。
每次网页登录状态最长保留 7 天。服务重启后，请使用该密钥重新登录。
请妥善保管密钥，请勿转发此邮件。`, key)
	return m.submit(ctx, url, lan, content, excludeEnv)
}

func (m *Config) submit(ctx context.Context, url string, lan bool, content string, excludeEnv []string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "sessionhub-mail-*")
	if err != nil {
		return errors.New("cannot create temporary mail directory")
	}
	defer os.RemoveAll(dir)
	if err := m.verifySender(ctx, dir, excludeEnv); err != nil {
		return err
	}
	scope := "仅限本机访问。"
	if lan {
		scope = "请通过可信网络访问。"
		if strings.HasPrefix(url, "http://") {
			scope = "仅在可信局域网内打开。HTTP 连接未加密。"
		}
	}
	body := fmt.Sprintf(`SessionHub 已启动。%s

访问地址
%s

%s`, scope, url, content)
	if err := os.WriteFile(filepath.Join(dir, "body.txt"), []byte(body), 0600); err != nil {
		return errors.New("cannot prepare startup email")
	}
	out, err := m.run(ctx, dir, excludeEnv, "message", "+send", "--to", m.To, "--subject", "SessionHub 启动通知", "--body-file", "./body.txt", "--body-format", "plain", "--confirmed")
	if err != nil || !mailQueued(out) {
		return errors.New("Agently did not confirm submission")
	}
	return nil
}

// The CLI describes a flat success result and may wrap it in {ok, data}.
// A pending confirmation also exits successfully but is not a queue receipt.
func mailQueued(out []byte) bool {
	type result struct {
		Queued               bool `json:"queued"`
		ConfirmationRequired bool `json:"confirmation_required"`
	}
	var receipt struct {
		result
		OK   *bool   `json:"ok"`
		Data *result `json:"data"`
	}
	if json.Unmarshal(out, &receipt) != nil || receipt.ConfirmationRequired || (receipt.OK != nil && !*receipt.OK) {
		return false
	}
	if receipt.Data != nil {
		return receipt.OK != nil && receipt.Data.Queued && !receipt.Data.ConfirmationRequired
	}
	return receipt.Queued
}
