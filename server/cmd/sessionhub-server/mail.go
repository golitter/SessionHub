package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	localproxy "sessionhub/local-proxy"
	"sessionhub/local-proxy/startupmail"
)

var mailKeyPattern = regexp.MustCompile(`^SHK-[0-9a-f]{64}$`)

// Never generate or replace a configured key on startup. A missing or
// malformed file must not silently change how existing users log in.
func readMailKey(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("-mail-key-file requires an absolute path")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("-mail-key-file requires an existing regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", errors.New("cannot open -mail-key-file")
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) || (runtime.GOOS != "windows" && current.Mode().Perm()&0077 != 0) {
		return "", errors.New("-mail-key-file must be private to its owner (use chmod 600 on Unix)")
	}
	// 68 bytes plus optional CRLF and one byte to detect excess content.
	data, err := io.ReadAll(io.LimitReader(f, 71))
	key := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if err != nil || !mailKeyPattern.MatchString(key) {
		return "", errors.New("expected SHK- and 64 lowercase hex digits in -mail-key-file")
	}
	return key, nil
}

// A configured key is independent of delivery. Only a one-time code needs
// successful submission to remain valid.
func prepareMail(addr *net.TCPAddr, address string, excludeEnv []string, key string, notify bool) (*localproxy.MailLogin, func(context.Context) error, error) {
	login := localproxy.NewPersistentMailLogin(key)
	if !notify {
		return login, nil, nil
	}
	if addr.IP.IsUnspecified() {
		return login, nil, errors.New("use a specific -listen IP for startup mail")
	}
	mailer, err := startupmail.Load()
	if err != nil {
		return login, nil, err
	}
	if mailer == nil {
		return login, nil, errors.New("startup mail disabled or not configured")
	}
	if login.Persistent() {
		return login, func(ctx context.Context) error {
			return mailer.SendPersistent(ctx, address, !addr.IP.IsLoopback(), key, excludeEnv...)
		}, nil
	}
	login, code, err := localproxy.NewMailLogin()
	if err != nil {
		return nil, nil, err
	}
	return login, func(ctx context.Context) error {
		return mailer.Send(ctx, address, !addr.IP.IsLoopback(), code, excludeEnv...)
	}, nil
}
