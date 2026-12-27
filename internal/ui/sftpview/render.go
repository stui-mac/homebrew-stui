package sftpview

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"stui/internal/sftp/transfer"
)

// View renders the dual-pane SFTP interface and any active modal dialogs.
func (m Model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}

	availW := m.width - 5 // 2 left border + 1 middle space + 2 right border
	if availW < 20 {
		availW = 20
	}
	leftW := availW / 2
	rightW := availW - leftW

	// Footer (toast / transfer progress) renders below the panes and is
	// dynamic (0-2 lines), so measure it first and give the panes whatever
	// vertical space is left. Each pane's rounded border adds 2 lines around
	// the inner content height, so subtract that as well.
	footerView := m.renderFooter()
	footerH := 0
	if footerView != "" {
		footerH = lipgloss.Height(footerView)
	}

	paneHeight := m.height - footerH - 2
	if paneHeight < 5 {
		paneHeight = 5
	}

	leftPaneView := m.renderPane(&m.localPane, m.activePane == PaneLocal, leftW, paneHeight)
	rightPaneView := m.renderPane(&m.remotePane, m.activePane == PaneRemote, rightW, paneHeight)

	dualPanes := lipgloss.JoinHorizontal(lipgloss.Top, leftPaneView, " ", rightPaneView)

	baseView := dualPanes
	if footerView != "" {
		baseView = lipgloss.JoinVertical(lipgloss.Left, dualPanes, footerView)
	}

	if m.modal != ModalNone {
		return m.renderModalOverlay(baseView)
	}

	return baseView
}

func (m Model) renderPane(pane *PaneState, isActive bool, width, height int) string {
	borderStyle := inactivePaneBorder
	headerStyle := inactiveHeaderStyle
	if isActive {
		borderStyle = activePaneBorder
		headerStyle = activeHeaderStyle
	}

	// Header line. The " %s: %s " template adds 9 cells around the truncated
	// path (" Local: " is 8 cells, plus the trailing space), so the path
	// budget is width-9; a longer title would wrap onto a second line and
	// shift every item row below it (and the click hit-testing in
	// HandleClick) by one.
	title := fmt.Sprintf(" %s: %s ", pane.Type.String(), truncateMiddle(pane.CurrentPath, width-9))
	if pane.Type == PaneRemote && m.host != "" {
		title = fmt.Sprintf(" Remote (%s): %s ", m.host, truncateMiddle(pane.CurrentPath, width-14-len(m.host)))
	}
	header := headerStyle.Width(width).Render(title)

	// Column header
	colHeader := columnHeaderStyle.Width(width).Render(renderColumns("[ ]", "Name", "Size", "Mode", "Modified", width))

	// Rows
	var rows []string
	rows = append(rows, header)
	rows = append(rows, colHeader)

	visibleRows := height - 4
	if visibleRows < 1 {
		visibleRows = 1
	}

	// Note: these messages must occupy exactly one physical line. The height
	// accounting below counts rows (elements), not wrapped/padded physical
	// lines, so vertical Padding() here would make the pane taller than the
	// height passed in.
	if pane.Loading {
		rows = append(rows, lipgloss.NewStyle().Foreground(lipgloss.Color("#888888")).Padding(0, 2).Render("Loading directory..."))
	} else if pane.Err != nil {
		rows = append(rows, lipgloss.NewStyle().Foreground(lipgloss.Color("#FF5F5F")).Padding(0, 2).Render(fmt.Sprintf("Error: %v", pane.Err)))
	} else if len(pane.Items) == 0 {
		rows = append(rows, lipgloss.NewStyle().Foreground(lipgloss.Color("#888888")).Padding(0, 2).Render("Empty directory"))
	} else {
		startIdx := pane.ScrollOffset
		endIdx := startIdx + visibleRows
		if endIdx > len(pane.Items) {
			endIdx = len(pane.Items)
		}

		for i := startIdx; i < endIdx; i++ {
			item := pane.Items[i]
			isCursor := isActive && i == pane.Cursor
			_, isSelected := pane.Selected[item.Path]

			mark := "[ ]"
			if isSelected {
				mark = "[x]"
			}
			if item.IsParent {
				mark = "   "
			}

			sizeStr := formatFileSize(item.Size, item.IsDir)
			modeStr := formatFileMode(item.Mode, item.IsDir, item.IsSymlink)
			timeStr := ""
			if !item.IsParent && !item.ModTime.IsZero() {
				timeStr = item.ModTime.Format("2006-01-02 15:04")
			}

			line := renderColumns(mark, item.Name, sizeStr, modeStr, timeStr, width)

			// Apply styling
			styledLine := line
			if isCursor && isSelected {
				styledLine = cursorSelectedRowStyle.Width(width).Render(line)
			} else if isCursor {
				styledLine = cursorRowStyle.Width(width).Render(line)
			} else if isSelected {
				styledLine = selectedRowStyle.Width(width).Render(line)
			} else if item.IsDir {
				styledLine = dirItemStyle.Render(line)
			} else if item.IsSymlink {
				styledLine = symlinkItemStyle.Render(line)
			} else {
				styledLine = fileItemStyle.Render(line)
			}

			rows = append(rows, styledLine)
		}
	}

	// Pad pane content to fixed height
	for len(rows) < height-1 {
		rows = append(rows, "")
	}

	// Status line at bottom of pane (item count & selection count)
	summary := fmt.Sprintf(" %d items", len(pane.Items))
	if len(pane.Selected) > 0 {
		summary = fmt.Sprintf(" %d/%d marked", len(pane.Selected), pane.CountSelectable())
	}
	paneFooter := lipgloss.NewStyle().Foreground(lipgloss.Color("#666666")).Render(summary)
	rows = append(rows, paneFooter)

	content := strings.Join(rows, "\n")
	return borderStyle.Width(width).Height(height).Render(content)
}

