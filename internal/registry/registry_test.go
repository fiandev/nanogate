package registry

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/fiandev/nanogate/internal/mcp"
)

func TestRegistryNamespacingAndResolve(t *testing.T) {
	type serverInput struct {
		name   string
		prefix string
		caps   mcp.Capabilities
	}
	type resolveCheck struct {
		exposed  string
		wantSrv  string
		wantOrig string
		wantOK   bool
	}

	tests := []struct {
		name           string
		servers        []serverInput
		wantTools      []string
		wantResources  []string
		wantPrompts    []string
		toolChecks     []resolveCheck
		resourceChecks []resolveCheck
		promptChecks   []resolveCheck
	}{
		{
			name: "no collision without prefix",
			servers: []serverInput{
				{
					name: "fs",
					caps: mcp.Capabilities{
						Tools:     []mcp.Tool{{Name: "read_file"}},
						Resources: []mcp.Resource{{URI: "file:///a.txt", Name: "a"}},
						Prompts:   []mcp.Prompt{{Name: "summarize"}},
					},
				},
				{
					name: "git",
					caps: mcp.Capabilities{
						Tools:     []mcp.Tool{{Name: "status"}},
						Resources: []mcp.Resource{{URI: "git://HEAD", Name: "head"}},
						Prompts:   []mcp.Prompt{{Name: "commit_msg"}},
					},
				},
			},
			wantTools:     []string{"read_file", "status"},
			wantResources: []string{"file:///a.txt", "git://HEAD"},
			wantPrompts:   []string{"summarize", "commit_msg"},
			toolChecks: []resolveCheck{
				{exposed: "read_file", wantSrv: "fs", wantOrig: "read_file", wantOK: true},
				{exposed: "status", wantSrv: "git", wantOrig: "status", wantOK: true},
				{exposed: "missing", wantOK: false},
			},
			resourceChecks: []resolveCheck{
				{exposed: "file:///a.txt", wantSrv: "fs", wantOrig: "file:///a.txt", wantOK: true},
				{exposed: "git://HEAD", wantSrv: "git", wantOrig: "git://HEAD", wantOK: true},
			},
			promptChecks: []resolveCheck{
				{exposed: "summarize", wantSrv: "fs", wantOrig: "summarize", wantOK: true},
				{exposed: "commit_msg", wantSrv: "git", wantOrig: "commit_msg", wantOK: true},
			},
		},
		{
			name: "collision auto-namespaces all colliding entries",
			servers: []serverInput{
				{
					name: "alpha",
					caps: mcp.Capabilities{
						Tools:     []mcp.Tool{{Name: "search"}, {Name: "unique_a"}},
						Resources: []mcp.Resource{{URI: "res://shared", Name: "s"}},
						Prompts:   []mcp.Prompt{{Name: "ask"}},
					},
				},
				{
					name: "beta",
					caps: mcp.Capabilities{
						Tools:     []mcp.Tool{{Name: "search"}, {Name: "unique_b"}},
						Resources: []mcp.Resource{{URI: "res://shared", Name: "s"}},
						Prompts:   []mcp.Prompt{{Name: "ask"}},
					},
				},
			},
			wantTools:     []string{"alpha_search", "unique_a", "beta_search", "unique_b"},
			wantResources: []string{"alpha_res://shared", "beta_res://shared"},
			wantPrompts:   []string{"alpha_ask", "beta_ask"},
			toolChecks: []resolveCheck{
				{exposed: "alpha_search", wantSrv: "alpha", wantOrig: "search", wantOK: true},
				{exposed: "beta_search", wantSrv: "beta", wantOrig: "search", wantOK: true},
				{exposed: "unique_a", wantSrv: "alpha", wantOrig: "unique_a", wantOK: true},
				{exposed: "search", wantOK: false},
			},
			resourceChecks: []resolveCheck{
				{exposed: "alpha_res://shared", wantSrv: "alpha", wantOrig: "res://shared", wantOK: true},
				{exposed: "beta_res://shared", wantSrv: "beta", wantOrig: "res://shared", wantOK: true},
			},
			promptChecks: []resolveCheck{
				{exposed: "alpha_ask", wantSrv: "alpha", wantOrig: "ask", wantOK: true},
				{exposed: "beta_ask", wantSrv: "beta", wantOrig: "ask", wantOK: true},
			},
		},
		{
			name: "explicit namespace_prefix without and with trailing underscore",
			servers: []serverInput{
				{
					name:   "github",
					prefix: "gh",
					caps: mcp.Capabilities{
						Tools: []mcp.Tool{{Name: "search"}},
					},
				},
				{
					name:   "gitlab",
					prefix: "gl_",
					caps: mcp.Capabilities{
						Tools: []mcp.Tool{{Name: "search"}},
					},
				},
				{
					name: "local",
					caps: mcp.Capabilities{
						Tools: []mcp.Tool{{Name: "search"}},
					},
				},
			},
			wantTools: []string{"gh_search", "gl_search", "search"},
			toolChecks: []resolveCheck{
				{exposed: "gh_search", wantSrv: "github", wantOrig: "search", wantOK: true},
				{exposed: "gl_search", wantSrv: "gitlab", wantOrig: "search", wantOK: true},
				{exposed: "search", wantSrv: "local", wantOrig: "search", wantOK: true},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reg := New()
			for _, s := range tc.servers {
				reg.SetServer(s.name, s.prefix, s.caps)
			}

			gotTools := reg.ListTools()
			if len(gotTools) != len(tc.wantTools) {
				t.Fatalf("ListTools() len = %d, want %d", len(gotTools), len(tc.wantTools))
			}
			for i, w := range tc.wantTools {
				if gotTools[i].Name != w {
					t.Errorf("tools[%d].Name = %q, want %q", i, gotTools[i].Name, w)
				}
			}

			gotRes := reg.ListResources()
			if len(gotRes) != len(tc.wantResources) {
				t.Fatalf("ListResources() len = %d, want %d", len(gotRes), len(tc.wantResources))
			}
			for i, w := range tc.wantResources {
				if gotRes[i].URI != w {
					t.Errorf("resources[%d].URI = %q, want %q", i, gotRes[i].URI, w)
				}
			}

			gotPrompts := reg.ListPrompts()
			if len(gotPrompts) != len(tc.wantPrompts) {
				t.Fatalf("ListPrompts() len = %d, want %d", len(gotPrompts), len(tc.wantPrompts))
			}
			for i, w := range tc.wantPrompts {
				if gotPrompts[i].Name != w {
					t.Errorf("prompts[%d].Name = %q, want %q", i, gotPrompts[i].Name, w)
				}
			}

			for _, chk := range tc.toolChecks {
				srv, orig, ok := reg.ResolveTool(chk.exposed)
				if ok != chk.wantOK || srv != chk.wantSrv || orig != chk.wantOrig {
					t.Errorf("ResolveTool(%q) = (%q, %q, %v), want (%q, %q, %v)",
						chk.exposed, srv, orig, ok, chk.wantSrv, chk.wantOrig, chk.wantOK)
				}
			}
			for _, chk := range tc.resourceChecks {
				srv, orig, ok := reg.ResolveResource(chk.exposed)
				if ok != chk.wantOK || srv != chk.wantSrv || orig != chk.wantOrig {
					t.Errorf("ResolveResource(%q) = (%q, %q, %v), want (%q, %q, %v)",
						chk.exposed, srv, orig, ok, chk.wantSrv, chk.wantOrig, chk.wantOK)
				}
			}
			for _, chk := range tc.promptChecks {
				srv, orig, ok := reg.ResolvePrompt(chk.exposed)
				if ok != chk.wantOK || srv != chk.wantSrv || orig != chk.wantOrig {
					t.Errorf("ResolvePrompt(%q) = (%q, %q, %v), want (%q, %q, %v)",
						chk.exposed, srv, orig, ok, chk.wantSrv, chk.wantOrig, chk.wantOK)
				}
			}
		})
	}
}

