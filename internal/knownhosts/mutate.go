package knownhosts

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// backupMu guards the once-per-run backup bookkeeping.
var (
	backupMu    sync.Mutex
	backedUpRun = map[string]bool{}
)

// BackupForTest resets the once-per-run backup state (tests only).
func BackupForTest() {
	backupMu.Lock()
	backedUpRun = map[string]bool{}
	backupMu.Unlock()
}

// backupFileOnce copies path to path.bak-<unixts> before the first mutation
// of that file within this run. Failures to back up are non-fatal: a stale
// backup must not block host-key repair.
func backupFileOnce(path string) {
	backupMu.Lock()
	defer backupMu.Unlock()
	if backedUpRun[path] {
		return
	}
	backedUpRun[path] = true

	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	bak := fmt.Sprintf("%s.bak-%d", path, time.Now().Unix())
	if err := os.WriteFile(bak, data, 0600); err != nil {
		// Roll back the bookkeeping so a later attempt can retry the backup.
		delete(backedUpRun, path)
	}
}

// RemoveEntry deletes the record (all its physical lines) from its file.
func RemoveEntry(e Entry) error {
	if e.File == "" || e.Line <= 0 {
		return fmt.Errorf("invalid entry: missing file or line")
	}
	return removeLineRanges(e.File, [][2]int{{e.Line, maxInt(e.EndLine, e.Line)}})
}

// RemoveEntries deletes multiple records, grouped per file, with a single
// backup per file.
func RemoveEntries(entries []Entry) error {
	byFile := map[string][][2]int{}
	var files []string
	for _, e := range entries {
		if e.File == "" || e.Line <= 0 {
			continue
		}
		if _, ok := byFile[e.File]; !ok {
			files = append(files, e.File)
		}
		byFile[e.File] = append(byFile[e.File], [2]int{e.Line, maxInt(e.EndLine, e.Line)})
	}
	var errs []string
	for _, f := range files {
		if err := removeLineRanges(f, byFile[f]); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// AppendEntry appends a host key record to file. The entry is hashed with a
// fresh salt when the file already uses hashed entries or hash is requested
// explicitly (HashKnownHosts); port-bearing entries are written as plain
// "[host]:port" records (OpenSSH cannot hash a ported pattern).
func AppendEntry(file, host string, port int, keyType string, key []byte, hash bool) error {
	if file == "" {
		return fmt.Errorf("no known_hosts file to append to")
	}
	if len(key) == 0 {
		return fmt.Errorf("empty key blob")
	}
	// Ignore a trailing newline from MarshalAuthorizedKey-style input.
	key = trimBlob(key)

	hostField := formatHostField(host, port, hash, file)
	line := fmt.Sprintf("%s %s %s\n", hostField, keyType, base64.StdEncoding.EncodeToString(key))
	return appendLine(file, line)
}

// ReplaceEntry removes the old stored entries for host:port from their files
// and appends the new key to the user file. Used by the changed-key "update"
// action.
func ReplaceEntry(userFile, host string, port int, old []Entry, keyType string, key []byte, hash bool) error {
	if err := RemoveEntries(old); err != nil {
		return err
	}
	return AppendEntry(userFile, host, port, keyType, key, hash)
}

// formatHostField renders the host field, hashing when appropriate.
func formatHostField(host string, port int, hash bool, file string) string {
	if port != 0 && port != 22 {
		// OpenSSH hashed entries cannot express a port; keep plaintext.
		if strings.Contains(host, ":") {
			return fmt.Sprintf("[%s]:%d", host, port)
		}
		return fmt.Sprintf("%s:%d", host, port)
	}
	if hash {
		if file != "" {
			if fileHasHashedEntries(file) {
				hash = true
			} else {
				hash = false
			}
		}
		if hash {
			if h, err := HashHost(host); err == nil {
				return h
			}
		}
	}
	return host
}

// fileHasHashedEntries reports whether any record in the file uses hashing.
func fileHasHashedEntries(file string) bool {
	entries, err := ParseFile(file)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Hashed {
			return true
		}
	}
	return false
}

// HashHost hashes a hostname the OpenSSH way: |1|base64(salt)|base64(HMAC-SHA1(salt, host)).
func HashHost(host string) (string, error) {
	salt := make([]byte, sha1.Size)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	mac := hmac.New(sha1.New, salt)
	mac.Write([]byte(strings.ToLower(host)))
	return fmt.Sprintf("|1|%s|%s",
		base64.StdEncoding.EncodeToString(salt),
		base64.StdEncoding.EncodeToString(mac.Sum(nil))), nil
}

// Fingerprint computes the SHA256:... display fingerprint of a key blob.
func Fingerprint(keyType string, key []byte) string {
	pub, err := ssh.ParsePublicKey(key)
	if err != nil {
		return ""
	}
	return ssh.FingerprintSHA256(pub)
}

// removeLineRanges rewrites path without the given 1-based inclusive line
// ranges, atomically (tmp + rename) after a one-time backup.
func removeLineRanges(path string, ranges [][2]int) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	info, _ := os.Stat(path)
	mode := os.FileMode(0600)
	if info != nil {
		mode = info.Mode().Perm()
	}

	backupFileOnce(path)

	lines := splitLines(string(data))
	drop := make([]bool, len(lines))
	for _, r := range ranges {
		for i := r[0] - 1; i < r[1] && i < len(lines); i++ {
			if i >= 0 {
				drop[i] = true
			}
		}
	}
	var kept []string
	for i, l := range lines {
		if !drop[i] {
			kept = append(kept, l)
		}
	}
	return writeFileAtomic(path, strings.Join(kept, "\n"), mode)
}

// appendLine appends one record line to path atomically.
func appendLine(path, line string) error {
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	info, _ := os.Stat(path)
	mode := os.FileMode(0600)
	if info != nil {
		mode = info.Mode().Perm()
	}
	if len(data) > 0 {
		backupFileOnce(path)
	}

	content := string(data)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += line
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return writeFileAtomic(path, content, mode)
}

// splitLines splits content into lines without retaining line endings.
func splitLines(content string) []string {
	content = strings.TrimSuffix(content, "\n")
	if content == "" {
		return nil
	}
	return strings.Split(content, "\n")
}

// writeFileAtomic writes content to path via a temp file + rename.
func writeFileAtomic(path, content string, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".stui-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after successful rename

	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// trimBlob strips whitespace/newlines around a marshalled key blob.
func trimBlob(key []byte) []byte {
	s := strings.TrimSpace(string(key))
	return []byte(s)
}
