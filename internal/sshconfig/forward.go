package sshconfig

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// ForwardDirective is the stui-specific SSH config directive used to persist
// per-host port forwarding rules. It keeps the rules under stui's control so
// OpenSSH itself never auto-establishes them — stui decides whether a rule is
// set up at login (master connection start) or on demand.
//
// Format:
//
//	StuiForward <local|remote> <auto|manual> [<bind_host>:]<listen_port> <target_host>:<target_port>
const ForwardDirective = "StuiForward"

// ForwardRule is a single per-host port forwarding rule. A local rule listens
// on the client side and forwards to the target through the server (ssh -L);
// a remote rule makes the server listen and forwards back to the target
// (ssh -R). OnLogin marks rules that stui establishes when the master
// connection is set up ("on login"); the rest can be toggled at runtime.
type ForwardRule struct {
	// Remote selects a remote forward (-R); false is a local forward (-L).
	Remote bool `json:"remote"`

	// ListenHost is the optional bind address for the listening side. Empty
	// means ssh's default (loopback / all interfaces depending on GatewayPorts).
	ListenHost string `json:"listen_host,omitempty"`

	// ListenPort is the port opened on the listening side.
	ListenPort int `json:"listen_port"`

	// TargetHost is the host the connection is forwarded to, resolved from
	// the listening side's point of view.
	TargetHost string `json:"target_host"`

	// TargetPort is the port on TargetHost.
	TargetPort int `json:"target_port"`

	// OnLogin establishes the forward when the master connection is created.
	OnLogin bool `json:"on_login"`
}

// Validate checks that the rule is well-formed.
func (r ForwardRule) Validate() error {
	if r.ListenPort <= 0 || r.ListenPort > 65535 {
		return fmt.Errorf("listen port %d out of range", r.ListenPort)
	}
	if strings.TrimSpace(r.TargetHost) == "" {
		return fmt.Errorf("target host cannot be empty")
	}
	if r.TargetPort <= 0 || r.TargetPort > 65535 {
		return fmt.Errorf("target port %d out of range", r.TargetPort)
	}
	if r.ListenHost != "" && strings.ContainsAny(r.ListenHost, " \t:") {
		// IPv6 bind addresses must be bracketed in ssh specs; accept the
		// normalized "[addr]" form or reject anything else.
		if !isBracketedIPv6(r.ListenHost) {
			return fmt.Errorf("invalid listen host %q", r.ListenHost)
		}
	}
	return nil
}

// normalizeListenHost wraps a bare IPv6 address in brackets so it survives
// round trips through ssh spec strings ([addr]:port:host:port).
func normalizeListenHost(h string) string {
	if h != "" && !strings.Contains(h, "[") && strings.Contains(h, ":") {
		return "[" + h + "]"
	}
	return h
}

func isBracketedIPv6(h string) bool {
	return strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") &&
		net.ParseIP(strings.Trim(h, "[]")) != nil
}

// Flag returns the ssh command-line flag for the rule ("-L" or "-R").
func (r ForwardRule) Flag() string {
	if r.Remote {
		return "-R"
	}
	return "-L"
}

// Spec returns the ssh forwarding specification string
// "[bind_address:]port:host:hostport".
func (r ForwardRule) Spec() string {
	listen := strconv.Itoa(r.ListenPort)
	if r.ListenHost != "" {
		listen = r.ListenHost + ":" + listen
	}
	return fmt.Sprintf("%s:%s:%d", listen, r.TargetHost, r.TargetPort)
}

// Key returns a unique identifier for the rule within a host: the direction
// plus the spec (the same numbers may legally exist as both -L and -R).
func (r ForwardRule) Key() string {
	return r.Flag() + " " + r.Spec()
}

// String returns a human-readable one-line description of the rule.
func (r ForwardRule) String() string {
	dir := "local"
	if r.Remote {
		dir = "remote"
	}
	listen := fmt.Sprintf(":%d", r.ListenPort)
	if r.ListenHost != "" {
		listen = r.ListenHost + ":" + listen
	}
	onLogin := "manual"
	if r.OnLogin {
		onLogin = "on login"
	}
	return fmt.Sprintf("[%s] %s -> %s:%d (%s)", dir, listen, r.TargetHost, r.TargetPort, onLogin)
}

// DirectiveValue serializes the rule as the value of a StuiForward directive,
// e.g. "local auto 8080 localhost:80".
func (r ForwardRule) DirectiveValue() (string, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	dir := "local"
	if r.Remote {
		dir = "remote"
	}
	mode := "manual"
	if r.OnLogin {
		mode = "auto"
	}
	listen := strconv.Itoa(r.ListenPort)
	if r.ListenHost != "" {
		listen = r.ListenHost + ":" + listen
	}
	return fmt.Sprintf("%s %s %s %s:%d", dir, mode, listen, r.TargetHost, r.TargetPort), nil
}

