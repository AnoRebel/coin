package api

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

// minCredentialLength is the shortest accepted API key or workspace
// principal.
const minCredentialLength = 8

// weakCredentials are common defaults and placeholders. Matching is
// case-insensitive after trimming.
var weakCredentials = map[string]bool{
	"admin": true, "administrator": true, "password": true, "passwd": true,
	"secret": true, "changeme": true, "change-me": true, "default": true,
	"devnet": true, "demo": true, "arne": true, "token": true, "apikey": true,
	"api-key": true, "letmein": true, "root": true, "guest": true,
	"user": true, "12345678": true,
}

var weakPrefixes = []string{
	"password", "passwd", "secret", "changeme", "change-me", "admin",
	"administrator", "letmein", "test123", "default",
}

// Validate rejects insecure startup configurations: wildcard or non-origin
// CORS entries, default or short credentials, and malformed scopes. Call it
// before New when serving from a deployment command.
func (c Config) Validate() error {
	for _, origin := range c.AllowedOrigins {
		if err := validateOrigin(origin); err != nil {
			return fmt.Errorf("allow-origin: %w", err)
		}
	}
	for key, scopes := range c.APIKeys {
		if err := validateCredential(key); err != nil {
			return fmt.Errorf("api key: %w", err)
		}
		if err := validateScopes(scopes); err != nil {
			return fmt.Errorf("api key scopes: %w", err)
		}
	}
	if c.Workspace != nil {
		for _, key := range c.Workspace.Principals() {
			if err := validateCredential(key); err != nil {
				return fmt.Errorf("workspace principal: %w", err)
			}
		}
	}
	return nil
}

// validateCredential checks a secret without echoing it in the error.
func validateCredential(key string) error {
	if len(key) < minCredentialLength || len(key) > 256 || !utf8.ValidString(key) {
		return errors.New("credential must be 8-256 bytes of valid UTF-8")
	}
	for _, r := range key {
		if r <= 0x20 || r == 0x7f {
			return errors.New("credential must not contain whitespace or control characters")
		}
	}
	normalized := strings.ToLower(key)
	if weakCredentials[normalized] {
		return errors.New("default or placeholder credential rejected")
	}
	for _, prefix := range weakPrefixes {
		if strings.HasPrefix(normalized, prefix) {
			return errors.New("default or placeholder credential rejected")
		}
	}
	return nil
}

func validateScopes(scopes []string) error {
	if len(scopes) == 0 {
		return errors.New("at least one scope is required")
	}
	seen := map[string]bool{}
	for _, scope := range scopes {
		switch scope {
		case "read", "write", "admin":
		default:
			return fmt.Errorf("unknown scope %q", scope)
		}
		if seen[scope] {
			return fmt.Errorf("duplicate scope %q", scope)
		}
		seen[scope] = true
	}
	return nil
}

// validateOrigin requires an exact http(s) origin. Wildcards cannot be
// combined with credential-bearing requests, and plaintext is limited to
// loopback development.
func validateOrigin(origin string) error {
	if origin == "" || strings.Contains(origin, "*") {
		return errors.New("must be an exact origin, not a wildcard")
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Opaque != "" || parsed.Host == "" || parsed.User != nil ||
		parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("must be scheme://host[:port] without a path or user info")
	}
	switch parsed.Scheme {
	case "https":
		return nil
	case "http":
		if !isLoopbackHost(parsed.Hostname()) {
			return errors.New("plaintext HTTP is only allowed for loopback origins")
		}
		return nil
	default:
		return errors.New("scheme must be http or https")
	}
}

func isLoopbackHost(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}
