package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/sups/SupsNetworkController/internal/config"
	"github.com/sups/SupsNetworkController/internal/daemon"
	"github.com/sups/SupsNetworkController/internal/nodpi"
	"github.com/sups/SupsNetworkController/internal/tunnel"
	"github.com/sups/SupsNetworkController/internal/winservice"
)

var version = "dev"

const usageText = `SupsNetworkController - system-wide proxy tunnel and NoDPI controller

Usage:
  SupsNetworkController addr [host:port]           show or set the proxy address
  SupsNetworkController system proxy|normal        route all traffic through proxy, or direct
  SupsNetworkController nodpi on|off               TLS-split DPI bypass (Discord + auto-learn)
  SupsNetworkController defaults [show|save|apply|set KEY VAL]
                                                   manage boot defaults (system, nodpi)
  SupsNetworkController service install|uninstall|start|stop|status
                                                   manage the background service (Windows SCM / systemd)
  SupsNetworkController status [--json]            show current status
  SupsNetworkController version                    show build version
  SupsNetworkController help                       show this help
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usageText)
		os.Exit(1)
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	switch cmd {
	case "_nodpi-relay":
		cmdNoDPIRelay(args)
		return
	case "_service":
		cmdRunService()
		return
	case "service":
		cmdService(args)
		return
	case "version", "-v", "--version":
		fmt.Printf("SupsNetworkController %s\n", version)
		return
	case "-h", "--help", "help":
		fmt.Print(usageText)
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
	local := daemon.New(store, mgr)
	client := daemon.NewClient(daemon.DefaultControlAddr)

	switch cmd {
	case "addr":
		cmdAddr(local, client, args)
	case "system":
		cmdSystem(local, client, args)
	case "nodpi":
		cmdNoDPI(local, client, args)
	case "defaults":
		cmdDefaults(local, client, args)
	case "status":
		cmdStatus(local, client, args)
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

func cmdRunService() {
	store, err := config.OpenDefault()
	if err != nil {
		die(err.Error())
	}
	mgr, err := tunnel.NewManager()
	if err != nil {
		die(err.Error())
	}
	d := daemon.New(store, mgr)
	if err := winservice.Run(func(ctx context.Context) error {
		return d.Run(ctx)
	}); err != nil {
		die("service error: %v", err)
	}
}

func cmdService(args []string) {
	if len(args) < 1 {
		die("service takes install, uninstall, start, stop, or status")
	}
	switch args[0] {
	case "install":
		exe, err := os.Executable()
		if err != nil {
			die("cannot locate executable: %v", err)
		}
		if err := winservice.Install(exe); err != nil {
			die("%v", err)
		}
		ok("service installed and started (%s)", exe)
	case "uninstall":
		if err := winservice.Uninstall(); err != nil {
			die("%v", err)
		}
		ok("service uninstalled")
	case "start":
		if err := winservice.Start(); err != nil {
			die("%v", err)
		}
		ok("service started")
	case "stop":
		if err := winservice.Stop(); err != nil {
			die("%v", err)
		}
		ok("service stopped")
	case "status":
		st, err := winservice.Query()
		if err != nil {
			die("%v", err)
		}
		fmt.Printf("Service: %s\n", st)
	default:
		die("service takes install, uninstall, start, stop, or status")
	}
}

func printAction(res daemon.ActionResponse) {
	if !res.OK {
		die("%s", res.Error)
	}
	if res.Warning != "" {
		warn("%s", res.Warning)
	}
	if res.Message != "" {
		ok("%s", res.Message)
	}
}

func runOrForward(client *daemon.Client, path string, payload any, localFn func() daemon.ActionResponse) {
	if client.Ping() {
		res, err := client.Post(path, payload)
		if err != nil {
			die("service request failed: %v", err)
		}
		printAction(res)
		return
	}
	printAction(localFn())
}

func cmdAddr(local *daemon.Daemon, client *daemon.Client, args []string) {
	if len(args) == 0 {
		if a := local.Store.Get(config.KeyProxyAddr); a != "" {
			fmt.Println(a)
		}
		return
	}
	addr := args[0]
	runOrForward(client, "/addr", map[string]string{"addr": addr}, func() daemon.ActionResponse {
		return local.SetAddr(addr)
	})
}

func cmdSystem(local *daemon.Daemon, client *daemon.Client, args []string) {
	if len(args) < 1 {
		die("system takes normal or proxy")
	}
	mode := args[0]
	runOrForward(client, "/system", map[string]string{"mode": mode}, func() daemon.ActionResponse {
		return local.SetSystem(mode)
	})
}

func cmdNoDPI(local *daemon.Daemon, client *daemon.Client, args []string) {
	if len(args) < 1 {
		die("nodpi takes on or off")
	}
	mode := args[0]
	runOrForward(client, "/nodpi", map[string]string{"mode": mode}, func() daemon.ActionResponse {
		return local.SetNoDPI(mode)
	})
}

func cmdDefaults(local *daemon.Daemon, client *daemon.Client, args []string) {
	sub := "show"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "show":
		tag := "built-in"
		if local.Store.DefaultsSaved() {
			tag = "saved"
		}
		fmt.Printf("Defaults (%s):\n", tag)
		ok("system: %s", local.Store.DefaultSystem())
		ok("nodpi: %s", local.Store.DefaultNoDPI())
	case "save":
		runOrForward(client, "/defaults/save", nil, func() daemon.ActionResponse {
			return local.DefaultsSave()
		})
	case "apply":
		runOrForward(client, "/defaults/apply", nil, func() daemon.ActionResponse {
			return local.DefaultsApply()
		})
	case "set":
		if len(args) < 3 {
			die("usage: SupsNetworkController defaults set system|nodpi VALUE")
		}
		k, v := args[1], args[2]
		runOrForward(client, "/defaults/set", map[string]string{"key": k, "value": v}, func() daemon.ActionResponse {
			return local.DefaultsSet(k, v)
		})
	default:
		die("defaults takes show, save, apply, or set")
	}
}

func cmdStatus(local *daemon.Daemon, client *daemon.Client, args []string) {
	var st daemon.StatusReport
	if client.Ping() {
		remote, err := client.Status()
		if err != nil {
			die("failed to query service status: %v", err)
		}
		st = *remote
	} else {
		st = local.Status(false)
	}

	if len(args) > 0 && args[0] == "--json" {
		b, _ := json.MarshalIndent(st, "", "  ")
		fmt.Println(string(b))
		return
	}

	if st.ServiceRunning {
		ok("service running")
	} else {
		off("service not running")
	}

	if st.Addr == "" {
		fmt.Println("Proxy address: not set")
	} else {
		fmt.Printf("Proxy address: %s\n", st.Addr)
		if st.ProxyReachable {
			ok("proxy answers")
		} else {
			off("proxy does not answer")
		}
	}

	fmt.Printf("System: %s\n", st.System.Want)
	if st.System.Tunnel {
		if st.System.Want == "proxy" {
			ok("tunnel up (pid %d)", st.System.PID)
		} else {
			warn("tunnel up (pid %d), but system mode is %s", st.System.PID, st.System.Want)
		}
		if st.System.UDP {
			ok("UDP tunnel (SOCKS5)")
		} else {
			off("UDP tunnel off (HTTP-only)")
		}
		ok("DNS over TLS (1.1.1.1)")
	} else {
		if st.System.Want == "normal" {
			ok("tunnel down")
		} else {
			warn("tunnel down, but system mode is %s", st.System.Want)
		}
	}

	fmt.Printf("NoDPI: %s\n", st.NoDPI.Want)
	if st.NoDPI.Active {
		if st.NoDPI.Want == "on" {
			ok("relay up (pid %d)", st.NoDPI.PID)
		} else {
			warn("relay up (pid %d), but NoDPI is %s", st.NoDPI.PID, st.NoDPI.Want)
		}
	} else {
		if st.NoDPI.Want == "off" {
			ok("relay down")
		} else {
			warn("relay down, but NoDPI is %s", st.NoDPI.Want)
		}
	}

	tag := "built-in"
	if st.Defaults.Saved {
		tag = "saved"
	}
	fmt.Printf("Defaults: %s (system=%s, nodpi=%s)\n", tag, st.Defaults.System, st.Defaults.NoDPI)

	if st.Deps.SingBox == "" {
		off("sing-box binary not found")
	}
	if !st.Deps.Wintun {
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
