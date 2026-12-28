package tunnel

import (
	"encoding/json"
	"fmt"
	"net"
)

type ConfigOptions struct {
	ProxyIP   string
	ProxyPort int
	SOCKS5UDP bool
	LogPath   string
}

func ResolveIPv4(host string) (string, error) {
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			return v4.String(), nil
		}
		return "", fmt.Errorf("not an IPv4 address: %s", host)
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return "", fmt.Errorf("cannot resolve %s: %w", host, err)
	}
	for _, ip := range ips {
		if v4 := ip.To4(); v4 != nil {
			return v4.String(), nil
		}
	}
	return "", fmt.Errorf("no IPv4 address for %s", host)
}

func BuildSingBoxConfig(opts ConfigOptions) ([]byte, error) {
	if net.ParseIP(opts.ProxyIP) == nil {
		return nil, fmt.Errorf("invalid proxy IP: %s", opts.ProxyIP)
	}
	if opts.ProxyPort < 1 || opts.ProxyPort > 65535 {
		return nil, fmt.Errorf("invalid proxy port: %d", opts.ProxyPort)
	}

	logCfg := map[string]any{
		"level":     "info",
		"timestamp": true,
	}
	if opts.LogPath != "" {
		logCfg["output"] = opts.LogPath
	}

	var proxyOutbound map[string]any
	if opts.SOCKS5UDP {
		proxyOutbound = map[string]any{
			"type":        "socks",
			"tag":         "proxy",
			"server":      opts.ProxyIP,
			"server_port": opts.ProxyPort,
			"version":     "5",
		}
	} else {
		proxyOutbound = map[string]any{
			"type":        "http",
			"tag":         "proxy",
			"server":      opts.ProxyIP,
			"server_port": opts.ProxyPort,
		}
	}

	rules := []map[string]any{
		{"action": "sniff"},
		{"protocol": "dns", "action": "hijack-dns"},
		{"ip_is_private": true, "outbound": "direct"},
		{"ip_cidr": []string{opts.ProxyIP + "/32"}, "outbound": "direct"},
		// Keep UDP/443 (QUIC) blocked so browsers and Discord stay on TCP/443.
		{"network": "udp", "port": []int{443}, "action": "reject"},
	}
	if !opts.SOCKS5UDP {
		rules = append(rules, map[string]any{
			"network": "udp",
			"action":  "reject",
		})
	}

	cfg := map[string]any{
		"log": logCfg,
		"dns": map[string]any{
			"servers": []map[string]any{
				{
					"tag":         "dns-remote",
					"type":        "tls",
					"server":      "1.1.1.1",
					"server_port": 853,
					"detour":      "proxy",
				},
				{
					"tag":  "dns-local",
					"type": "local",
				},
			},
			"final":    "dns-remote",
			"strategy": "ipv4_only",
		},
		"inbounds": []map[string]any{
			{
				"type":           "tun",
				"tag":            "tun-in",
				"interface_name": "SupsNetTun",
				"address":        []string{"172.19.0.1/30"},
				"auto_route":     true,
				"strict_route":   true,
				"stack":          "system",
			},
		},
		"outbounds": []map[string]any{
			proxyOutbound,
			{
				"type": "direct",
				"tag":  "direct",
			},
		},
		"route": map[string]any{
			"auto_detect_interface":   true,
			"default_domain_resolver": "dns-local",
			"final":                   "proxy",
			"rules":                   rules,
		},
	}

	return json.MarshalIndent(cfg, "", "  ")
}
