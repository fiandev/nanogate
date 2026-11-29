package registry

import (
	"fmt"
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
