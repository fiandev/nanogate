package reload

import (
	"reflect"
	"testing"

	"github.com/fiandev/nanogate/internal/config"
)

func stdioServer(name, command string) config.Server {
	return config.Server{Name: name, Protocol: "stdio", Command: command}
}

func httpServer(name, url string) config.Server {
	return config.Server{Name: name, Protocol: "http", URL: url}
}

func makeConfig(servers ...config.Server) *config.Config {
	return &config.Config{MCPServers: servers}
}

func TestDiffConfigs(t *testing.T) {
	a := stdioServer("a", "echo-a")
	b := httpServer("b", "https://b.example/mcp")
	bChanged := b
	bChanged.AuthToken = "new-token"

	gw := config.Gateway{
		Protocol:     "http",
		Listen:       ":8080",
		AuthToken:    "gw-token",
		Optimization: config.Optimization{IdleTimeoutSeconds: 300},
	}
	gwChanged := gw
	gwChanged.Listen = ":9090"
	gwChanged.AuthToken = "rotated-gw-token"
	gwChanged.Optimization.IdleTimeoutSeconds = 60

	tests := []struct {
		name            string
		old             *config.Config
		next            *config.Config
		wantChanges     []Change
		wantUnchanged   []config.Server
		wantGatewayOnly bool
	}{
		{
			name:          "no-op",
			old:           makeConfig(a, b),
			next:          makeConfig(a, b),
			wantUnchanged: []config.Server{a, b},
		},
		{
			name:          "added",
			old:           makeConfig(a),
			next:          makeConfig(a, b),
			wantChanges:   []Change{{Kind: Added, Name: "b", After: b}},
			wantUnchanged: []config.Server{a},
		},
		{
			name:          "removed",
			old:           makeConfig(a, b),
			next:          makeConfig(a),
			wantChanges:   []Change{{Kind: Removed, Name: "b", Before: b}},
			wantUnchanged: []config.Server{a},
		},
		{
			name: "updated command",
			old:  makeConfig(a, b),
			next: makeConfig(stdioServer("a", "echo-changed"), b),
			wantChanges: []Change{{
				Kind:   Updated,
				Name:   "a",
				Before: a,
				After:  stdioServer("a", "echo-changed"),
			}},
			wantUnchanged: []config.Server{b},
		},
		{
			name:          "reordered is a no-op",
			old:           makeConfig(a, b),
			next:          makeConfig(b, a),
			wantUnchanged: []config.Server{b, a},
		},
		{
			name:            "gateway only",
			old:             &config.Config{Gateway: gw, MCPServers: []config.Server{a}},
			next:            &config.Config{Gateway: gwChanged, MCPServers: []config.Server{a}},
			wantUnchanged:   []config.Server{a},
			wantGatewayOnly: true,
		},
		{
			name: "changed env-expanded token",
			old:  makeConfig(b),
			next: makeConfig(bChanged),
			wantChanges: []Change{{
				Kind:   Updated,
				Name:   "b",
				Before: b,
				After:  bChanged,
			}},
		},
		{
			name:        "nil old adds all",
			next:        makeConfig(a),
			wantChanges: []Change{{Kind: Added, Name: "a", After: a}},
		},
		{
			name:        "nil next removes all",
			old:         makeConfig(a),
			wantChanges: []Change{{Kind: Removed, Name: "a", Before: a}},
		},
		{
			name:            "both nil",
			wantGatewayOnly: false,
		},
		{
			name:            "gateway and server changes together",
			old:             &config.Config{Gateway: gw, MCPServers: []config.Server{a}},
			next:            &config.Config{Gateway: gwChanged, MCPServers: []config.Server{}},
			wantChanges:     []Change{{Kind: Removed, Name: "a", Before: a}},
			wantGatewayOnly: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := DiffConfigs(tc.old, tc.next)
			if !reflect.DeepEqual(got.Changes, tc.wantChanges) {
				t.Fatalf("Changes = %+v, want %+v", got.Changes, tc.wantChanges)
			}
			if !reflect.DeepEqual(got.Unchanged, tc.wantUnchanged) {
				t.Fatalf("Unchanged = %+v, want %+v", got.Unchanged, tc.wantUnchanged)
			}
			if got.GatewayOnly != tc.wantGatewayOnly {
				t.Fatalf("GatewayOnly = %v, want %v", got.GatewayOnly, tc.wantGatewayOnly)
			}
			if got.HasServerChanges() != (len(tc.wantChanges) > 0) {
				t.Fatalf("HasServerChanges() = %v, want %v", got.HasServerChanges(), len(tc.wantChanges) > 0)
			}
		})
	}
}

func TestDiffConfigsInsensitiveToEnvValueChangeInSameServer(t *testing.T) {
	// Same bytes, different env value: still an Update, not a reorder artifact.
	before := config.Server{Name: "svc", Protocol: "stdio", Command: "echo", Env: map[string]string{"TOKEN": "old"}}
	after := config.Server{Name: "svc", Protocol: "stdio", Command: "echo", Env: map[string]string{"TOKEN": "new"}}
	d := DiffConfigs(makeConfig(before), makeConfig(after))
	want := []Change{{Kind: Updated, Name: "svc", Before: before, After: after}}
	if !reflect.DeepEqual(d.Changes, want) {
		t.Fatalf("Changes = %+v, want %+v", d.Changes, want)
	}
}