func TestRegistryRemoveServer(t *testing.T) {
	reg := New()
	reg.SetServer("a", "", mcp.Capabilities{Tools: []mcp.Tool{{Name: "ping"}}})
	reg.SetServer("b", "", mcp.Capabilities{Tools: []mcp.Tool{{Name: "ping"}}})

	if _, _, ok := reg.ResolveTool("a_ping"); !ok {
		t.Fatal("expected a_ping before removal")
	}

	reg.RemoveServer("a")

	if _, _, ok := reg.ResolveTool("a_ping"); ok {
		t.Fatal("expected a_ping to be removed")
	}
	srv, orig, ok := reg.ResolveTool("ping")
	if !ok || srv != "b" || orig != "ping" {
		t.Fatalf("ResolveTool(ping) = (%q, %q, %v), want (b, ping, true)", srv, orig, ok)
	}
}

func TestRegistryConcurrency(t *testing.T) {
	reg := New()
	var wg sync.WaitGroup

	for i := range 20 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			srv := fmt.Sprintf("srv%d", id%5)
			reg.SetServer(srv, "", mcp.Capabilities{
				Tools:     []mcp.Tool{{Name: "shared"}, {Name: fmt.Sprintf("t%d", id)}},
				Resources: []mcp.Resource{{URI: fmt.Sprintf("res://%d", id), Name: "r"}},
				Prompts:   []mcp.Prompt{{Name: fmt.Sprintf("p%d", id)}},
			})
			_ = reg.ListTools()
			_ = reg.ListResources()
			_ = reg.ListPrompts()
			_, _, _ = reg.ResolveTool("srv0_shared")
		}(i)
	}
	wg.Wait()
}

