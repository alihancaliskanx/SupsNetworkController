package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/sups/SupsNetworkController/internal/config"
	"github.com/sups/SupsNetworkController/internal/probe"
	"github.com/sups/SupsNetworkController/internal/tunnel"
)

const usageText = `SupsNetworkController - system-wide proxy tunnel for Windows (via sing-box + WinTun)

Usage:
  SupsNetworkController addr [host:port]       show or set the proxy address
  SupsNetworkController system proxy|normal    route all traffic through proxy, or direct
  SupsNetworkController status [--json]        show current tunnel and proxy status
  SupsNetworkController help                   show this help
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usageText)
		os.Exit(1)
	}

	store, err := config.OpenDefault()
	if err != nil {
		die(err.Error())
	}
	mgr, err := tunnel.NewManager()
	if err != nil {
		die(err.Error())
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	switch cmd {
	case "addr":
		cmdAddr(store, mgr, args)
	case "system":
		cmdSystem(store, mgr, args)
	case "status":
		cmdStatus(store, mgr, args)
	case "-h", "--help", "help":
		fmt.Print(usageText)
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n%s", cmd, usageText)
		os.Exit(1)
	}
}

func cmdAddr(store *config.Store, mgr *tunnel.Manager, args []string) {
	if len(args) == 0 {
		if a := store.Get(config.KeyProxyAddr); a != "" {
			fmt.Println(a)
		}
		return
	}
	addr := args[0]
	if !config.ValidAddr(addr) {
		die("not a host:port address: %s", addr)
	}

	_, up := mgr.ReadState()
	if store.Get(config.KeySystem) == "proxy" && up {
		if !probe.Reachable(addr, probe.DefaultTimeout) {
			die("proxy is not answering at %s; address unchanged", addr)
		}
		if _, err := mgr.Up(addr); err != nil {
			die("%v", err)
		}
	}

	if err := store.Set(config.KeyProxyAddr, addr); err != nil {
		die("failed to save config: %v", err)
	}
	ok("proxy address -> %s", addr)
}

func cmdSystem(store *config.Store, mgr *tunnel.Manager, args []string) {
	if len(args) < 1 {
		die("system takes normal or proxy")
	}
	switch args[0] {
	case "proxy":
		addr := store.Get(config.KeyProxyAddr)
		if !config.ValidAddr(addr) {
			die("no proxy address: SupsNetworkController addr host:port")
		}
		if err := store.Set(config.KeySystem, "proxy"); err != nil {
			die("failed to save config: %v", err)
		}
		if !probe.Reachable(addr, probe.DefaultTimeout) {
			_ = mgr.Down()
			warn("system -> proxy (waiting for %s)", addr)
			return
		}
		st, err := mgr.Up(addr)
		if err != nil {
			die("%v", err)
		}
		mode := "HTTP"
		if st.UDP {
			mode = "SOCKS5+UDP"
		}
		ok("system -> proxy (%s, %s, pid %d)", addr, mode, st.PID)

	case "normal":
		if err := mgr.Down(); err != nil {
			die("%v", err)
		}
		if err := store.Set(config.KeySystem, "normal"); err != nil {
			die("failed to save config: %v", err)
		}
		ok("system -> normal")

	default:
		die("system takes normal or proxy")
	}
}

type statusJSON struct {
	Addr           string `json:"addr"`
	ProxyReachable bool   `json:"proxy_reachable"`
	System         struct {
		Want   string `json:"want"`
		Tunnel bool   `json:"tunnel"`
		Scheme string `json:"scheme,omitempty"`
		UDP    bool   `json:"udp"`
		PID    int    `json:"pid,omitempty"`
	} `json:"system"`
	Deps struct {
		SingBox string `json:"sing_box"`
		Wintun  bool   `json:"wintun"`
	} `json:"deps"`
}

func cmdStatus(store *config.Store, mgr *tunnel.Manager, args []string) {
	addr := store.Get(config.KeyProxyAddr)
	want := store.Get(config.KeySystem)
	if want == "" {
		want = "normal"
	}
	reach := config.ValidAddr(addr) && probe.Reachable(addr, probe.DefaultTimeout)
	st, up := mgr.ReadState()

	if len(args) > 0 && args[0] == "--json" {
		var out statusJSON
		out.Addr = addr
		out.ProxyReachable = reach
		out.System.Want = want
		out.System.Tunnel = up
		if up {
			out.System.Scheme = st.Scheme
			out.System.UDP = st.UDP
			out.System.PID = st.PID
		}
		out.Deps.SingBox = mgr.SingBoxBin
		out.Deps.Wintun = mgr.WintunPresent()
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		return
	}

	if addr == "" {
		fmt.Println("Proxy address: not set")
	} else {
		fmt.Printf("Proxy address: %s\n", addr)
		if reach {
			ok("proxy answers")
		} else {
			off("proxy does not answer")
		}
	}

	fmt.Printf("System: %s\n", want)
	if up {
		if want == "proxy" {
			ok("tunnel up (pid %d)", st.PID)
		} else {
			warn("tunnel up (pid %d), but system mode is %s", st.PID, want)
		}
		if st.UDP {
			ok("UDP tunnel (SOCKS5)")
		} else {
			off("UDP tunnel off (HTTP-only)")
		}
		ok("DNS over TLS (1.1.1.1)")
	} else {
		if want == "normal" {
			ok("tunnel down")
		} else {
			warn("tunnel down, but system mode is %s", want)
		}
	}

	if mgr.SingBoxBin == "" {
		off("sing-box binary not found")
	}
	if !mgr.WintunPresent() {
		off("wintun.dll not found")
	}
}

func ok(format string, args ...any)   { fmt.Printf("  [+] "+format+"\n", args...) }
func off(format string, args ...any)  { fmt.Printf("  [-] "+format+"\n", args...) }
func warn(format string, args ...any) { fmt.Printf("  [!] "+format+"\n", args...) }
func die(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "error: "+format+"\n", args...)
	os.Exit(1)
}
