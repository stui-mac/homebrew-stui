package sshconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseForwardDirective(t *testing.T) {
	cases := []struct {
		value string
		want  ForwardRule
	}{
		{
			value: "local auto 8080 localhost:80",
			want:  ForwardRule{ListenPort: 8080, TargetHost: "localhost", TargetPort: 80, OnLogin: true},
		},
		{
			value: "remote manual 9000 db.internal:5432",
			want:  ForwardRule{Remote: true, ListenPort: 9000, TargetHost: "db.internal", TargetPort: 5432},
		},
		{
			value: "local auto 127.0.0.1:3000 10.0.0.5:3000",
			want:  ForwardRule{ListenHost: "127.0.0.1", ListenPort: 3000, TargetHost: "10.0.0.5", TargetPort: 3000, OnLogin: true},
		},
		{
			value: "LOCAL AUTO [::1]:8443 example.com:443",
			want:  ForwardRule{ListenHost: "[::1]", ListenPort: 8443, TargetHost: "example.com", TargetPort: 443, OnLogin: true},
		},
	}

	for _, tc := range cases {
		got, err := ParseForwardDirective(tc.value)
		if err != nil {
			t.Fatalf("ParseForwardDirective(%q) error: %v", tc.value, err)
		}
		if got != tc.want {
			t.Errorf("ParseForwardDirective(%q) = %+v, want %+v", tc.value, got, tc.want)
		}
	}

	for _, bad := range []string{"", "local 8080 localhost:80", "both auto 80 localhost:80", "local auto 8080", "local auto 8080 localhost", "local auto 8080 localhost:0", "local weird 8080 localhost:80"} {
		if _, err := ParseForwardDirective(bad); err == nil {
			t.Errorf("ParseForwardDirective(%q) expected error", bad)
		}
	}
}

func TestForwardRuleRoundTrip(t *testing.T) {
	rules := []ForwardRule{
		{ListenPort: 8080, TargetHost: "localhost", TargetPort: 80, OnLogin: true},
		{Remote: true, ListenPort: 9000, TargetHost: "db.internal", TargetPort: 5432},
		{ListenHost: "127.0.0.1", ListenPort: 3000, TargetHost: "10.0.0.5", TargetPort: 3000, OnLogin: true},
	}

	for _, want := range rules {
		value, err := want.DirectiveValue()
		if err != nil {
			t.Fatalf("DirectiveValue() error: %v", err)
		}
		got, err := ParseForwardDirective(value)
		if err != nil {
			t.Fatalf("ParseForwardDirective(%q) error: %v", value, err)
		}
		if got != want {
			t.Errorf("round trip of %+v via %q = %+v", want, value, got)
		}
	}
}

func TestParseForwardRuleStandardSpec(t *testing.T) {
	rule, err := ParseForwardRule("8080:localhost:80", false)
	if err != nil {
		t.Fatalf("ParseForwardRule error: %v", err)
	}
	want := ForwardRule{ListenPort: 8080, TargetHost: "localhost", TargetPort: 80, OnLogin: true}
	if rule != want {
		t.Errorf("got %+v, want %+v", rule, want)
	}

	rule, err = ParseForwardRule("127.0.0.1:9999:target:22", true)
	if err != nil {
		t.Fatalf("ParseForwardRule error: %v", err)
	}
	if !rule.Remote || rule.ListenHost != "127.0.0.1" || rule.ListenPort != 9999 {
		t.Errorf("got %+v", rule)
	}
}

func TestForwardRuleSpecAndArgs(t *testing.T) {
	r := ForwardRule{ListenPort: 8080, TargetHost: "localhost", TargetPort: 80}
	if got := r.Spec(); got != "8080:localhost:80" {
		t.Errorf("Spec() = %q", got)
	}
	if got := r.Flag(); got != "-L" {
		t.Errorf("Flag() = %q", got)
	}
	r.Remote = true
	if got := r.Flag(); got != "-R" {
		t.Errorf("Flag() = %q", got)
	}

	rules := []ForwardRule{
		{ListenPort: 8080, TargetHost: "localhost", TargetPort: 80, OnLogin: true},
		{Remote: true, ListenPort: 9000, TargetHost: "db", TargetPort: 5432, OnLogin: true},
		{ListenPort: 7000, TargetHost: "example.com", TargetPort: 443}, // manual: excluded
	}
	args := Args(rules)
	want := []string{"-L", "8080:localhost:80", "-R", "9000:db:5432"}
	if len(args) != len(want) {
		t.Fatalf("Args() = %v, want %v", args, want)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Errorf("Args()[%d] = %q, want %q", i, args[i], want[i])
		}
	}
}

func TestSaveAndLoadForwards(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config")

	entry := HostEntry{
		Alias:    "fwhost",
		HostName: "fw.example.com",
		User:     "deploy",
		Port:     22,
		Forwards: []ForwardRule{
			{ListenPort: 8080, TargetHost: "localhost", TargetPort: 80, OnLogin: true},
			{Remote: true, ListenHost: "127.0.0.1", ListenPort: 9000, TargetHost: "db.internal", TargetPort: 5432},
		},
	}

	saved, err := SaveHostEntry(cfgPath, entry, "")
	if err != nil {
		t.Fatalf("SaveHostEntry error: %v", err)
	}
	if len(saved.Forwards) != 2 {
		t.Fatalf("saved entry has %d forwards, want 2", len(saved.Forwards))
	}

	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "IgnoreUnknown StuiForward") {
		t.Errorf("config missing IgnoreUnknown guard:\n%s", content)
	}
	if !strings.Contains(content, "StuiForward local auto 8080 localhost:80") {
		t.Errorf("config missing local rule:\n%s", content)
	}
	if !strings.Contains(content, "StuiForward remote manual 127.0.0.1:9000 db.internal:5432") {
		t.Errorf("config missing remote rule:\n%s", content)
	}

	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig error: %v", err)
	}
	host, err := FindHost(cfg, "fwhost")
	if err != nil {
		t.Fatalf("FindHost error: %v", err)
	}
	if len(host.Forwards) != 2 {
		t.Fatalf("reloaded entry has %d forwards, want 2", len(host.Forwards))
	}
	if host.Forwards[0] != entry.Forwards[0] || host.Forwards[1] != entry.Forwards[1] {
		t.Errorf("reloaded forwards mismatch:\n got %+v\nwant %+v", host.Forwards, entry.Forwards)
	}
}

func TestSaveHostEntryRejectsInvalidForward(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config")
	entry := HostEntry{
		Alias:    "badfw",
		HostName: "bad.example.com",
		Forwards: []ForwardRule{{ListenPort: 0, TargetHost: "localhost", TargetPort: 80}},
	}
	if _, err := SaveHostEntry(cfgPath, entry, ""); err == nil {
		t.Fatal("expected error saving invalid forward rule")
	}
}
