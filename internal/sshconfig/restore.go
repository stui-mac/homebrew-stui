package sshconfig

import "strings"

// RestoreDirective is the stui-specific SSH config directive used to declare a
// per-host restore command:
//
//	StuiRestore <command>
//
// The command must be non-interactive: after an automatic reconnect stui runs
// it over a short-lived muxed session (`ssh -S <sock> -F <cfg> <host> '<cmd>'`)
// and captures its exit status. Typical use is re-attaching tmux so shell
// state survives network blips that stui cannot resurrect on its own:
//
//	Host web-1
//	    IgnoreUnknown StuiRestore
//	    StuiRestore tmux attach || tmux new -A -s main
const RestoreDirective = "StuiRestore"

// ParseRestoreCommand extracts the restore command from the collected raw
// config values of a StuiRestore directive. The first non-empty value wins
// (matching SSH config's first-match-wins semantics); the result is trimmed.
func ParseRestoreCommand(values []string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
