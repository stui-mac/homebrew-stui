package forwardview

import (
	"stui/internal/sshconfig"
)

// SavedMsg is emitted after any rule edit (add/edit/delete/on-login toggle).
// Host carries the full desired host entry including the updated Forwards
// slice; the app persists it and syncs live sessions.
type SavedMsg struct {
	Host sshconfig.HostEntry
}

// ToggleMsg requests establishing or cancelling a single forward on the live
// master connection. Enable=true establishes, false cancels.
type ToggleMsg struct {
	Host   string
	Rule   sshconfig.ForwardRule
	Enable bool
}

// CopyProxyMsg asks the app to copy the SOCKS proxy usage snippet
// ("export HTTPS_PROXY=socks5h://host:port") of a dynamic rule to the
// clipboard.
type CopyProxyMsg struct {
	Host string
	Rule sshconfig.ForwardRule
}
