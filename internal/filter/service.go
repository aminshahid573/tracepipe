package filter

import (
	"slices"
	"sort"
	"strings"

	"github.com/aminshahid573/tracepipe/internal/parser"
)

// ServiceFilter filters log entries by normalized service name (Entry.Service).
//
// Matching semantics:
//   - Zero value / AllServices(): inactive (Active() == false); matches every
//     entry, including entries with an empty Service (for example, raw non-JSON
//     lines or JSON records without a service alias).
//   - Active() == true (one or more service names selected): matches only
//     entries whose Entry.Service exactly equals one of the selected service
//     names. Entries with an empty Service are excluded.
//
// ServiceFilter is immutable after construction and safe to copy by value.
type ServiceFilter struct {
	// names holds the canonical sorted, deduplicated non-empty service names.
	names []string
	// set is populated for O(1) lookup when len(names) > 1.
	set map[string]struct{}
}

// AllServices returns an inactive ServiceFilter matching all entries.
func AllServices() ServiceFilter {
	return ServiceFilter{}
}

// NewServiceFilter constructs an immutable ServiceFilter selecting the given
// non-empty service names. Empty strings are ignored and duplicates are
// deduplicated. If no non-empty names remain, AllServices() is returned.
func NewServiceFilter(names ...string) ServiceFilter {
	if len(names) == 0 {
		return ServiceFilter{}
	}
	seen := make(map[string]struct{}, len(names))
	clean := make([]string, 0, len(names))
	for _, n := range names {
		if n == "" {
			continue
		}
		if _, dup := seen[n]; dup {
			continue
		}
		seen[n] = struct{}{}
		clean = append(clean, n)
	}
	if len(clean) == 0 {
		return ServiceFilter{}
	}
	sort.Strings(clean)
	var set map[string]struct{}
	if len(clean) > 1 {
		set = seen
	}
	return ServiceFilter{
		names: clean,
		set:   set,
	}
}

// Active reports whether at least one service filter is selected.
func (f ServiceFilter) Active() bool {
	return len(f.names) > 0
}

// Len returns the number of selected service names (0 when inactive).
func (f ServiceFilter) Len() int {
	return len(f.names)
}

// Contains reports whether name is in the active service selection.
// Returns false when f is inactive or name is empty.
func (f ServiceFilter) Contains(name string) bool {
	if name == "" || len(f.names) == 0 {
		return false
	}
	if len(f.names) == 1 {
		return f.names[0] == name
	}
	_, ok := f.set[name]
	return ok
}

// Services returns a defensive copy of the selected service names in sorted
// order, or nil when inactive.
func (f ServiceFilter) Services() []string {
	if len(f.names) == 0 {
		return nil
	}
	out := make([]string, len(f.names))
	copy(out, f.names)
	return out
}

// Equal reports whether f and other select the exact same set of services.
func (f ServiceFilter) Equal(other ServiceFilter) bool {
	return slices.Equal(f.names, other.names)
}

// MatchEntry implements Matcher.
//
// When Active() is false, MatchEntry returns true for every entry including
// entries with an empty Service. When Active() is true, MatchEntry returns
// true only if entry.Service is non-empty and matches one of the selected
// service names; entries with an empty Service are excluded.
func (f ServiceFilter) MatchEntry(entry parser.Entry) bool {
	if !f.Active() {
		return true
	}
	if entry.Service == "" {
		return false
	}
	return f.Contains(entry.Service)
}

// String returns a concise textual summary of the active service filter, or ""
// when inactive.
func (f ServiceFilter) String() string {
	if !f.Active() {
		return ""
	}
	return "svc:" + strings.Join(f.names, ",")
}