// Helpers shared by the snapshot/replace tests.

func serverCaps(name, prefix string, tools, resources, prompts []string) ServerCapabilities {
	out := ServerCapabilities{Name: name, NamespacePrefix: prefix}
	for _, n := range tools {
		out.Caps.Tools = append(out.Caps.Tools, mcp.Tool{Name: n})
	}
	for _, uri := range resources {
		out.Caps.Resources = append(out.Caps.Resources, mcp.Resource{URI: uri, Name: uri})
	}
	for _, n := range prompts {
		out.Caps.Prompts = append(out.Caps.Prompts, mcp.Prompt{Name: n})
	}
	return out
}

func exposedNames(reg *Registry) (tools, resources, prompts []string) {
	for _, t := range reg.ListTools() {
		tools = append(tools, t.Name)
	}
	for _, res := range reg.ListResources() {
		resources = append(resources, res.URI)
	}
	for _, p := range reg.ListPrompts() {
		prompts = append(prompts, p.Name)
	}
	return tools, resources, prompts
}

func assertNames(t *testing.T, kind string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %v, want %v", kind, got, want)
	}
}

type expectResolve struct {
	exposed  string
	server   string
	original string
	ok       bool
}

func assertResolves(t *testing.T, resolve func(string) (string, string, bool), checks []expectResolve) {
	t.Helper()
	for _, chk := range checks {
		server, original, ok := resolve(chk.exposed)
		if ok != chk.ok || server != chk.server || original != chk.original {
			t.Errorf("resolve(%q) = (%q, %q, %v), want (%q, %q, %v)",
				chk.exposed, server, original, ok, chk.server, chk.original, chk.ok)
		}
	}
}

