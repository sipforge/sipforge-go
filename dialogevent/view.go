package dialogevent

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/sipforge/sipforge-go/xmltree"
)

// View holds application-accepted typed dialog state for one subscription
// branch. Its zero value is empty. The caller serializes access and must
// not copy a View after use.
type View struct {
	rows       map[string]DialogInfo
	bytes      int
	version    uint32
	hasVersion bool
}

// ViewUpdate describes whether an application-accepted document changed
// the view and whether a partial version gap calls for a full refresh.
type ViewUpdate struct {
	Applied       bool
	RefreshNeeded bool
}

// Apply uses a valid document the application has accepted on this branch.
// Equal or older versions leave the view unchanged. A newer full document
// resets it. A newer partial document updates listed rows by ID. An input
// or capacity error keeps both the rows and their version unchanged.
func (v *View) Apply(document *Document) (ViewUpdate, error) {
	if v == nil || document == nil {
		return ViewUpdate{}, fmt.Errorf("%w: dialog view requires a document", ErrInvalidDocument)
	}
	data := document.Data()
	if data.State != "full" && data.State != "partial" {
		return ViewUpdate{}, fmt.Errorf("%w: dialog view requires a valid document", ErrInvalidDocument)
	}
	if v.hasVersion && data.Version <= v.version {
		return ViewUpdate{}, nil
	}
	count, size := v.viewSize(data)
	if count > xmltree.MaxInputElements || size > xmltree.MaxInputBytes {
		return ViewUpdate{}, xmltree.ErrLimit
	}
	if v.rows == nil || data.State == "full" {
		v.rows = make(map[string]DialogInfo, count)
	}
	for _, row := range data.Dialogs {
		// Decoded fields can be substrings of longer XML values. Keep only
		// the bytes the view counts toward its storage limit.
		for _, field := range dialogFields(&row) {
			*field = strings.Clone(*field)
		}
		v.rows[row.ID] = row
	}
	gap := v.hasVersion && data.Version-v.version > 1
	v.bytes, v.version, v.hasVersion = size, data.Version, true
	return ViewUpdate{Applied: true, RefreshNeeded: gap && data.State == "partial"}, nil
}

func (v *View) viewSize(data DocumentData) (count, size int) {
	if data.State == "partial" {
		count, size = len(v.rows), v.bytes
	}
	for _, row := range data.Dialogs {
		count++
		size += dialogInfoBytes(row)
		if data.State == "partial" {
			if prior, exists := v.rows[row.ID]; exists {
				count--
				size -= dialogInfoBytes(prior)
			}
		}
	}
	return count, size
}

func dialogInfoBytes(row DialogInfo) int {
	var size int
	for _, field := range dialogFields(&row) {
		size += len(*field)
	}
	return size
}

// Version reports the most recently applied version and whether a
// document has been applied.
func (v *View) Version() (uint32, bool) {
	if v == nil {
		return 0, false
	}
	return v.version, v.hasVersion
}

// Dialogs returns independent typed rows in ascending dialog ID order.
func (v *View) Dialogs() []DialogInfo {
	if v == nil {
		return nil
	}
	return slices.SortedFunc(maps.Values(v.rows), func(a, b DialogInfo) int {
		return cmp.Compare(a.ID, b.ID)
	})
}

// RemoveTerminated removes rows whose state is terminated. It leaves the
// document version in place.
func (v *View) RemoveTerminated() {
	if v == nil {
		return
	}
	for id, row := range v.rows {
		if row.State == "terminated" {
			delete(v.rows, id)
			v.bytes -= dialogInfoBytes(row)
		}
	}
}
