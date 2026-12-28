package tunnel

import (
	"encoding/json"
	"testing"
)

func TestBuildSingBoxConfig(t *testing.T) {
	for _, udp := range []bool{false, true} {
		raw, err := BuildSingBoxConfig(ConfigOptions{
			ProxyIP:   "192.168.49.1",
			ProxyPort: 8000,
			SOCKS5UDP: udp,
			LogPath:   "sing-box.log",
		})
		if err != nil {
			t.Fatalf("udp=%v: %v", udp, err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("udp=%v: invalid json: %v", udp, err)
		}

		outbounds := doc["outbounds"].([]any)
		proxyOut := outbounds[0].(map[string]any)
		wantType := "http"
		if udp {
			wantType = "socks"
		}
		if proxyOut["type"] != wantType {
			t.Fatalf("udp=%v: expected outbound type %s, got %v", udp, wantType, proxyOut["type"])
		}

		route := doc["route"].(map[string]any)
		rules := route["rules"].([]any)
		wantRules := 6
		if udp {
			wantRules = 5
		}
		if len(rules) != wantRules {
			t.Fatalf("udp=%v: expected %d route rules, got %d", udp, wantRules, len(rules))
		}
	}
}
