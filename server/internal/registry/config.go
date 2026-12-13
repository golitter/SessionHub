package registry

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"sessionhub/internal/bridge"
)

var envName = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]*$")

// Parse exactly one proxies array. Neither a repeated field nor a second
// array may silently replace an operator's choice of identity or credential.
func (r *Registry) configure(path string, browserKeys []string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	take := func(want any) bool {
		token, err := dec.Token()
		return err == nil && token == want
	}
	malformed := errors.New(`expected {"proxies":[{"proxyId":"...","name":"...","agent":"...","tokenEnv":"..."}, ...]}`)
	if !take(json.Delim('{')) || !take("proxies") || !take(json.Delim('[')) {
		return malformed
	}
	for dec.More() {
		if len(r.proxies) >= 64 {
			return errors.New("at most 64 proxy registrations are supported")
		}
		if !take(json.Delim('{')) {
			return malformed
		}
		var p Proxy
		var env string
		fields := map[string]*string{"proxyId": &p.ID, "name": &p.Name, "agent": &p.Agent, "tokenEnv": &env}
		for dec.More() {
			name, err := dec.Token()
			field, ok := name.(string)
			if err != nil || !ok || fields[field] == nil || dec.Decode(fields[field]) != nil {
				return malformed
			}
			delete(fields, field)
		}
		if len(fields) != 0 || !take(json.Delim('}')) {
			return malformed
		}
		if err := r.add(p, env, browserKeys); err != nil {
			return fmt.Errorf("proxies[%d]: %w", len(r.proxies), err)
		}
	}
	if !take(json.Delim(']')) || !take(json.Delim('}')) || dec.Decode(new(any)) != io.EOF {
		return malformed
	}
	return nil
}

func (r *Registry) add(p Proxy, env string, browserKeys []string) error {
	if !bridge.ValidID(p.ID) || p.Agent != "codex" && p.Agent != "dsh" {
		return errors.New("invalid proxyId or agent")
	}
	if p.Name == "" || strings.TrimSpace(p.Name) != p.Name || strings.IndexFunc(p.Name, unicode.IsControl) >= 0 {
		return errors.New("invalid proxy name")
	}
	k := key{p.ID, p.Agent}
	if _, exists := r.entries[k]; exists {
		return errors.New("duplicate proxyId and agent")
	}
	if !envName.MatchString(env) {
		return errors.New("invalid tokenEnv")
	}
	token := os.Getenv(env)
	if !bridge.ValidToken(token) || slices.Contains(browserKeys, token) {
		return errors.New("tokenEnv must supply an independent token of at least 32 visible ASCII characters")
	}
	digest := sha256.Sum256([]byte("Bearer " + token))
	for existing, entry := range r.entries {
		sameID := existing.id == p.ID
		sameName := r.proxies[entry.index].Name == p.Name
		if sameID != sameName {
			return errors.New("each proxyId must have one distinct name")
		}
		if entry.digest == digest {
			return errors.New("each proxy registration must have a distinct token")
		}
	}
	r.entries[k] = registration{index: len(r.proxies), digest: digest, tokenEnv: env}
	r.proxies = append(r.proxies, p)
	return nil
}