func (m Model) renderFooter() string {
	// Toast banner takes precedence
	if m.toastMsg != "" && time.Now().Before(m.toastExpiry) {
		if m.toastIsError {
			return toastErrorStyle.Width(m.width - 2).MaxWidth(m.width - 2).Render(" " + m.toastMsg)
		}
		return toastSuccessStyle.Width(m.width - 2).MaxWidth(m.width - 2).Render(" " + m.toastMsg)
	}

	// Active transfer progress overlay (first running job; the full queue
	// is available via the "t" dialog).
	if job, ok := m.runningJob(); ok {
		speedStr := formatSpeed(job.SpeedBytesPerSec)
		etaStr := formatDuration(job.ETA)
		bytesStr := fmt.Sprintf("%s / %s", formatBytes(job.TransferredBytes), formatBytes(job.TotalBytes))

		var percent float64
		if job.TotalBytes > 0 {
			percent = float64(job.TransferredBytes) / float64(job.TotalBytes)
		}
		percentInt := int(percent * 100)

		dirLabel := "Upload: "
		if job.Type == transfer.TransferDownload {
			dirLabel = "Download: "
		}
		name := job.CurrentFile
		if name == "" {
			name = transferBaseName(job)
		}

		status := fmt.Sprintf(" %s%s | %d%% | %s | %s | ETA: %s  (t: queue)",
			dirLabel, name, percentInt, bytesStr, speedStr, etaStr)

		bar := m.progress.ViewAs(percent)
		return lipgloss.JoinVertical(lipgloss.Left,
			lipgloss.NewStyle().Foreground(lipgloss.Color("#5FD7FF")).Bold(true).MaxWidth(m.width-2).Render(status),
			bar,
		)
	}

	// No keymap cheatsheet here: keybindings are shown exclusively by the
	// app-level help footer (helpfooter, ScreenSFTP state). This footer line
	// is only used for toasts and transfer progress.
	return ""
}

