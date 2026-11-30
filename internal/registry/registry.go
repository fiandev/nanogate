// Package registry aggregates and caches tools/resources/prompts from children
package registry

import (
	"slices"
	"strings"
	"sync"

	"github.com/fiandev/nanogate/internal/mcp"
)

type target struct {
	server   string
	original string
}

type serverEntry struct {
	namespacePrefix string
	caps            mcp.Capabilities
}

// ServerCapabilities is a detached server definition. Snapshot returns these so
// a caller can restore the previous registry state after a failed reload.
type ServerCapabilities struct {
	Name            string
	NamespacePrefix string
	Caps            mcp.Capabilities
}

// Registry caches capabilities per child server, resolves namespace collisions,
// and provides thread-safe reverse lookups for routing.
type Registry struct {
	mu      sync.RWMutex
	servers map[string]serverEntry

	// version is incremented on every mutation so callers can detect changes.
	version uint64

	tools     []mcp.Tool
	resources []mcp.Resource
	prompts   []mcp.Prompt

	toolIndex     map[string]target
	resourceIndex map[string]target
	promptIndex   map[string]target
}

// New creates an empty Registry.
func New() *Registry {
	return &Registry{
		servers:       make(map[string]serverEntry),
		toolIndex:     make(map[string]target),
		resourceIndex: make(map[string]target),
		promptIndex:   make(map[string]target),
	}
}

// SetServer caches or replaces the capabilities for server and rebuilds the
// merged, collision-free capability index.
func (r *Registry) SetServer(server, namespacePrefix string, caps mcp.Capabilities) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.servers[server] = serverEntry{
		namespacePrefix: namespacePrefix,
		caps:            cloneCapabilities(caps),
	}
	r.rebuildLocked()
	r.version++
}

// RemoveServer removes a server's cached capabilities and rebuilds the index.
func (r *Registry) RemoveServer(server string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.servers[server]; !ok {
		return
	}
	delete(r.servers, server)
	r.rebuildLocked()
	r.version++
}

// Snapshot returns detached server definitions in stable name order. Mutating
// the returned values (including nested slices) never affects the registry.
func (r *Registry) Snapshot() []ServerCapabilities {
	r.mu.RLock()
	defer r.mu.RUnlock()

	names := make([]string, 0, len(r.servers))
	for name := range r.servers {
		names = append(names, name)
	}
	slices.Sort(names)

	out := make([]ServerCapabilities, 0, len(names))
	for _, name := range names {
		entry := r.servers[name]
		out = append(out, ServerCapabilities{
			Name:            name,
			NamespacePrefix: entry.namespacePrefix,
			Caps:            cloneCapabilities(entry.caps),
		})
	}
	return out
}

// ReplaceAll atomically replaces the whole server set and rebuilds the merged
// capability index exactly once. Collisions are recomputed from scratch using
// the same deterministic namespacing as SetServer/RemoveServer.
func (r *Registry) ReplaceAll(servers []ServerCapabilities) {
	r.mu.Lock()
	defer r.mu.Unlock()

	next := make(map[string]serverEntry, len(servers))
	for _, s := range servers {
		next[s.Name] = serverEntry{
			namespacePrefix: s.NamespacePrefix,
			caps:            cloneCapabilities(s.Caps),
		}
	}
	r.servers = next
	r.rebuildLocked()
	r.version++
}

// Version returns the number of mutations applied to the registry.
func (r *Registry) Version() uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.version
}

// cloneCapabilities deep-copies capability slices so neither callers nor
// snapshots can mutate the registry's stored definitions after ingestion.
func cloneCapabilities(caps mcp.Capabilities) mcp.Capabilities {
	out := mcp.Capabilities{
		Tools:     slices.Clone(caps.Tools),
		Resources: slices.Clone(caps.Resources),
		Prompts:   slices.Clone(caps.Prompts),
	}
	for i := range out.Tools {
		out.Tools[i].InputSchema = slices.Clone(out.Tools[i].InputSchema)
	}
	for i := range out.Prompts {
		out.Prompts[i].Arguments = slices.Clone(out.Prompts[i].Arguments)
	}
	return out
}

