package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"sessionhub/local-proxy/internal/httpapi"
	"sessionhub/local-proxy/internal/session"
)

// Agently Mail owns the OAuth credentials. Only read user-level settings,
// never a config supplied by the project being viewed.
type startupMail struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Workspace string `json:"workspace"`
	CLI       string `json:"cli"`
}

func loadStartupMail() (*startupMail, error) {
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
	data, err := os.ReadFile(path)
	if !explicit && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("cannot read startup-mail.json")
	}
	var m startupMail
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&m) != nil || dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid startup-mail.json")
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

func (m *startupMail) run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, m.CLI, args...)
	cmd.Dir = dir
	cmd.Env = session.AgentEnvironment(cmd.Environ())
	if m.Workspace != "" {
		cmd.Env = append(cmd.Env, "AGENTLY_WORKSPACE="+m.Workspace)
	}
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 2 * time.Second
	return cmd.Output()
}

func (m *startupMail) verifySender(ctx context.Context, dir string) error {
	out, err := m.run(ctx, dir, "+me")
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

// The message is passed via a private file so its login code never appears
// in command-line arguments. Never log CLI output or retry an uncertain send.
func (m *startupMail) send(ctx context.Context, address string, lan bool, code string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "sessionhub-mail-*")
	if err != nil {
		return errors.New("cannot create temporary mail directory")
	}
	defer os.RemoveAll(dir)
	if err := m.verifySender(ctx, dir); err != nil {
		return err
	}
	scope := "仅限本机访问。"
	if lan {
		scope = "仅在可信局域网内打开。HTTP 连接未加密。"
	}
	body := fmt.Sprintf("SessionHub 已启动。%s\n\nhttp://%s/\n\n一次性登录码\n%s\n\n请打开上方网址，在登录页粘贴登录码并连接。登录码自启动起 %d 分钟内有效，只能使用一次。登录后可使用 1 小时，请勿转发。", scope, address, code, int(httpapi.MailCodeLifetime/time.Minute))
	if err := os.WriteFile(filepath.Join(dir, "body.txt"), []byte(body), 0600); err != nil {
		return errors.New("cannot prepare startup email")
	}
	out, err := m.run(ctx, dir, "message", "+send", "--to", m.To, "--subject", "SessionHub 启动通知", "--body-file", "./body.txt", "--body-format", "plain", "--confirmed")
	if err != nil || !mailQueued(out) {
		return errors.New("Agently did not confirm submission, login code revoked")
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
