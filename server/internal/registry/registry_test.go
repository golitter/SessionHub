package registry_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"sessionhub/server/internal/registry"
)

const (
	codex        = `{"proxyId":"desk","name":"Office","agent":"codex","tokenEnv":"HUB_TEST_CODEX"}`
	dsh          = `{"proxyId":"desk","name":"Office","agent":"dsh","tokenEnv":"HUB_TEST_DSH"}`
	other        = `{"proxyId":"box","name":"Home","agent":"codex","tokenEnv":"HUB_TEST_OTHER"}`
	codexToken   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	dshToken     = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	otherToken   = "cccccccccccccccccccccccccccccccc"
	browserToken = "dddddddddddddddddddddddddddddddd"
)

func env(t *testing.T) {
	t.Setenv("HUB_TEST_CODEX", codexToken)
	t.Setenv("HUB_TEST_DSH", dshToken)
	t.Setenv("HUB_TEST_OTHER", otherToken)
}

func config(entries ...string) string {
	return `{"proxies":[` + strings.Join(entries, ",") + `]}`
}

func writeConfig(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "proxies.json")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func open(t *testing.T, path string, entries ...string) *registry.Registry {
	t.Helper()
	r, err := registry.Open(writeConfig(t, config(entries...)), path, browserToken)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r
}

func TestRegistrationRequiresSpecificProxyAndAgent(t *testing.T) {
	env(t)
	db := filepath.Join(t.TempDir(), "registry.db")
	r := open(t, db, other, dsh, codex)
	want := []registry.Proxy{
		{ID: "box", Agent: "codex", Name: "Home"},
		{ID: "desk", Agent: "dsh", Name: "Office"},
		{ID: "desk", Agent: "codex", Name: "Office"},
	}
	if got := r.List(); !slices.Equal(got, want) {
		t.Fatalf("registry order or metadata: %+v", got)
	}
	if !r.Authorized("desk", "codex", "Bearer "+codexToken) || !r.Authorized("desk", "dsh", "Bearer "+dshToken) ||
		r.Authorized("desk", "codex", "Bearer "+dshToken) || r.Authorized("box", "codex", "Bearer "+codexToken) ||
		r.Authorized("desk", "codex", codexToken) || r.Authorized("desk", "codex", "Bearer "+browserToken) ||
		r.Authorized("missing", "codex", "Bearer "+codexToken) {
		t.Fatal("token accepted for the wrong route or rejected for its own route")
	}
	if err := r.Connected("missing", "codex"); err == nil {
		t.Fatal("unconfigured proxy recorded")
	}
	if err := r.Connected("desk", "dsh"); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	public, err := json.Marshal(r.List())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{codexToken, dshToken, otherToken, browserToken, "HUB_TEST_DSH"} {
		if bytes.Contains(public, []byte(secret)) || bytes.Contains(raw, []byte(secret)) {
			t.Error("registration secret was exposed")
		}
	}
}

