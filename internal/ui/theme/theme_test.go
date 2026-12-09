package theme

import (
	"strings"
	"testing"

	"stui/internal/sshconfig"
)

func TestRenderStatusBadge(t *testing.T) {
	tests := []struct {
		name     string
		state    sshconfig.ConnectionState
		contains string
	}{
		{"Disconnected", sshconfig.StateDisconnected, "DISCONNECTED"},
		{"Connecting", sshconfig.StateConnecting, "CONNECTING"},
		{"Connected", sshconfig.StateConnected, "CONNECTED"},
		{"Lost", sshconfig.StateLost, "LOST"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rendered := RenderStatusBadge(tt.state)
			if !strings.Contains(rendered, tt.contains) {
				t.Errorf("expected badge to contain %q, got %q", tt.contains, rendered)
			}
		})
	}
}
