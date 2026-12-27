package logredact

import (
	"strings"
	"testing"
)

// Secrets that must never survive redaction, paired with the log lines (from
// realistic stui log statements) that would carry them.
var secretLines = []struct {
	name       string
	input      string
	forbidden  []string
	requiredOk []string // fragments that must survive (structure intact)
}{
	{
		name:      "ssh-keygen -N passphrase flag",
		input:     `[app] Generating SSH key: ssh-keygen -t ed25519 -f /Users/u/.ssh/id_ed25519 -N supersecret123 -C me@x`,
		forbidden: []string{"supersecret123"},
		// Paths are not secrets: they must survive so logs stay useful.
		requiredOk: []string{"/Users/u/.ssh/id_ed25519", "ssh-keygen -t ed25519"},
	},
	{
		name:       "password= assignment",
		input:      `[auth] connecting user=bob password=hunter2host`,
		forbidden:  []string{"hunter2host"},
		requiredOk: []string{"user=bob", "[auth]"},
	},
	{
		name:       "passphrase: assignment",
		input:      `key import failed: passphrase: 'correct horse battery staple'`,
		forbidden:  []string{"correct horse"},
		requiredOk: []string{"key import failed"},
	},
	{
		name:       "token= assignment",
		input:      `proxy env token=ghp_abc123DEF456 set`,
		forbidden:  []string{"ghp_abc123DEF456"},
		requiredOk: []string{"proxy env"},
	},
	{
		name:  "long base64 blob on private-key line",
		input: `dumped: -----BEGIN OPENSSH PRIVATE KEY----- ` + strings.Repeat("Ab3+/", 60),
		// The blob itself must be gone; replaced by a sized marker.
		forbidden:  []string{strings.Repeat("Ab3+/", 60)},
		requiredOk: []string{"<redacted:"},
	},
}

func TestRedactSecretLines(t *testing.T) {
	for _, tt := range secretLines {
		t.Run(tt.name, func(t *testing.T) {
			got := Redact(tt.input)
			for _, secret := range tt.forbidden {
				if strings.Contains(got, secret) {
					t.Errorf("secret %q survived redaction:\n%s", secret, got)
				}
			}
			for _, want := range tt.requiredOk {
				if !strings.Contains(got, want) {
					t.Errorf("expected fragment %q missing from redacted output:\n%s", want, got)
				}
			}
		})
	}
}

func TestRedactLeavesNormalLinesUntouched(t *testing.T) {
	normal := []string{
		`[master:web] Launching OpenSSH: /opt/ssh/bin/ssh -M -S /tmp/ctrl-123 web`,
		`[forward:web] Established dynamic forward 1080 (helper pid 4242)`,
		`Host web IdentityFile ~/.ssh/id_ed25519 UserKnownHostsFile ~/.ssh/known_hosts`,
		`[app] pasted 12 chars from clipboard into embedded terminal on host "web"`,
		`[sshkey] Native clipboard write returned: exit status 1 (OSC 52 sequence was also sent)`,
		`ssh-keygen -t ed25519 -f /Users/u/.ssh/id_ed25519 -N "" -C me@x`, // empty passphrase: nothing to hide
	}
	for _, line := range normal {
		if got := Redact(line); got != line {
			t.Errorf("normal line altered:\n  in:  %s\n  out: %s", line, got)
		}
	}
}

const pemDump = `writing key:
-----BEGIN OPENSSH PRIVATE KEY-----
b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAABAAAAMwAAAAtzc2
gtZWQyNTUxOQAAACD3mVtE6B+Ak+SVmZwyYE0hZH1xhThyXhEZFyvGkKJ9pAAAAIA=
=abc123def456
-----END OPENSSH PRIVATE KEY-----
[app] key written to /Users/u/.ssh/id_ed25519`

func TestWriterRedactsMultiLinePEMDump(t *testing.T) {
	var buf strings.Builder
	w := NewWriter(&buf)
	// Feed bytes in awkward chunks, including mid-line splits.
	chunks := []string{pemDump[:20], pemDump[20:70], pemDump[70:]}
	for _, c := range chunks {
		if _, err := w.Write([]byte(c)); err != nil {
			t.Fatalf("Write: %v", err)
		}
	}
	w.Flush()

	out := buf.String()
	for _, secret := range []string{"b3BlbnNzaC1rZXktdjE", "abc123def456"} {
		if strings.Contains(out, secret) {
			t.Errorf("PEM payload %q survived:\n%s", secret, out)
		}
	}
	// Structure preserved: markers, surrounding lines, line count.
	for _, want := range []string{"-----BEGIN OPENSSH PRIVATE KEY-----", "-----END OPENSSH PRIVATE KEY-----", "[app] key written to"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in output:\n%s", want, out)
		}
	}
	// (The final line has no trailing newline; Flush terminates it, so
	// compare trimmed counts.)
	if strings.Count(strings.TrimRight(out, "\n"), "\n") != strings.Count(strings.TrimRight(pemDump, "\n"), "\n") {
		t.Errorf("line count changed: got %d want %d", strings.Count(out, "\n"), strings.Count(pemDump, "\n"))
	}
}

func TestWriterRedactsInline(t *testing.T) {
	var buf strings.Builder
	w := NewWriter(&buf)
	_, _ = w.Write([]byte(`[master:x] Launching: ssh -o Foo=bar host -N topsecret` + "\n"))
	out := buf.String()
	if strings.Contains(out, "topsecret") {
		t.Errorf("passphrase survived:\n%s", out)
	}
	if !strings.Contains(out, "ssh -o Foo=bar host") {
		t.Errorf("structure lost:\n%s", out)
	}
}

func TestWriterFlushesPartialLine(t *testing.T) {
	var buf strings.Builder
	w := NewWriter(&buf)
	_, _ = w.Write([]byte(`leaked passphrase=abc123`)) // no trailing newline
	if buf.Len() != 0 {
		t.Fatalf("partial line emitted early: %q", buf.String())
	}
	w.Flush()
	if strings.Contains(buf.String(), "abc123") {
		t.Errorf("secret survived flushed partial line: %q", buf.String())
	}
	if !strings.Contains(buf.String(), "passphrase=") {
		t.Errorf("key lost on flush: %q", buf.String())
	}
}
