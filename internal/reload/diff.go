package reload

import (
	"reflect"

	"github.com/fiandev/nanogate/internal/config"
)

// ChangeKind classifies a server-level difference.
type ChangeKind uint8

const (
	Added ChangeKind = iota + 1
	Updated
	Removed
)

// Change is one server-level difference between two configs.
type Change struct {
	Kind   ChangeKind
	Name   string
	Before config.Server
	After  config.Server
}

// Diff is the result of comparing two configs.
type Diff struct {
	Changes     []Change
	Unchanged   []config.Server
	GatewayOnly bool
}

// HasServerChanges reports whether any server was added, updated or removed.
func (d Diff) HasServerChanges() bool { return len(d.Changes) > 0 }

// DiffConfigs compares servers by name, so reordering the slice is a no-op.
// Gateway differences are reported separately with GatewayOnly.
func DiffConfigs(old, next *config.Config) Diff {
	var d Diff
	var oldGW, nextGW config.Gateway
	if old != nil {
		oldGW = old.Gateway
	}
	if next != nil {
		nextGW = next.Gateway
	}
	d.GatewayOnly = !reflect.DeepEqual(oldGW, nextGW)

	oldByName := make(map[string]config.Server)
	if old != nil {
		for _, s := range old.MCPServers {
			oldByName[s.Name] = s
		}
	}
	nextByName := make(map[string]config.Server)
	if next != nil {
		for _, s := range next.MCPServers {
			nextByName[s.Name] = s
		}
	}

	// Preserve input order for deterministic results; names are unique after
	// config.Validate, so map lookups are unambiguous.
	if next != nil {
		for _, s := range next.MCPServers {
			before, existed := oldByName[s.Name]
			if !existed {
				d.Changes = append(d.Changes, Change{Kind: Added, Name: s.Name, After: s})
				continue
			}
			if !reflect.DeepEqual(before, s) {
				d.Changes = append(d.Changes, Change{Kind: Updated, Name: s.Name, Before: before, After: s})
				continue
			}
			d.Unchanged = append(d.Unchanged, s)
		}
	}
	if old != nil {
		for _, s := range old.MCPServers {
			if _, stillThere := nextByName[s.Name]; !stillThere {
				d.Changes = append(d.Changes, Change{Kind: Removed, Name: s.Name, Before: s})
			}
		}
	}
	return d
}
