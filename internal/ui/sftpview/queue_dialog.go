package sftpview

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"stui/internal/sftp/transfer"
)

// queueDialogWidth is the fixed inner width of the transfer queue dialog.
const queueDialogWidth = 74

// renderQueueOverlay renders the transfer queue dialog centered over the
// dual-pane view. It is opened with "t" and lists every job known to the
// transfer manager, newest activity first.
func (m Model) renderQueueOverlay() string {
	content := lipgloss.JoinVertical(lipgloss.Left,
		modalTitleStyle.Render("Transfer Queue"),
		m.renderQueueRows(),
		m.renderQueueHint(),
	)
	box := queueBoxStyle.Render(content)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box,
		lipgloss.WithWhitespaceChars(" "),
		lipgloss.WithWhitespaceForeground(lipgloss.Color("#000000")),
	)
}

// renderQueueRows renders the job list with cursor highlighting and a
// scroll window sized to the terminal.
func (m Model) renderQueueRows() string {
	if len(m.jobs) == 0 {
		return queueEmptyStyle.Width(queueDialogWidth).Render(
			"No transfers yet. Mark files and press u/d to upload or download.")
	}

	maxRows := m.height - 10
	if maxRows < 3 {
		maxRows = 3
	}
	if maxRows > 12 {
		maxRows = 12
	}

	// Keep the cursor inside the scroll window.
	start := 0
	if m.queueCursor >= maxRows {
		start = m.queueCursor - maxRows + 1
	}
	end := start + maxRows
	if end > len(m.jobs) {
		end = len(m.jobs)
	}

	var rows []string
	for i := start; i < end; i++ {
		job := m.jobs[i]
		line, stateStyle := formatQueueRow(job)
		if i == m.queueCursor {
			line = queueCursorRowStyle.Width(queueDialogWidth).Render(line)
		} else {
			line = stateStyle.Width(queueDialogWidth).Render(line)
		}
		rows = append(rows, line)
	}

	if start > 0 {
		rows = append([]string{queueEmptyStyle.Render(fmt.Sprintf("  ... %d more above", start))}, rows...)
	}
	if end < len(m.jobs) {
		rows = append(rows, queueEmptyStyle.Render(fmt.Sprintf("  ... %d more below", len(m.jobs)-end)))
	}

	return strings.Join(rows, "\n")
}

// formatQueueRow renders one job as a single line:
//
//	▶ DL  backup.tar.gz   46%  412.0/900.0 MB  12.1 MB/s  ETA 40s
func formatQueueRow(job transfer.JobSnapshot) (string, lipgloss.Style) {
	glyph, stateStyle := queueStateGlyph(job.State)
	if job.CanRetry && job.State == transfer.StateCancelled {
		glyph = "↺" // resumable marker takes precedence over the cancel ✗
		stateStyle = queueResumableStyle
	} else if job.CanRetry && job.State == transfer.StateFailed {
		stateStyle = queueResumableStyle
	}

	dir := "UL"
	if job.Type == transfer.TransferDownload {
		dir = "DL"
	}

	name := job.CurrentFile
	if name == "" {
		name = transferBaseName(job)
	}
	if job.IsDirectory {
		name = name + "/"
	}
	nameBudget := queueDialogWidth - 14
	if len(name) > nameBudget {
		name = name[:nameBudget-3] + "..."
	}

	prefix := fmt.Sprintf("%s %s %-12s", glyph, dir, truncateEnd(name, 12))

	var detail string
	switch job.State {
	case transfer.StateRunning:
		pct := 0
		if job.TotalBytes > 0 {
			pct = int(float64(job.TransferredBytes) / float64(job.TotalBytes) * 100)
		}
		detail = fmt.Sprintf("%3d%%  %s/%s  %s  ETA %s",
			pct, formatBytes(job.TransferredBytes), formatBytes(job.TotalBytes),
			formatSpeed(job.SpeedBytesPerSec), formatDuration(job.ETA))
	case transfer.StatePending:
		detail = "queued"
	case transfer.StateCompleted:
		detail = fmt.Sprintf("%s  done", formatBytes(job.TotalBytes))
	case transfer.StateFailed:
		detail = fmt.Sprintf("failed: %v", job.Err)
	case transfer.StateCancelled:
		if job.CanRetry {
			detail = fmt.Sprintf("cancelled — resumable at %s", formatBytes(job.ResumableBytes))
		} else {
			detail = "cancelled"
		}
	}

	line := prefix + detail
	if len(line) > queueDialogWidth {
		line = truncateEnd(line, queueDialogWidth)
	}
	// Pad to a constant width so the dialog border stays aligned; the caller
	// applies the state style around this plain-text line.
	return padRight(line, queueDialogWidth), stateStyle
}

func (m Model) renderQueueHint() string {
	lines := []string{
		queueEmptyStyle.Render("[↑/↓] select  [x] cancel  [r] retry  [d] discard  [c] clear done  [esc] close"),
	}
	if len(m.jobs) > 0 {
		lines = append(lines, queueEmptyStyle.Render("cancelled/failed jobs keep partial data — [r] resumes it"))
	}
	return strings.Join(lines, "\n")
}

// queueStateGlyph returns the status glyph and style for a job state.
func queueStateGlyph(s transfer.TransferState) (string, lipgloss.Style) {
	switch s {
	case transfer.StateRunning:
		return "▶", queueRunningStyle
	case transfer.StatePending:
		return "…", queuePendingStyle
	case transfer.StateCompleted:
		return "✓", queueDoneStyle
	case transfer.StateFailed:
		return "✗", queueFailedStyle
	default: // cancelled
		return "✗", queueCancelledStyle
	}
}
