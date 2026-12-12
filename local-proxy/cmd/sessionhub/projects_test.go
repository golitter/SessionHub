package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func isolateProjectConfig(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	for _, key := range []string{"XDG_CONFIG_HOME", "HOME", "USERPROFILE", "APPDATA"} {
		t.Setenv(key, base)
	}
	root, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "sessionhub")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "projects.json")
}

func TestProjectFileResolvesDirectoriesInOrder(t *testing.T) {
	file := isolateProjectConfig(t)
	first := t.TempDir()
	second := filepath.Join(filepath.Dir(file), "第二 个")
	if err := os.Mkdir(second, 0700); err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(map[string][]string{"projects": {first, "./第二 个"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, content, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", file} {
		got, err := loadProjects("dsh", path, nil)
		if err != nil || len(got) != 2 || got[0].Name != filepath.Base(first) || got[1].Name != "第二 个" || got[1].Agent != "dsh" {
			t.Errorf("configured directories from %q: %v, %v", path, got, err)
		}
	}
	got, err := loadProjects("codex", "", []string{second})
	if err != nil || len(got) != 1 || got[0].Name != "第二 个" {
		t.Errorf("-project should replace the default list: %v, %v", got, err)
	}
}

func TestServeProjectConfigPrecedesHostStartup(t *testing.T) {
	file := isolateProjectConfig(t)
	missing := filepath.Join(t.TempDir(), "missing.exe")
	check := func(valid bool, args ...string) {
		t.Helper()
		base := []string{"serve", "-agent", "dsh", "-dsh", missing}
		err := run(context.Background(), append(base, args...), io.Discard, io.Discard)
		var lookup *exec.Error
		if valid {
			if !errors.As(err, &lookup) || lookup.Name != missing {
				t.Errorf("valid %q should reach DSH startup, got %v", args, err)
			}
		} else if err == nil || errors.As(err, &lookup) || !strings.Contains(err.Error(), "project") || strings.Contains(err.Error(), "not defined") {
			t.Errorf("expected project configuration error before host startup for %q, got %v", args, err)
		}
	}
	check(true) // No default file.
	reserved := filepath.Join(os.Getenv("HOME"), ".sessionhub", "codex")
	if err := os.MkdirAll(reserved, 0700); err != nil {
		t.Fatal(err)
	}
	check(false, "-project", reserved)
	check(false, "-projects", file)
	check(false, "-projects=")
	for _, content := range []string{
		"", "null", "{}", `{"projects":null}`, `{"projects":[null]}`, `{"projects":[" "]}`,
		`{"projects":["."]} {}`, `{"directories":["."]}`, `{"projects":[],"extra":1}`,
		`{"projects":[],"projects":["."]}`, `{"projects":["missing"]}`,
		`{"projects":[".","./"]}`, `{"projects":["projects.json"]}`,
	} {
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		check(false)
		check(false, "-projects", file)
	}
	other := filepath.Join(t.TempDir(), "custom.json")
	if err := os.WriteFile(other, []byte(`{"projects":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	// An explicit source completely replaces the broken default.
	check(true, "-project", ".")
	check(true, "-projects", other)
	check(false, "-projects", other, "-project", ".")
	check(false, "-projects", other, "-projects", other)
}