// ParseForwardRule parses rules from standard ssh forwarding spec strings as
// used by the LocalForward/RemoteForward directives and the -L/-R flags:
//
//	[bind_address:]port:host:hostport
//
// Parsed rules default to OnLogin=true, matching OpenSSH semantics where such
// directives are established automatically on connect.
func ParseForwardRule(spec string, remote bool) (ForwardRule, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return ForwardRule{}, fmt.Errorf("empty forward spec")
	}

	// Split off the trailing host:hostport pair.
	parts := strings.Split(spec, ":")
	if len(parts) < 2 {
		return ForwardRule{}, fmt.Errorf("invalid forward spec %q: want [bind:]port:host:hostport", spec)
	}
	targetPortStr := parts[len(parts)-1]
	targetHost := parts[len(parts)-2]
	listenPart := strings.Join(parts[:len(parts)-2], ":")
	if targetHost == "" || listenPart == "" {
		return ForwardRule{}, fmt.Errorf("invalid forward spec %q", spec)
	}

	targetPort, err := strconv.Atoi(targetPortStr)
	if err != nil {
		return ForwardRule{}, fmt.Errorf("invalid target port in %q: %w", spec, err)
	}

	var rule ForwardRule
	rule.Remote = remote
	rule.TargetHost = targetHost
	rule.TargetPort = targetPort
	rule.OnLogin = true

	if h, pStr, err := net.SplitHostPort(listenPart); err == nil {
		port, pErr := strconv.Atoi(pStr)
		if pErr != nil {
			return ForwardRule{}, fmt.Errorf("invalid listen port in %q: %w", spec, pErr)
		}
		rule.ListenHost = normalizeListenHost(h)
		rule.ListenPort = port
	} else {
		port, pErr := strconv.Atoi(listenPart)
		if pErr != nil {
			return ForwardRule{}, fmt.Errorf("invalid listen spec in %q", spec)
		}
		rule.ListenPort = port
	}

	if err := rule.Validate(); err != nil {
		return ForwardRule{}, fmt.Errorf("invalid forward spec %q: %w", spec, err)
	}
	return rule, nil
}

// ParseForwardDirective parses the value of a StuiForward directive:
//
//	<local|remote> <auto|manual> [<bind_host>:]<listen_port> <target_host>:<target_port>
func ParseForwardDirective(value string) (ForwardRule, error) {
	fields := strings.Fields(value)
	if len(fields) != 4 {
		return ForwardRule{}, fmt.Errorf("StuiForward expects 4 fields, got %d: %q", len(fields), value)
	}

	var rule ForwardRule
	switch strings.ToLower(fields[0]) {
	case "local":
		rule.Remote = false
	case "remote":
		rule.Remote = true
	default:
		return ForwardRule{}, fmt.Errorf("StuiForward direction must be local or remote, got %q", fields[0])
	}

	switch strings.ToLower(fields[1]) {
	case "auto":
		rule.OnLogin = true
	case "manual":
		rule.OnLogin = false
	default:
		return ForwardRule{}, fmt.Errorf("StuiForward mode must be auto or manual, got %q", fields[1])
	}

	listenPart := fields[2]
	if h, pStr, err := net.SplitHostPort(listenPart); err == nil {
		port, pErr := strconv.Atoi(pStr)
		if pErr != nil {
			return ForwardRule{}, fmt.Errorf("invalid listen port in %q: %w", value, pErr)
		}
		rule.ListenHost = normalizeListenHost(h)
		rule.ListenPort = port
	} else {
		port, pErr := strconv.Atoi(listenPart)
		if pErr != nil {
			return ForwardRule{}, fmt.Errorf("invalid listen spec in %q", value)
		}
		rule.ListenPort = port
	}

	targetPart := fields[3]
	idx := strings.LastIndex(targetPart, ":")
	if idx <= 0 || idx == len(targetPart)-1 {
		return ForwardRule{}, fmt.Errorf("target must be host:port, got %q", targetPart)
	}
	targetHost := targetPart[:idx]
	// Strip IPv6 brackets if present.
	targetHost = strings.Trim(targetHost, "[]")
	targetPort, err := strconv.Atoi(targetPart[idx+1:])
	if err != nil {
		return ForwardRule{}, fmt.Errorf("invalid target port in %q: %w", value, err)
	}
	rule.TargetHost = targetHost
	rule.TargetPort = targetPort

	if err := rule.Validate(); err != nil {
		return ForwardRule{}, fmt.Errorf("invalid StuiForward %q: %w", value, err)
	}
	return rule, nil
}

// ParseForwardRules parses every StuiForward/LocalForward/RemoteForward value
// applicable to a host into rules. StuiForward directives carry the explicit
// on-login flag; plain LocalForward/RemoteForward directives (which OpenSSH
// would establish automatically) are treated as on-login rules too.
func ParseForwardRules(values map[string][]string) []ForwardRule {
	var rules []ForwardRule

	for _, v := range values[ForwardDirective] {
		if r, err := ParseForwardDirective(v); err == nil {
			rules = append(rules, r)
		}
	}
	for _, v := range values["LocalForward"] {
		if r, err := ParseForwardRule(v, false); err == nil {
			rules = append(rules, r)
		}
	}
	for _, v := range values["RemoteForward"] {
		if r, err := ParseForwardRule(v, true); err == nil {
			rules = append(rules, r)
		}
	}
	return rules
}

// Args converts rules into ssh command-line arguments (-L/-R flags plus
// specs) suitable for the master connection command.
func Args(rules []ForwardRule) []string {
	var args []string
	for _, r := range rules {
		if !r.OnLogin {
			continue
		}
		if err := r.Validate(); err != nil {
			continue
		}
		args = append(args, r.Flag(), r.Spec())
	}
	return args
}
