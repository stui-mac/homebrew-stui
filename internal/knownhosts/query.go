package knownhosts

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"path"
	"strings"
)

// MatchKind classifies a Verify() result.
type MatchKind int

const (
	// MatchUnknown: no entry for the host/port at all (first connect).
	MatchUnknown MatchKind = iota
	// MatchKnown: stored entry matches the server key.
	MatchKnown
	// MatchChanged: entries exist but none match the server key (MITM or key
	// rotation). Old holds the stored entries.
	MatchChanged
	// MatchRevoked: an @revoked entry matches the server key.
	MatchRevoked
)

// String returns a short human-readable label.
func (k MatchKind) String() string {
	switch k {
	case MatchKnown:
		return "known"
	case MatchChanged:
		return "changed"
	case MatchRevoked:
		return "revoked"
	default:
		return "unknown"
	}
}

// Match is the result of Verify.
type Match struct {
	Kind MatchKind
	// Old holds the stored entries involved (empty for MatchUnknown).
	Old []Entry
}

// Lookup returns every entry in files whose host pattern matches host:port.
// Patterns support exact names, host:port / [host]:port, wildcards (* ?) and
// CIDR blocks; hashed entries are matched by computing HMAC-SHA1 candidates
// (same tradeoff OpenSSH itself makes: viable for short hostnames).
func Lookup(host string, port int, files []string) ([]Entry, error) {
	var matches []Entry
	for _, file := range files {
		if fi, err := os.Stat(file); err != nil || fi.IsDir() {
			continue // missing files are normal
		}
		entries, err := ParseFile(file)
		if err != nil {
			return matches, err
		}
		for _, e := range entries {
			if MatchesPattern(e, host, port) {
				matches = append(matches, e)
			}
		}
	}
	return matches, nil
}

// Verify classifies the server key (keyType + blob) for host:port against the
// stored entries in files.
func Verify(host string, port int, keyType string, key []byte, files []string) (Match, error) {
	entries, err := Lookup(host, port, files)
	if err != nil {
		return Match{}, err
	}
	return classify(host, port, keyType, key, entries), nil
}

// classify applies the known/changed/unknown/revoked matrix to a set of
// already-matched stored entries. Exported so callers with pre-loaded entries
// (probes, dialogs) can reuse the logic.
func classify(host string, port int, keyType string, key []byte, entries []Entry) Match {
	// Effective entries: skip @ignore and @cert-authority (CA trust is out of
	// scope for v1 accept/reject logic).
	var effective []Entry
	var revoked []Entry
	for _, e := range entries {
		if e.Ignored {
			continue
		}
		if e.IsCA {
			continue
		}
		if e.Revoked {
			revoked = append(revoked, e)
			continue
		}
		effective = append(effective, e)
	}

	for _, e := range revoked {
		if e.KeyType == keyType && bytes.Equal(e.Key, key) {
			return Match{Kind: MatchRevoked, Old: []Entry{e}}
		}
	}

	var old []Entry
	for _, e := range effective {
		if e.KeyType == keyType && bytes.Equal(e.Key, key) {
			return Match{Kind: MatchKnown, Old: effective}
		}
		old = append(old, e)
	}
	if len(effective) == 0 {
		return Match{Kind: MatchUnknown}
	}
	return Match{Kind: MatchChanged, Old: old}
}

// VerifyEntries classifies a server key against already-loaded entries (see
// classify). Convenience wrapper used by UI code.
func VerifyEntries(keyType string, key []byte, entries []Entry) Match {
	return classify("", 0, keyType, key, entries)
}

// MatchesPattern reports whether a parsed entry matches host:port.
func MatchesPattern(e Entry, host string, port int) bool {
	if port <= 0 {
		port = 22
	}
	// The effective port must be explicitly matched or left open by the entry.
	if e.Port != 0 && e.Port != port {
		return false
	}

	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return false
	}

	if e.Hashed {
		return matchHashed(e, host, port)
	}

	pattern := e.Host
	// The parser already split off the port; reconstruct is unnecessary since
	// Port was validated above and Host holds the bare pattern.
	if strings.Contains(pattern, "/") {
		return matchCIDR(pattern, host)
	}
	if strings.ContainsAny(pattern, "*?") {
		if ok, err := path.Match(pattern, host); err == nil && ok {
			return true
		}
		return false
	}
	return strings.EqualFold(pattern, host)
}

// matchHashed checks a "|1|salt|hash" entry against candidate hostnames by
// recomputing HMAC-SHA1 — the same strategy OpenSSH uses.
func matchHashed(e Entry, host string, port int) bool {
	parts := strings.SplitN(e.Host, "|", 4)
	if len(parts) != 4 || parts[0] != "" || parts[1] != "1" {
		return false
	}
	salt, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	want, err := base64.StdEncoding.DecodeString(parts[3])
	if err != nil {
		return false
	}
	for _, candidate := range hashedCandidates(host, port) {
		mac := hmac.New(sha1.New, salt)
		mac.Write([]byte(strings.ToLower(candidate)))
		if hmac.Equal(mac.Sum(nil), want) {
			return true
		}
	}
	return false
}

// hashedCandidates returns the hostname forms OpenSSH hashes into a known
// hosts file for the given host:port.
func hashedCandidates(host string, port int) []string {
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	candidates := []string{host}
	if port != 0 && port != 22 {
		candidates = append(candidates, fmt.Sprintf("[%s]:%d", host, port))
	}
	return candidates
}

// matchCIDR matches an IP host against a CIDR pattern in the entry.
func matchCIDR(pattern, host string) bool {
	_, network, err := net.ParseCIDR(pattern)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return network.Contains(ip)
}