func TestRegistryReplaceAll(t *testing.T) {
	alpha := serverCaps("alpha", "", []string{"search", "ping"}, []string{"res://shared"}, []string{"ask"})
	beta := serverCaps("beta", "", []string{"search"}, []string{"res://shared"}, []string{"ask"})

	tests := []struct {
		name          string
		initial       []ServerCapabilities
		replace       []ServerCapabilities
		wantTools     []string
		wantResources []string
		wantPrompts   []string
		sameAsBefore  bool
		toolChecks    []expectResolve
		resChecks     []expectResolve
		promptChecks  []expectResolve
	}{
		{
			name:          "identical snapshot preserves exact exposed names",
			initial:       []ServerCapabilities{alpha, beta},
			replace:       []ServerCapabilities{alpha, beta},
			wantTools:     []string{"alpha_search", "ping", "beta_search"},
			wantResources: []string{"alpha_res://shared", "beta_res://shared"},
			wantPrompts:   []string{"alpha_ask", "beta_ask"},
			sameAsBefore:  true,
			toolChecks: []expectResolve{
				{exposed: "alpha_search", server: "alpha", original: "search", ok: true},
				{exposed: "ping", server: "alpha", original: "ping", ok: true},
				{exposed: "beta_search", server: "beta", original: "search", ok: true},
				{exposed: "search", ok: false},
			},
			resChecks: []expectResolve{
				{exposed: "alpha_res://shared", server: "alpha", original: "res://shared", ok: true},
				{exposed: "beta_res://shared", server: "beta", original: "res://shared", ok: true},
			},
			promptChecks: []expectResolve{
				{exposed: "alpha_ask", server: "alpha", original: "ask", ok: true},
				{exposed: "beta_ask", server: "beta", original: "ask", ok: true},
			},
		},
		{
			name:          "added collision recomputes names, unaffected server keeps its name",
			initial:       []ServerCapabilities{alpha},
			replace:       []ServerCapabilities{alpha, beta},
			wantTools:     []string{"alpha_search", "ping", "beta_search"},
			wantResources: []string{"alpha_res://shared", "beta_res://shared"},
			wantPrompts:   []string{"alpha_ask", "beta_ask"},
			toolChecks: []expectResolve{
				{exposed: "alpha_search", server: "alpha", original: "search", ok: true},
				{exposed: "ping", server: "alpha", original: "ping", ok: true},
				{exposed: "beta_search", server: "beta", original: "search", ok: true},
				{exposed: "search", ok: false},
			},
		},
		{
			name:          "removed collision restores plain names",
			initial:       []ServerCapabilities{alpha, beta},
			replace:       []ServerCapabilities{beta},
			wantTools:     []string{"search"},
			wantResources: []string{"res://shared"},
			wantPrompts:   []string{"ask"},
			toolChecks: []expectResolve{
				{exposed: "search", server: "beta", original: "search", ok: true},
				{exposed: "alpha_search", ok: false},
				{exposed: "ping", ok: false},
			},
			resChecks: []expectResolve{
				{exposed: "res://shared", server: "beta", original: "res://shared", ok: true},
				{exposed: "alpha_res://shared", ok: false},
			},
			promptChecks: []expectResolve{
				{exposed: "ask", server: "beta", original: "ask", ok: true},
				{exposed: "alpha_ask", ok: false},
			},
		},
		{
			name: "explicit prefixes stay stable when a new server is added",
			initial: []ServerCapabilities{
				serverCaps("github", "gh", []string{"search"}, nil, nil),
				serverCaps("gitlab", "gl_", []string{"search"}, nil, nil),
			},
			replace: []ServerCapabilities{
				serverCaps("github", "gh", []string{"search"}, nil, nil),
				serverCaps("gitlab", "gl_", []string{"search"}, nil, nil),
				serverCaps("local", "", []string{"search"}, nil, nil),
			},
			wantTools: []string{"gh_search", "gl_search", "search"},
			toolChecks: []expectResolve{
				{exposed: "gh_search", server: "github", original: "search", ok: true},
				{exposed: "gl_search", server: "gitlab", original: "search", ok: true},
				{exposed: "search", server: "local", original: "search", ok: true},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reg := New()
			for _, s := range tc.initial {
				reg.SetServer(s.Name, s.NamespacePrefix, s.Caps)
			}
			beforeTools, beforeRes, beforePrompts := exposedNames(reg)

			reg.ReplaceAll(tc.replace)

			gotTools, gotRes, gotPrompts := exposedNames(reg)
			assertNames(t, "tools", gotTools, tc.wantTools)
			assertNames(t, "resources", gotRes, tc.wantResources)
			assertNames(t, "prompts", gotPrompts, tc.wantPrompts)
			if tc.sameAsBefore {
				assertNames(t, "tools before/after", gotTools, beforeTools)
				assertNames(t, "resources before/after", gotRes, beforeRes)
				assertNames(t, "prompts before/after", gotPrompts, beforePrompts)
			}
			assertResolves(t, reg.ResolveTool, tc.toolChecks)
			assertResolves(t, reg.ResolveResource, tc.resChecks)
			assertResolves(t, reg.ResolvePrompt, tc.promptChecks)
		})
	}
}

