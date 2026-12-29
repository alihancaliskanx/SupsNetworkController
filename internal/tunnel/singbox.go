package tunnel

import (
	"encoding/json"
	"fmt"
	"net"
	"runtime"
)

const DefaultNoDPIPort = 12346

type ConfigOptions struct {
	SystemProxy     bool
	ProxyIP         string
	ProxyPort       int
	SOCKS5UDP       bool
	NoDPI           bool
	NoDPIPort       int
	SelfProcessName string
	LogPath         string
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
	if !opts.SystemProxy && !opts.NoDPI {
		return nil, fmt.Errorf("at least one of SystemProxy or NoDPI must be enabled")
	}
	if opts.SystemProxy {
		if net.ParseIP(opts.ProxyIP) == nil {
			return nil, fmt.Errorf("invalid proxy IP: %s", opts.ProxyIP)
		}
		if opts.ProxyPort < 1 || opts.ProxyPort > 65535 {
			return nil, fmt.Errorf("invalid proxy port: %d", opts.ProxyPort)
		}
	}
	if opts.NoDPI {
		if opts.NoDPIPort <= 0 {
			opts.NoDPIPort = DefaultNoDPIPort
		}
		if opts.SelfProcessName == "" {
			if runtime.GOOS == "windows" {
				opts.SelfProcessName = "SupsNetworkController.exe"
			} else {
				opts.SelfProcessName = "SupsNetworkController"
			}
		}
	}

	logCfg := map[string]any{
		"level":     "info",
		"timestamp": true,
	}
	if opts.LogPath != "" {
		logCfg["output"] = opts.LogPath
	}

	outbounds := []map[string]any{}
	if opts.SystemProxy {
		if opts.SOCKS5UDP {
			outbounds = append(outbounds, map[string]any{
				"type":        "socks",
				"tag":         "proxy",
				"server":      opts.ProxyIP,
				"server_port": opts.ProxyPort,
				"version":     "5",
			})
		} else {
			outbounds = append(outbounds, map[string]any{
				"type":        "http",
				"tag":         "proxy",
				"server":      opts.ProxyIP,
				"server_port": opts.ProxyPort,
			})
		}
	}
	if opts.NoDPI {
		outbounds = append(outbounds, map[string]any{
			"type":        "socks",
			"tag":         "nodpi",
			"server":      "127.0.0.1",
			"server_port": opts.NoDPIPort,
			"version":     "5",
		})
	}
	outbounds = append(outbounds, map[string]any{
		"type": "direct",
		"tag":  "direct",
	})

	rules := []map[string]any{
		{"action": "sniff"},
		{"protocol": "dns", "action": "hijack-dns"},
		{"ip_is_private": true, "outbound": "direct"},
	}
	if opts.SystemProxy {
		rules = append(rules, map[string]any{
			"ip_cidr":  []string{opts.ProxyIP + "/32"},
			"outbound": "direct",
		})
	}
	if opts.NoDPI {
		// Prevent the embedded NoDPI relay's own upstream dials from looping back.
		rules = append(rules,
			map[string]any{
				"process_name": []string{opts.SelfProcessName},
				"outbound":     "direct",
			},
			map[string]any{
				"network":  "tcp",
				"port":     []int{443},
				"outbound": "nodpi",
			},
		)
	}
	// Keep UDP/443 (QUIC) blocked so browsers and Discord stay on TCP/443.
	rules = append(rules, map[string]any{
		"network": "udp",
		"port":    []int{443},
		"action":  "reject",
	})
	if opts.SystemProxy && !opts.SOCKS5UDP {
		rules = append(rules, map[string]any{
			"network": "udp",
			"action":  "reject",
		})
	}

	routeFinal := "direct"
	dnsRemote := map[string]any{
		"tag":         "dns-remote",
		"type":        "tls",
		"server":      "1.1.1.1",
		"server_port": 853,
	}
	if opts.SystemProxy {
		dnsRemote["detour"] = "proxy"
		routeFinal = "proxy"
	}

	tunInbound := map[string]any{
		"type":         "tun",
		"tag":          "tun-in",
		"address":      []string{"172.19.0.1/30"},
		"auto_route":   true,
		"strict_route": true,
		"stack":        "system",
	}
	// macOS kernel only permits utun[0-9]+ interface names; omitting lets sing-box auto-assign one.
	if runtime.GOOS != "darwin" {
		tunInbound["interface_name"] = "SupsNetTun"
	}

	cfg := map[string]any{
		"log": logCfg,
		"dns": map[string]any{
			"servers": []map[string]any{
				dnsRemote,
				{
					"tag":  "dns-local",
					"type": "local",
				},
			},
			"final":    "dns-remote",
			"strategy": "ipv4_only",
		},
		"inbounds": []map[string]any{tunInbound},
		"outbounds": outbounds,
		"route": map[string]any{
			"auto_detect_interface":   true,
			"default_domain_resolver": "dns-local",
			"final":                   routeFinal,
			"rules":                   rules,
		},
	}

	return json.MarshalIndent(cfg, "", "  ")
}
