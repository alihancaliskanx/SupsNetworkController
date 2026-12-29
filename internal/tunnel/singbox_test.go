package tunnel

import (
	"encoding/json"
	"testing"
)

func TestBuildSingBoxConfig(t *testing.T) {
	cases := []struct {
		name      string
		opts      ConfigOptions
		wantFinal string
		wantOuts  int
	}{
		{
			name: "proxy-http-only",
			opts: ConfigOptions{
				SystemProxy: true,
				ProxyIP:     "192.168.49.1",
				ProxyPort:   8000,
				SOCKS5UDP:   false,
				NoDPI:       false,
			},
			wantFinal: "proxy",
			wantOuts:  2,
		},
		{
			name: "proxy-socks5-with-nodpi",
			opts: ConfigOptions{
				SystemProxy:     true,
				ProxyIP:         "192.168.49.1",
				ProxyPort:       8000,
				SOCKS5UDP:       true,
				NoDPI:           true,
				SelfProcessName: "SupsNetworkController.exe",
			},
			wantFinal: "proxy",
			wantOuts:  3,
		},
		{
			name: "normal-with-nodpi",
			opts: ConfigOptions{
				SystemProxy:     false,
				NoDPI:           true,
				SelfProcessName: "SupsNetworkController.exe",
			},
			wantFinal: "direct",
			wantOuts:  2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := BuildSingBoxConfig(tc.opts)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			var doc map[string]any
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatalf("invalid json: %v", err)
			}
			outs := doc["outbounds"].([]any)
			if len(outs) != tc.wantOuts {
				t.Fatalf("expected %d outbounds, got %d", tc.wantOuts, len(outs))
			}
			route := doc["route"].(map[string]any)
			if route["final"] != tc.wantFinal {
				t.Fatalf("expected route.final=%s, got %v", tc.wantFinal, route["final"])
			}
			dns := doc["dns"].(map[string]any)
			dnsRemote := dns["servers"].([]any)[0].(map[string]any)
			_, hasDetour := dnsRemote["detour"]
			if tc.opts.SystemProxy && !hasDetour {
				t.Fatal("expected dns-remote detour when SystemProxy is true")
			}
			if !tc.opts.SystemProxy && hasDetour {
				t.Fatalf("unexpected dns-remote detour when SystemProxy is false: %v", dnsRemote["detour"])
			}
		})
	}

	if _, err := BuildSingBoxConfig(ConfigOptions{}); err == nil {
		t.Fatal("expected error when both SystemProxy and NoDPI are false")
	}
}