func TestRegistrySnapshotDetached(t *testing.T) {
	caps := func() mcp.Capabilities {
		return mcp.Capabilities{
			Tools: []mcp.Tool{{
				Name:        "ping",
				InputSchema: json.RawMessage(`{"type":"object"}`),
			}},
			Resources: []mcp.Resource{{URI: "res://a", Name: "a"}},
			Prompts: []mcp.Prompt{{
				Name:      "ask",
				Arguments: []mcp.PromptArgument{{Name: "q", Description: "query"}},
			}},
		}
	}

	tests := []struct {
		name   string
		mutate func([]ServerCapabilities)
	}{
		{"server name", func(s []ServerCapabilities) { s[0].Name = "other" }},
		{"namespace prefix", func(s []ServerCapabilities) { s[0].NamespacePrefix = "changed" }},
		{"tool name", func(s []ServerCapabilities) { s[0].Caps.Tools[0].Name = "mutated" }},
		{"tool schema bytes", func(s []ServerCapabilities) { s[0].Caps.Tools[0].InputSchema[0] = 'X' }},
		{"resource uri", func(s []ServerCapabilities) { s[0].Caps.Resources[0].URI = "res://mutated" }},
		{"prompt name", func(s []ServerCapabilities) { s[0].Caps.Prompts[0].Name = "mutated" }},
		{"prompt arguments", func(s []ServerCapabilities) { s[0].Caps.Prompts[0].Arguments[0].Name = "mutated" }},
		{"whole capability slice", func(s []ServerCapabilities) {
			s[0].Caps.Tools = []mcp.Tool{{Name: "replaced"}}
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reg := New()
			input := caps()
			reg.SetServer("alpha", "a", input)

			// Mutating the caller's input after SetServer must not change the registry.
			input.Tools[0].Name = "input-mutated"

			before := reg.Snapshot()
			mutated := reg.Snapshot()
			tc.mutate(mutated)

			if got := reg.Snapshot(); !reflect.DeepEqual(got, before) {
				t.Errorf("registry changed after mutating snapshot: got %+v, want %+v", got, before)
			}
			assertNames(t, "tools", func() []string {
				tools, _, _ := exposedNames(reg)
				return tools
			}(), []string{"a_ping"})
			if _, _, ok := reg.ResolveTool("a_ping"); !ok {
				t.Error("ResolveTool(a_ping) failed after snapshot mutation")
			}

			// A snapshot taken before a failed reload can restore the registry.
			reg.ReplaceAll([]ServerCapabilities{
				serverCaps("bad", "", []string{"bad"}, nil, nil),
			})
			reg.ReplaceAll(before)
			if got := reg.Snapshot(); !reflect.DeepEqual(got, before) {
				t.Errorf("restore from snapshot failed: got %+v, want %+v", got, before)
			}
		})
	}
}

