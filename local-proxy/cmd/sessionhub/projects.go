package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"sessionhub/local-proxy/internal/httpapi"
)

// Each source replaces the default list. Never discover configuration in
// the working directory or combine it with explicitly allowed directories.
func loadProjects(agent, path string, dirs []string) ([]httpapi.Project, error) {
	if len(dirs) != 0 {
		if path != "" {
			return nil, errors.New("choose either -projects FILE or -project DIR")
		}
		return httpapi.ConfigureProjects(agent, dirs)
	}
	explicit := path != ""
	if !explicit {
		root, err := os.UserConfigDir()
		if err != nil || !filepath.IsAbs(root) {
			return nil, nil
		}
		path = filepath.Join(root, "sessionhub", "projects.json")
	}
	file, err := os.Open(path)
	if !explicit && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read projects: %w", err)
	}
	defer file.Close()

	// Accept exactly one "projects" key. Decoding into a struct would
	// silently replace an earlier list if the key were repeated.
	dec := json.NewDecoder(file)
	take := func(want any) bool {
		token, err := dec.Token()
		return err == nil && token == want
	}
	if !take(json.Delim('{')) || !take("projects") || dec.Decode(&dirs) != nil || dirs == nil ||
		!take(json.Delim('}')) || dec.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("invalid project configuration %q: expected {\"projects\":[\"DIR\", ...]}", path)
	}
	for i, dir := range dirs {
		// Do not turn a blank or null entry into the configuration directory.
		if strings.TrimSpace(dir) != "" && !filepath.IsAbs(dir) {
			dirs[i] = filepath.Join(filepath.Dir(path), dir)
		}
	}
	projects, err := httpapi.ConfigureProjects(agent, dirs)
	if err != nil {
		return nil, fmt.Errorf("project configuration %q: %w", path, err)
	}
	return projects, nil
}
