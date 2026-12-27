package knownhosts

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"stui/internal/bundle"
)

// ProbedKey is a host key observed from the live server via ssh-keyscan.
// It only ever feeds the verify/accept UI; stui never writes it to
// known_hosts without explicit user action.
type ProbedKey struct {
	Host        string
	Port        int
	KeyType     string
	Key         []byte
	Fingerprint string
}

// DefaultProbeTimeout bounds the ssh-keyscan probe. A keyscan is a normal
// part of SSH verification (not an attack), but a filtered host must never
// stall the connect flow.
const DefaultProbeTimeout = 5 * time.Second

// probeKeyTypes are the key types stui requests from keyscan.
var probeKeyTypes = []string{"ssh-ed25519", "ssh-rsa", "ecdsa-sha2-nistp256"}

// resolveKeyscanBinary locates ssh-keyscan via the bundled OpenSSH first,
// falling back to PATH.
func resolveKeyscanBinary(bundleBinDir string) (string, []string, error) {
	if bundleBinDir != "" {
		if b := bundle.New(bundleBinDir); b != nil {
			if p, err := b.BinaryPath("ssh-keyscan"); err == nil {
				env, _ := b.Env()
				return p, env, nil
			}
		}
	}
	if b, err := bundle.Find(); err == nil {
		if p, err := b.BinaryPath("ssh-keyscan"); err == nil {
			env, _ := b.Env()
			return p, env, nil
		}
	}
	bin, err := exec.LookPath("ssh-keyscan")
	if err != nil {
		return "", nil, fmt.Errorf("ssh-keyscan not found: %w", err)
	}
	return bin, os.Environ(), nil
}

// ProbeHost runs ssh-keyscan against host:port and returns the server's
// current host keys (all key types it offers). Any failure (host down,
// filtered, no keyscan binary) yields an error: callers must degrade to the
// plain OpenSSH flow rather than block or guess.
func ProbeHost(host string, port int, bundleBinDir string, timeout time.Duration) ([]ProbedKey, error) {
	if host == "" {
		return nil, fmt.Errorf("empty host")
	}
	if port <= 0 {
		port = 22
	}
	if timeout <= 0 {
		timeout = DefaultProbeTimeout
	}

	bin, env, err := resolveKeyscanBinary(bundleBinDir)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	args := []string{"-T", "4", "-t", strings.Join(probeKeyTypes, ",")}
	if port != 22 {
		args = append(args, "-p", strconv.Itoa(port))
	}
	args = append(args, host)

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ssh-keyscan %s failed: %w (%s)", host, err, strings.TrimSpace(stderr.String()))
	}
	return ParseKeyscanOutput(stdout.String(), host, port)
}

// ParseKeyscanOutput parses ssh-keyscan stdout into probed keys.
func ParseKeyscanOutput(output, host string, port int) ([]ProbedKey, error) {
	if port <= 0 {
		port = 22
	}
	var keys []ProbedKey
	scanner := bufio.NewScanner(strings.NewReader(output))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		h, p, keyType, blob := fields[0], port, fields[1], fields[2]
		// Key scan output may embed the port as "[host]:2222" or "host:2222".
		if h2, p2 := splitPort(h); p2 != 0 {
			h, p = h2, p2
		}
		key, err := base64.StdEncoding.DecodeString(blob)
		if err != nil {
			continue
		}
		keys = append(keys, ProbedKey{
			Host:        h,
			Port:        p,
			KeyType:     keyType,
			Key:         key,
			Fingerprint: Fingerprint(keyType, key),
		})
	}
	if err := scanner.Err(); err != nil {
		return keys, err
	}
	return keys, nil
}