func TestReconfigurePreservesOnlyCurrentConnectionTimes(t *testing.T) {
	env(t)
	db := filepath.Join(t.TempDir(), "registry.db")
	r := open(t, db, codex, dsh, other)
	started := time.Now().Unix()
	for _, agent := range []string{"codex", "dsh"} {
		if err := r.Connected("desk", agent); err != nil {
			t.Fatal(err)
		}
	}
	current := r.List()
	if current[0].LastConnectedAt < started || current[0].LastConnectedAt > time.Now().Unix() || current[2].LastConnectedAt != 0 {
		t.Fatalf("connection times: %+v", current)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HUB_TEST_CODEX", strings.Repeat("e", 32))
	r = open(t, db, strings.Replace(codex, "Office", "New office", 1))
	if got := r.List(); len(got) != 1 || got[0].LastConnectedAt != current[0].LastConnectedAt || got[0].Name != "New office" {
		t.Fatalf("incorrect restart state: %+v", got)
	}
	if r.Authorized("desk", "codex", "Bearer "+codexToken) || r.Authorized("desk", "dsh", "Bearer "+dshToken) ||
		!r.Authorized("desk", "codex", "Bearer "+strings.Repeat("e", 32)) {
		t.Fatal("credentials were not refreshed on restart")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r = open(t, db)
	if got := r.List(); got == nil || len(got) != 0 {
		t.Fatalf("expected empty array: %#v", got)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	for _, p := range open(t, db, codex, dsh).List() {
		if p.LastConnectedAt != 0 {
			t.Fatalf("removed proxy kept connection timestamp: %+v", p)
		}
	}
}

func TestConfigRejectsAmbiguousRegistrations(t *testing.T) {
	env(t)
	for name, data := range map[string]string{
		"missing":           `{}`,
		"null":              `{"proxies":null}`,
		"extra":             config(codex) + `{}`,
		"unknown":           `{"secret":"` + codexToken + `","proxies":[]}`,
		"unknown entry":     config(strings.Replace(codex, `"agent"`, `"secret":"`+codexToken+`","agent"`, 1)),
		"repeated root":     `{"proxies":[],"proxies":[]}`,
		"repeated id":       config(strings.Replace(codex, `"proxyId"`, `"proxyId":"box","proxyId"`, 1)),
		"duplicate pair":    config(codex, strings.Replace(codex, "HUB_TEST_CODEX", "HUB_TEST_OTHER", 1)),
		"inconsistent name": config(codex, strings.Replace(dsh, "Office", "Elsewhere", 1)),
		"reused name":       config(codex, strings.Replace(other, "Home", "Office", 1)),
		"empty name":        config(strings.Replace(codex, "Office", " ", 1)),
		"invalid id":        config(strings.Replace(codex, "desk", "a/b", 1)),
		"invalid agent":     config(strings.Replace(codex, "codex", "other", 1)),
		"invalid env":       config(strings.Replace(codex, "HUB_TEST_CODEX", "invalid name", 1)),
	} {
		t.Run(name, func(t *testing.T) {
			r, err := registry.Open(writeConfig(t, data), ":memory:", browserToken)
			if err == nil {
				r.Close()
				t.Fatal("accepted invalid configuration")
			}
			if strings.Contains(err.Error(), codexToken) {
				t.Fatal("reported secret in validation error")
			}
		})
	}
}

func TestConfigTokenConstraints(t *testing.T) {
	env(t)
	for name, token := range map[string]string{
		"missing": "", "short": strings.Repeat("x", 31),
		"space": codexToken + " ", "control": codexToken + "\n",
		"browser": browserToken, "same value": dshToken,
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HUB_TEST_CODEX", token)
			r, err := registry.Open(writeConfig(t, config(codex, dsh)), ":memory:", browserToken)
			if err == nil {
				r.Close()
				t.Fatal("accepted invalid credential")
			}
			if token != "" && strings.Contains(err.Error(), token) {
				t.Fatal("reported secret in credential error")
			}
		})
	}
}

func TestConfigSize(t *testing.T) {
	var entries []string
	for i := 0; i < 65; i++ {
		name := fmt.Sprintf("HUB_TEST_%d", i)
		t.Setenv(name, fmt.Sprintf("%032d", i))
		entries = append(entries, fmt.Sprintf(`{"proxyId":"n%d","name":"box%d","agent":"codex","tokenEnv":"%s"}`, i, i, name))
	}
	open(t, ":memory:", entries[:64]...)
	if r, err := registry.Open(writeConfig(t, config(entries...)), ":memory:", browserToken); err == nil {
		r.Close()
		t.Fatal("accepted 65 registrations")
	}
}

func TestConcurrentSnapshots(t *testing.T) {
	env(t)
	r := open(t, ":memory:", codex, dsh)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := r.Connected("desk", "codex"); err != nil {
				t.Error(err)
			}
			snapshot := r.List()
			if snapshot[0].ID != "desk" || snapshot[0].LastConnectedAt == 0 || snapshot[1].LastConnectedAt != 0 {
				t.Error("incorrect connection snapshot")
			}
			snapshot[0].ID = "changed"
		}()
	}
	wg.Wait()
	if r.List()[0].ID != "desk" {
		t.Fatal("caller modified registry through snapshot")
	}
}