func (m Model) renderModalOverlay(background string) string {
	var modalContent string

	switch m.modal {
	case ModalNewDir:
		title := modalTitleStyle.Render("Create New Directory")
		input := m.textInput.View()
		hint := lipgloss.NewStyle().Foreground(lipgloss.Color("#888888")).Render("\n[Enter] Confirm  [Esc] Cancel")
		modalContent = modalBoxStyle.Render(lipgloss.JoinVertical(lipgloss.Left, title, input, hint))

	case ModalRename:
		title := modalTitleStyle.Render("Rename File or Directory")
		input := m.textInput.View()
		hint := lipgloss.NewStyle().Foreground(lipgloss.Color("#888888")).Render("\n[Enter] Confirm  [Esc] Cancel")
		modalContent = modalBoxStyle.Render(lipgloss.JoinVertical(lipgloss.Left, title, input, hint))

	case ModalDeleteConfirm:
		items := m.ActivePane().SelectedItems()
		count := len(items)
		targetDesc := fmt.Sprintf("%d selected item(s)", count)
		if count == 1 {
			targetDesc = fmt.Sprintf("%q", items[0].Name)
		}
		title := modalTitleStyle.Foreground(lipgloss.Color("#FF5F5F")).Render("Confirm Deletion")
		body := fmt.Sprintf("Are you sure you want to delete %s?", targetDesc)
		hint := lipgloss.NewStyle().Foreground(lipgloss.Color("#888888")).Render("\n[y] Yes, Delete  [n/Esc] Cancel")
		modalContent = modalBoxStyle.BorderForeground(lipgloss.Color("#FF5F5F")).Render(
			lipgloss.JoinVertical(lipgloss.Left, title, body, hint),
		)

	case ModalChmod:
		title := modalTitleStyle.Render("Change Permissions (octal)")
		input := m.textInput.View()
		hint := lipgloss.NewStyle().Foreground(lipgloss.Color("#888888")).Render("\n[Enter] Apply  [Esc] Cancel")
		modalContent = modalBoxStyle.Render(lipgloss.JoinVertical(lipgloss.Left, title, input, hint))

	case ModalChown:
		title := modalTitleStyle.Render("Change Ownership (user:group)")
		input := m.textInput.View()
		hint := lipgloss.NewStyle().Foreground(lipgloss.Color("#888888")).Render("\nuser, user:group, :group (ids or names)  •  [Enter] Apply  [Esc] Cancel")
		modalContent = modalBoxStyle.Render(lipgloss.JoinVertical(lipgloss.Left, title, input, hint))

	case ModalEditorPick:
		title := modalTitleStyle.Render("Choose Editor")
		var lines []string
		if len(m.editorChoices) == 0 {
			lines = append(lines, lipgloss.NewStyle().Foreground(lipgloss.Color("#888888")).Render("No terminal editors found on PATH"))
		}
		for i, ed := range m.editorChoices {
			mark := "  "
			style := lipgloss.NewStyle().Foreground(lipgloss.Color("#E0E0E0"))
			if i == m.editorPickCursor {
				mark = "> "
				style = queueCursorRowStyle
			}
			lines = append(lines, style.Render(mark+ed.Label))
		}
		hint := lipgloss.NewStyle().Foreground(lipgloss.Color("#888888")).Render("\n[Enter] Select  [Esc] Cancel")
		modalContent = modalBoxStyle.Render(lipgloss.JoinVertical(lipgloss.Left, append([]string{title}, lines...)...) + hint)

	case ModalConfirmOverwrite:
		title := modalTitleStyle.Foreground(lipgloss.Color("#FF8700")).Render("Confirm Overwrite")
		var body string
		if m.pendingOp != nil && len(m.pendingOp.items) > 0 {
			verb := "Copy over"
			if m.pendingOp.kind == opMove {
				verb = "Move over"
			}
			body = fmt.Sprintf("%s %q at the destination?", verb, m.pendingOp.items[0].Name)
		} else {
			body = "Overwrite the existing destination?"
		}
		hint := lipgloss.NewStyle().Foreground(lipgloss.Color("#888888")).Render("\n[y] Yes, Overwrite  [n/Esc] Cancel")
		modalContent = modalBoxStyle.BorderForeground(lipgloss.Color("#FF8700")).Render(
			lipgloss.JoinVertical(lipgloss.Left, title, body, hint),
		)

	case ModalQueue:
		return m.renderQueueOverlay()
	}

	// Place modal over center of terminal screen
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, modalContent,
		lipgloss.WithWhitespaceChars(" "),
		lipgloss.WithWhitespaceForeground(lipgloss.Color("#000000")),
	)
}

