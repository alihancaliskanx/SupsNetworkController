package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/sups/SupsNetworkController/internal/config"
	"github.com/sups/SupsNetworkController/internal/nodpi"
	"github.com/sups/SupsNetworkController/internal/probe"
	"github.com/sups/SupsNetworkController/internal/tunnel"
)

const usageText = `SupsNetworkController - system-wide proxy tunnel and NoDPI for Windows

Usage:
  SupsNetworkController addr [host:port]       show or set the proxy address
  SupsNetworkController system proxy|normal    route all traffic through proxy, or direct
  SupsNetworkController nodpi on|off           TLS-split DPI bypass (Discord + auto-learn)
  SupsNetworkController status [--json]        show current tunnel, NoDPI, and proxy status
  SupsNetworkController help                   show this help
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usageText)
		os.Exit(1)
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	if cmd == "_nodpi-relay" {
		cmdNoDPIRelay(args)
		return
	}

	store, err := config.OpenDefault()
	if err != nil {
		die(err.Error())
	}
	mgr, err := tunnel.NewManager()
	if err != nil {
		die(err.Error())
	}

	switch cmd {
	case "addr":
		cmdAddr(store, mgr, args)
	case "system":
		cmdSystem(store, mgr, args)
	case "nodpi":
		cmdNoDPI(store, mgr, args)
	case "status":
		cmdStatus(store, mgr, args)
	case "-h", "--help", "help":
		fmt.Print(usageText)
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n%s", cmd, usageText)
		os.Exit(1)
	}
}

func cmdNoDPIRelay(args []string) {
	fs := flag.NewFlagSet("_nodpi-relay", flag.ExitOnError)
	listen := fs.String("listen", nodpi.DefaultListenAddr, "listen address")
	upstream := fs.String("upstream", "", "upstream proxy URL")
	logPath := fs.String("log", "", "log file path")
	_ = fs.Parse(args)

	r := nodpi.NewRelay(*listen, *upstream)
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			die("failed to open nodpi log: %v", err)
		}
		defer f.Close()
		r.Logger = log.New(f, "", log.LstdFlags)
	}
	if err := r.ListenAndServe(); err != nil {
		if r.Logger != nil {
			r.Logger.Printf("relay error: %v", err)
		}
		die("nodpi relay failed: %v", err)
	}
}

func wantNoDPI(store *config.Store) bool {
	return store.Get(config.KeyNoDPI) == "on"
}

func wantSystemProxy(store *config.Store) bool {
	return store.Get(config.KeySystem) == "proxy"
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

	st, up := mgr.ReadState()
	if wantSystemProxy(store) && up && st.SystemProxy {
		if !probe.Reachable(addr, probe.DefaultTimeout) {
			die("proxy is not answering at %s; address unchanged", addr)
		}
		if _, err := mgr.Reconcile(true, wantNoDPI(store), addr); err != nil {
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
	nd := wantNoDPI(store)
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
			if _, err := mgr.Reconcile(false, nd, ""); err != nil {
				die("%v", err)
			}
			warn("system -> proxy (waiting for %s)", addr)
			return
		}
		st, err := mgr.Reconcile(true, nd, addr)
		if err != nil {
			die("%v", err)
		}
		mode := "HTTP"
		if st.UDP {
			mode = "SOCKS5+UDP"
		}
		ok("system -> proxy (%s, %s, pid %d)", addr, mode, st.PID)

	case "normal":
		if _, err := mgr.Reconcile(false, nd, ""); err != nil {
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

func cmdNoDPI(store *config.Store, mgr *tunnel.Manager, args []string) {
	if len(args) < 1 {
		die("nodpi takes on or off")
	}
	var enable bool
	switch args[0] {
	case "on":
		enable = true
	case "off":
		enable = false
	default:
		die("nodpi takes on or off")
	}

	sysProxy := wantSystemProxy(store)
	addr := store.Get(config.KeyProxyAddr)
	effectiveProxy := sysProxy && config.ValidAddr(addr) && probe.Reachable(addr, probe.DefaultTimeout)

	if _, err := mgr.Reconcile(effectiveProxy, enable, addr); err != nil {
		die("%v", err)
	}
	if err := store.Set(config.KeyNoDPI, args[0]); err != nil {
		die("failed to save config: %v", err)
	}
	ok("NoDPI -> %s", args[0])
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
	NoDPI struct {
		Want     string `json:"want"`
		Active   bool   `json:"active"`
		PID      int    `json:"pid,omitempty"`
		Upstream string `json:"upstream,omitempty"`
	} `json:"nodpi"`
	Deps struct {
		SingBox string `json:"sing_box"`
		Wintun  bool   `json:"wintun"`
	} `json:"deps"`
}

func cmdStatus(store *config.Store, mgr *tunnel.Manager, args []string) {
	addr := store.Get(config.KeyProxyAddr)
	wantSys := store.Get(config.KeySystem)
	if wantSys == "" {
		wantSys = "normal"
	}
	wantND := store.Get(config.KeyNoDPI)
	if wantND == "" {
		wantND = "off"
	}
	reach := config.ValidAddr(addr) && probe.Reachable(addr, probe.DefaultTimeout)
	st, tunUp := mgr.ReadState()
	ndSt, ndUp := mgr.ReadNoDPIState()

	proxyUp := tunUp && st.SystemProxy
	nodpiActive := tunUp && st.NoDPI && ndUp

	if len(args) > 0 && args[0] == "--json" {
		var out statusJSON
		out.Addr = addr
		out.ProxyReachable = reach
		out.System.Want = wantSys
		out.System.Tunnel = proxyUp
		if proxyUp {
			out.System.Scheme = st.Scheme
			out.System.UDP = st.UDP
			out.System.PID = st.PID
		}
		out.NoDPI.Want = wantND
		out.NoDPI.Active = nodpiActive
		if ndUp {
			out.NoDPI.PID = ndSt.PID
			out.NoDPI.Upstream = ndSt.Upstream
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

	fmt.Printf("System: %s\n", wantSys)
	if proxyUp {
		if wantSys == "proxy" {
			ok("tunnel up (pid %d)", st.PID)
		} else {
			warn("tunnel up (pid %d), but system mode is %s", st.PID, wantSys)
		}
		if st.UDP {
			ok("UDP tunnel (SOCKS5)")
		} else {
			off("UDP tunnel off (HTTP-only)")
		}
		ok("DNS over TLS (1.1.1.1)")
	} else {
		if wantSys == "normal" {
			ok("tunnel down")
		} else {
			warn("tunnel down, but system mode is %s", wantSys)
		}
	}

	fmt.Printf("NoDPI: %s\n", wantND)
	if nodpiActive {
		if wantND == "on" {
			ok("relay up (pid %d)", ndSt.PID)
		} else {
			warn("relay up (pid %d), but NoDPI is %s", ndSt.PID, wantND)
		}
	} else {
		if wantND == "off" {
			ok("relay down")
		} else {
			warn("relay down, but NoDPI is %s", wantND)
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