func TestRegistryVersion(t *testing.T) {
	tests := []struct {
		name string
		ops  []func(*Registry)
		want uint64
	}{
		{name: "new registry", want: 0},
		{
			name: "SetServer",
			ops:  []func(*Registry){func(r *Registry) { r.SetServer("a", "", mcp.Capabilities{}) }},
			want: 1,
		},
		{
			name: "SetServer twice",
			ops: []func(*Registry){
				func(r *Registry) { r.SetServer("a", "", mcp.Capabilities{}) },
				func(r *Registry) { r.SetServer("a", "", mcp.Capabilities{}) },
			},
			want: 2,
		},
		{
			name: "RemoveServer existing",
			ops: []func(*Registry){
				func(r *Registry) { r.SetServer("a", "", mcp.Capabilities{}) },
				func(r *Registry) { r.RemoveServer("a") },
			},
			want: 2,
		},
		{
			name: "RemoveServer missing is a no-op",
			ops: []func(*Registry){
				func(r *Registry) { r.SetServer("a", "", mcp.Capabilities{}) },
				func(r *Registry) { r.RemoveServer("missing") },
			},
			want: 1,
		},
		{
			name: "ReplaceAll",
			ops: []func(*Registry){
				func(r *Registry) { r.ReplaceAll([]ServerCapabilities{serverCaps("a", "", []string{"t"}, nil, nil)}) },
			},
			want: 1,
		},
		{
			name: "mixed mutations",
			ops: []func(*Registry){
				func(r *Registry) { r.SetServer("a", "", mcp.Capabilities{}) },
				func(r *Registry) { r.ReplaceAll([]ServerCapabilities{serverCaps("b", "", []string{"t"}, nil, nil)}) },
				func(r *Registry) { r.RemoveServer("b") },
				func(r *Registry) { r.SetServer("c", "", mcp.Capabilities{}) },
			},
			want: 4,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reg := New()
			last := reg.Version()
			for _, op := range tc.ops {
				op(reg)
				v := reg.Version()
				if v < last {
					t.Errorf("Version went backwards: %d -> %d", last, v)
				}
				last = v
			}
			if got := reg.Version(); got != tc.want {
				t.Errorf("Version() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestRegistryReplaceAllConcurrentReaders(t *testing.T) {
	setA := []ServerCapabilities{
		serverCaps("alpha", "", []string{"search"}, []string{"res://shared"}, []string{"ask"}),
		serverCaps("beta", "", []string{"search"}, []string{"res://shared"}, []string{"ask"}),
	}
	setB := []ServerCapabilities{
		serverCaps("alpha", "a", []string{"search"}, []string{"res://other"}, []string{"ask"}),
		serverCaps("gamma", "", []string{"unique"}, []string{"res://shared"}, []string{"other"}),
	}
	reg := New()
	reg.ReplaceAll(setA)

	const readers = 8
	const writers = 4
	const iterations = 200

	start := make(chan struct{})
	var wg sync.WaitGroup
	for range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range iterations {
				_ = reg.ListTools()
				_ = reg.ListResources()
				_ = reg.ListPrompts()
				_, _, _ = reg.ResolveTool("alpha_search")
				_, _, _ = reg.ResolveTool("search")
				_, _, _ = reg.ResolveResource("res://shared")
				_, _, _ = reg.ResolvePrompt("ask")
				_ = reg.Snapshot()
				_ = reg.Version()
			}
		}()
	}
	for id := range writers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-start
			for i := range iterations {
				if (id+i)%2 == 0 {
					reg.ReplaceAll(setA)
				} else {
					reg.ReplaceAll(setB)
				}
			}
		}(id)
	}
	close(start)
	wg.Wait()

	if got, want := reg.Version(), uint64(1+writers*iterations); got != want {
		t.Errorf("Version() = %d, want %d", got, want)
	}
}