func renderColumns(mark, name, size, mode, modTime string, totalWidth int) string {
	// Fixed widths:
	// mark: 4
	// size: 9
	// mode: 11
	// modTime: 17
	// name: totalWidth - (4 + 9 + 11 + 17 + spacing)
	const (
		markW    = 4
		sizeW    = 9
		modeW    = 11
		modTimeW = 17
	)

	fixedW := markW + sizeW + modeW + modTimeW + 4
	nameW := totalWidth - fixedW
	if nameW < 10 {
		nameW = 10
	}

	formattedName := truncateEnd(name, nameW)
	if len(formattedName) < nameW {
		formattedName += strings.Repeat(" ", nameW-len(formattedName))
	}

	formattedMark := padRight(mark, markW)
	formattedSize := padLeft(size, sizeW)
	formattedMode := padRight(mode, modeW)
	formattedTime := padLeft(modTime, modTimeW)

	line := fmt.Sprintf("%s %s %s %s %s", formattedMark, formattedName, formattedSize, formattedMode, formattedTime)
	// Guarantee exactly totalWidth characters so the line never wraps inside
	// the pane border (nameW has a floor of 10, so narrow panes can overflow).
	if len(line) > totalWidth {
		return truncateEnd(line, totalWidth)
	}
	return line
}

func formatFileSize(size int64, isDir bool) string {
	if isDir {
		return "<DIR>"
	}
	return formatBytes(size)
}

func formatBytes(b int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)

	switch {
	case b >= gb:
		return fmt.Sprintf("%.1f GB", float64(b)/float64(gb))
	case b >= mb:
		return fmt.Sprintf("%.1f MB", float64(b)/float64(mb))
	case b >= kb:
		return fmt.Sprintf("%.1f KB", float64(b)/float64(kb))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func formatSpeed(bytesPerSec float64) string {
	return fmt.Sprintf("%s/s", formatBytes(int64(bytesPerSec)))
}

func formatDuration(d time.Duration) string {
	if d <= 0 {
		return "--"
	}
	s := int(d.Seconds())
	if s < 60 {
		return fmt.Sprintf("%ds", s)
	}
	m := s / 60
	s = s % 60
	return fmt.Sprintf("%dm%ds", m, s)
}

func formatFileMode(mode os.FileMode, isDir, isSymlink bool) string {
	str := mode.String()
	if isSymlink && !strings.HasPrefix(str, "L") {
		str = "l" + str[1:]
	} else if isDir && !strings.HasPrefix(str, "d") {
		str = "d" + str[1:]
	}
	if len(str) > 10 {
		str = str[:10]
	}
	return str
}

func truncateMiddle(s string, maxLen int) string {
	if maxLen <= 5 || len(s) <= maxLen {
		return s
	}
	half := (maxLen - 3) / 2
	return s[:half] + "..." + s[len(s)-half:]
}

func truncateEnd(s string, maxLen int) string {
	if maxLen <= 3 || len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}

func padRight(s string, width int) string {
	if len(s) >= width {
		return s[:width]
	}
	return s + strings.Repeat(" ", width-len(s))
}

func padLeft(s string, width int) string {
	if len(s) >= width {
		return s[:width]
	}
	return strings.Repeat(" ", width-len(s)) + s
}