// ListTools returns a copy of all cached, namespaced tools.
func (r *Registry) ListTools() []mcp.Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]mcp.Tool, len(r.tools))
	copy(out, r.tools)
	return out
}

// ListResources returns a copy of all cached, namespaced resources.
func (r *Registry) ListResources() []mcp.Resource {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]mcp.Resource, len(r.resources))
	copy(out, r.resources)
	return out
}

// ListPrompts returns a copy of all cached, namespaced prompts.
func (r *Registry) ListPrompts() []mcp.Prompt {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]mcp.Prompt, len(r.prompts))
	copy(out, r.prompts)
	return out
}

// ResolveTool maps an exposed tool name back to its owning server and original name.
func (r *Registry) ResolveTool(name string) (server, original string, ok bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	t, ok := r.toolIndex[name]
	return t.server, t.original, ok
}

// ResolveResource maps an exposed resource URI back to its owning server and original URI.
func (r *Registry) ResolveResource(uri string) (server, originalURI string, ok bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	t, ok := r.resourceIndex[uri]
	return t.server, t.original, ok
}

// ResolvePrompt maps an exposed prompt name back to its owning server and original name.
func (r *Registry) ResolvePrompt(name string) (server, original string, ok bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	t, ok := r.promptIndex[name]
	return t.server, t.original, ok
}

func formatPrefix(server, namespacePrefix string) string {
	p := namespacePrefix
	if p == "" {
		p = server
	}
	if !strings.HasSuffix(p, "_") {
		p += "_"
	}
	return p
}

func candidateKey(server, namespacePrefix, raw string) string {
	if namespacePrefix != "" {
		return formatPrefix(server, namespacePrefix) + raw
	}
	return raw
}

func (r *Registry) rebuildLocked() {
	names := make([]string, 0, len(r.servers))
	for name := range r.servers {
		names = append(names, name)
	}
	slices.Sort(names)

	toolCounts := make(map[string]int)
	resCounts := make(map[string]int)
	promptCounts := make(map[string]int)

	for _, srv := range names {
		entry := r.servers[srv]
		for _, t := range entry.caps.Tools {
			toolCounts[candidateKey(srv, entry.namespacePrefix, t.Name)]++
		}
		for _, res := range entry.caps.Resources {
			resCounts[candidateKey(srv, entry.namespacePrefix, res.URI)]++
		}
		for _, p := range entry.caps.Prompts {
			promptCounts[candidateKey(srv, entry.namespacePrefix, p.Name)]++
		}
	}

	r.tools = make([]mcp.Tool, 0)
	r.resources = make([]mcp.Resource, 0)
	r.prompts = make([]mcp.Prompt, 0)
	r.toolIndex = make(map[string]target)
	r.resourceIndex = make(map[string]target)
	r.promptIndex = make(map[string]target)

	for _, srv := range names {
		entry := r.servers[srv]
		for _, t := range entry.caps.Tools {
			cand := candidateKey(srv, entry.namespacePrefix, t.Name)
			exposed := cand
			if toolCounts[cand] > 1 {
				exposed = formatPrefix(srv, "") + t.Name
			}
			r.toolIndex[exposed] = target{server: srv, original: t.Name}
			t.Name = exposed
			r.tools = append(r.tools, t)
		}
		for _, res := range entry.caps.Resources {
			cand := candidateKey(srv, entry.namespacePrefix, res.URI)
			exposed := cand
			if resCounts[cand] > 1 {
				exposed = formatPrefix(srv, "") + res.URI
			}
			r.resourceIndex[exposed] = target{server: srv, original: res.URI}
			res.URI = exposed
			r.resources = append(r.resources, res)
		}
		for _, p := range entry.caps.Prompts {
			cand := candidateKey(srv, entry.namespacePrefix, p.Name)
			exposed := cand
			if promptCounts[cand] > 1 {
				exposed = formatPrefix(srv, "") + p.Name
			}
			r.promptIndex[exposed] = target{server: srv, original: p.Name}
			p.Name = exposed
			r.prompts = append(r.prompts, p)
		}
	}
}
