package startupmail

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStartupMailRejectsAmbiguousSettings(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cli, err := json.Marshal(exe)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "startup-mail.json")
	t.Setenv("SESSIONHUB_MAIL_CONFIG", path)
	const base = `{"from":"sender@example.test","to":"owner@example.test","cli":`
	for _, tc := range []struct {
		name, extra string
	}{
		{"valid", ""},
		{"duplicate recipient", `,"to":"other@example.test"`},
		{"case variant", `,"To":"other@example.test"`},
		{"duplicate sender", `,"from":"different@example.test"`},
		{"invalid field value", `,"workspace":null`},
		{"oversize", strings.Repeat(" ", 65536)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(base+string(cli)+tc.extra+"}"), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load()
			if tc.name == "valid" {
				if err != nil || cfg == nil || cfg.To != "owner@example.test" {
					t.Fatal("valid settings rejected")
				}
			} else if err == nil || cfg != nil || strings.Contains(err.Error(), "@example.test") {
				t.Fatal("invalid settings must be rejected without disclosing the address")
			}
		})
	}
}
