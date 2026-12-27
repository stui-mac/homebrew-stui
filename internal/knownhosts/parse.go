// Package knownhosts implements parsing, querying and surgical editing of
// OpenSSH known_hosts files.
//
// The goal is for stui to understand known_hosts itself (status badges,
// accept/changed dialogs, entry management) instead of delegating all
// host-key handling blindly to the OpenSSH binary, while still letting
// OpenSSH do the enforcing (advisory mode by default).
package knownhosts

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Entry is a single host-key record parsed from a known_hosts file.
type Entry struct {
	// Host is the host pattern as written in the file (a single pattern from
	// a comma-separated field): "host", "host:port", "[host]:port",
	// "?wildcard", "*", an CIDR block, or the hashed "|1|salt|hash" form.
	Host string
	// Port is the port extracted from the pattern (0 = default 22 / any port).
	Port int
	// KeyType is the OpenSSH key algorithm name ("ssh-ed25519", ...).
	KeyType string
	// Key is the decoded public key blob.
	Key []byte
	// Fingerprint is the SHA256:... display fingerprint of Key.
	Fingerprint string
	// File is the known_hosts file the entry was parsed from.
	File string
	// Line is the 1-based starting line of the record (for file:line display
	// and surgical deletes).
	Line int
	// EndLine is the 1-based last line of the record (== Line for single-line
	// entries; continuation keys span multiple physical lines).
	EndLine int
	// Hashed reports whether the host field is in hashed "|1|..." form.
	Hashed bool
	// IsCA reports whether the entry carries the @cert-authority marker.
	IsCA bool
	// Revoked reports whether the entry carries the @revoked marker.
	Revoked bool
	// Ignored reports whether the entry carries the @ignore marker.
	Ignored bool
}

// DeprecatedKeyTypes reports whether the entry uses a key type OpenSSH
// considers deprecated (DSA / ssh-rsa with SHA-1).
func (e Entry) Deprecated() bool {
	switch e.KeyType {
	case "ssh-dss", "ssh-rsa":
		return true
	}
	return false
}

// HostField returns the host field in the form OpenSSH matches: for hashed
// entries the raw "|1|..." field, otherwise the pattern.
func (e Entry) HostField() string { return e.Host }

// ParseFile parses a single known_hosts file. Malformed lines are skipped
// (with a log warning), never fatal: a broken line must not break the whole
// file for the user.
func ParseFile(path string) ([]Entry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseFileFrom(f, path)
}

// ParseFileFrom parses known_hosts records from an open reader, attributing
// entries to the given file path.
func ParseFileFrom(r interface{ Read([]byte) (int, error) }, path string) ([]Entry, error) {
	var entries []Entry

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024) // long RSA blobs

	lineNo := 0
	for scanner.Scan() {
		lineNo++
		raw := scanner.Text()

		// Join backslash-continued lines (long base64 blobs).
		continued := raw
		startLine := lineNo
		for strings.HasSuffix(strings.TrimRight(continued, " \t\r"), "\\") {
			continued = strings.TrimRight(continued, " \t\r")
			continued = strings.TrimSuffix(strings.TrimRight(continued, " \t\r"), "\\")
			if !scanner.Scan() {
				break
			}
			lineNo++
			continued += strings.TrimSpace(scanner.Text())
		}

		entry, ok := parseRecord(continued, path, startLine, lineNo)
		if !ok {
			continue
		}
		entries = append(entries, entry...)
	}
	if err := scanner.Err(); err != nil {
		return entries, fmt.Errorf("error reading %q: %w", path, err)
	}
	return entries, nil
}

// parseRecord parses one (possibly continued) known_hosts record into one
// entry per host pattern. ok=false for comments, blanks and malformed lines.
func parseRecord(line, path string, startLine, endLine int) ([]Entry, bool) {
	trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimRight(line, "\r"), ""))
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return nil, false
	}

	var markers []string
	rest := trimmed
	for {
		marker, remainder, ok := cutMarker(rest)
		if !ok {
			break
		}
		markers = append(markers, marker)
		rest = remainder
	}

	fields := strings.Fields(rest)
	if len(fields) < 3 {
		log.Printf("[knownhosts] Skipping malformed line %d in %s", startLine, path)
		return nil, false
	}

	hostsField := unquote(fields[0])
	keyType := fields[1]
	blob, err := base64.StdEncoding.DecodeString(fields[2])
	if err != nil {
		log.Printf("[knownhosts] Skipping line %d in %s: invalid base64 key blob", startLine, path)
		return nil, false
	}

	isCA := containsMarker(markers, "@cert-authority")
	revoked := containsMarker(markers, "@revoked")
	ignored := containsMarker(markers, "@ignore")

	fingerprint := ""
	if pub, perr := ssh.ParsePublicKey(blob); perr == nil {
		fingerprint = ssh.FingerprintSHA256(pub)
	}

	hashed := strings.HasPrefix(hostsField, "|1|")
	if hashed {
		host, port := splitPort(hostsField)
		return []Entry{{
			Host:        host,
			Port:        port,
			KeyType:     keyType,
			Key:         blob,
			Fingerprint: fingerprint,
			File:        path,
			Line:        startLine,
			EndLine:     endLine,
			Hashed:      true,
			IsCA:        isCA,
			Revoked:     revoked,
			Ignored:     ignored,
		}}, true
	}

	var out []Entry
	for _, pattern := range strings.Split(hostsField, ",") {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		host, port := splitPort(pattern)
		out = append(out, Entry{
			Host:        host,
			Port:        port,
			KeyType:     keyType,
			Key:         blob,
			Fingerprint: fingerprint,
			File:        path,
			Line:        startLine,
			EndLine:     endLine,
			IsCA:        isCA,
			Revoked:     revoked,
			Ignored:     ignored,
		})
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

// cutMarker strips a leading special marker (@cert-authority, @revoked, ...)
// from the rest of a record.
func cutMarker(s string) (marker, remainder string, ok bool) {
	for _, m := range []string{"@cert-authority", "@revoked", "@ignore", "@critical-host"} {
		if strings.HasPrefix(strings.ToLower(s), m+" ") {
			return m, strings.TrimSpace(s[len(m):]), true
		}
	}
	return "", "", false
}

func containsMarker(markers []string, m string) bool {
	for _, x := range markers {
		if x == m {
			return true
		}
	}
	return false
}

// splitPort extracts host and port from a known_hosts host pattern.
// Handles "host", "host:port", "[host]:port" and bare IPv6.
func splitPort(pattern string) (string, int) {
	if strings.HasPrefix(pattern, "[") {
		if end := strings.Index(pattern, "]"); end > 0 {
			host := pattern[1:end]
			rest := pattern[end+1:]
			if portStr, found := strings.CutPrefix(rest, ":"); found {
				if p, err := strconv.Atoi(portStr); err == nil && p > 0 && p < 65536 {
					return host, p
				}
				return host, 0
			}
			return host, 0
		}
		return pattern, 0
	}
	// Unbracketed host:port (single colon, numeric port). net.SplitHostPort
	// rejects bare IPv6 literals with "too many colons", so multiple colons
	// are safely treated as a pure IPv6 address.
	if h, pStr, err := net.SplitHostPort(pattern); err == nil {
		if p, err := strconv.Atoi(pStr); err == nil && p > 0 && p < 65536 {
			return h, p
		}
	}
	return pattern, 0
}

// unquote removes surrounding double quotes from a config field.
func unquote(s string) string {
	if len(s) >= 2 && strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`) {
		return s[1 : len(s)-1]
	}
	return s
}
