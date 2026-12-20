package sftpview

import (
	"os"
	"time"

	"github.com/pkg/sftp"
)

// PaneType designates whether the active pane is local or remote.
type PaneType int

const (
	PaneLocal PaneType = iota
	PaneRemote
)

func (p PaneType) String() string {
	if p == PaneLocal {
		return "Local"
	}
	return "Remote"
}

// ModalType designates which interactive dialog is currently open.
type ModalType int

const (
	ModalNone ModalType = iota
	ModalNewDir
	ModalRename
	ModalDeleteConfirm
	ModalChmod
	ModalChown
	ModalError
	ModalQueue
)

// FileItem represents an entry in the file browser pane.
type FileItem struct {
	Name      string
	Path      string
	IsDir     bool
	IsSymlink bool
	IsParent  bool // true for ".." entry
	Size      int64
	Mode      os.FileMode
	ModTime   time.Time
}

// PaneState stores the navigational state, directory listing, cursor, and selections for one pane.
type PaneState struct {
	Type         PaneType
	CurrentPath  string
	Items        []FileItem
	Cursor       int
	ScrollOffset int
	Selected     map[string]struct{} // Path -> struct{}
	Loading      bool
	Err          error
}

// NewPaneState initializes a PaneState for a given pane type and starting path.
func NewPaneState(pType PaneType, startPath string) PaneState {
	return PaneState{
		Type:        pType,
		CurrentPath: startPath,
		Items:       nil,
		Cursor:      0,
		Selected:    make(map[string]struct{}),
		Loading:     false,
	}
}

// SelectedItems returns the list of marked FileItem entries, or if none marked, the item under cursor (if valid).
func (ps *PaneState) SelectedItems() []FileItem {
	if len(ps.Selected) > 0 {
		var res []FileItem
		for _, item := range ps.Items {
			if item.IsParent {
				continue
			}
			if _, ok := ps.Selected[item.Path]; ok {
				res = append(res, item)
			}
		}
		if len(res) > 0 {
			return res
		}
	}

	cur := ps.CurrentItem()
	if cur != nil && !cur.IsParent {
		return []FileItem{*cur}
	}
	return nil
}

// CurrentItem returns the FileItem currently highlighted by the cursor.
func (ps *PaneState) CurrentItem() *FileItem {
	if ps.Cursor >= 0 && ps.Cursor < len(ps.Items) {
		return &ps.Items[ps.Cursor]
	}
	return nil
}

// ToggleSelect toggles the selected (marked) state of the item at the cursor.
func (ps *PaneState) ToggleSelect() {
	cur := ps.CurrentItem()
	if cur == nil || cur.IsParent {
		return
	}

	if _, ok := ps.Selected[cur.Path]; ok {
		delete(ps.Selected, cur.Path)
	} else {
		ps.Selected[cur.Path] = struct{}{}
	}
}

// ClearSelection unmarks all items in the pane.
func (ps *PaneState) ClearSelection() {
	ps.Selected = make(map[string]struct{})
}

// SelectAll marks all items in the current pane (except "..").
func (ps *PaneState) SelectAll() {
	if len(ps.Selected) == ps.CountSelectable() {
		ps.ClearSelection()
		return
	}
	ps.Selected = make(map[string]struct{})
	for _, item := range ps.Items {
		if !item.IsParent {
			ps.Selected[item.Path] = struct{}{}
		}
	}
}

// CountSelectable counts non-parent items in the directory listing.
func (ps *PaneState) CountSelectable() int {
	count := 0
	for _, item := range ps.Items {
		if !item.IsParent {
			count++
		}
	}
	return count
}

// MoveCursor moves the cursor relative to its current position, clamping within bounds.
func (ps *PaneState) MoveCursor(delta int, visibleRows int) {
	if len(ps.Items) == 0 {
		ps.Cursor = 0
		ps.ScrollOffset = 0
		return
	}

	ps.Cursor += delta
	if ps.Cursor < 0 {
		ps.Cursor = 0
	}
	if ps.Cursor >= len(ps.Items) {
		ps.Cursor = len(ps.Items) - 1
	}

	ps.AdjustScroll(visibleRows)
}

// AdjustScroll keeps the cursor within visible rows window.
func (ps *PaneState) AdjustScroll(visibleRows int) {
	if visibleRows <= 0 {
		return
	}

	if ps.Cursor < ps.ScrollOffset {
		ps.ScrollOffset = ps.Cursor
	} else if ps.Cursor >= ps.ScrollOffset+visibleRows {
		ps.ScrollOffset = ps.Cursor - visibleRows + 1
	}

	if ps.ScrollOffset < 0 {
		ps.ScrollOffset = 0
	}
}

// SFTPClientProvider is an interface for accessing or creating sftp clients.
type SFTPClientProvider interface {
	Client() *sftp.Client
}
