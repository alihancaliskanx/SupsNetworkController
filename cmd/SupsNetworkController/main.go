package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strconv"

	"github.com/sups/SupsNetworkController/internal/config"
	"github.com/sups/SupsNetworkController/internal/daemon"
	"github.com/sups/SupsNetworkController/internal/nodpi"
	"github.com/sups/SupsNetworkController/internal/sshcfg"
	"github.com/sups/SupsNetworkController/internal/tor"
	"github.com/sups/SupsNetworkController/internal/tui"
	"github.com/sups/SupsNetworkController/internal/tunnel"
	"github.com/sups/SupsNetworkController/internal/winservice"
)

var version = "dev"

const noProxyList = "localhost,127.0.0.1,::1,.local"

var proxyEnvVars = []string{
	"http_proxy", "https_proxy", "ftp_proxy", "all_proxy",
	"HTTP_PROXY", "HTTPS_PROXY", "FTP_PROXY", "ALL_PROXY",
}

const usageText = `SupsNetworkController - system-wide proxy tunnel, NoDPI, and Tor controller

Usage:
  SupsNetworkController                            interactive menu
  SupsNetworkController addr [host:port]           show or set the proxy address
  SupsNetworkController system proxy|normal        route all traffic through proxy, or direct
  SupsNetworkController nodpi on|off               TLS-split DPI bypass (Discord + auto-learn)
  SupsNetworkController tor exit direct|proxy      configure Tor exit and start Tor
  SupsNetworkController tor stop                   stop managed Tor daemon
  SupsNetworkController tor newip                  request a new Tor identity (NEWNYM)
  SupsNetworkController tor rotate SECONDS|off     rotate Tor identity on a timer
  SupsNetworkController setup                      configure Tor torrc and control port
  SupsNetworkController browser                    launch Tor Browser over system Tor
  SupsNetworkController ssh on|off|status          manage GitHub SSH over port 443
  SupsNetworkController env off|proxy|tor [--sh|--pwsh]
                                                   print shell proxy environment exports
  SupsNetworkController run proxy|tor -- CMD...    run one command with proxy/Tor env vars
  SupsNetworkController defaults [show|save|apply|set KEY VAL]
                                                   manage boot defaults (system, nodpi, tor-exit, rotate)
  SupsNetworkController service install|uninstall|start|stop|status
                                                   manage the background service
  SupsNetworkController status [--json]            show current status
  SupsNetworkController version                    show build version
  SupsNetworkController help                       show this help
`

func main() {
	if len(os.Args) < 2 {
		tui.Run(func(args ...string) {
			exe, err := os.Executable()
			if err != nil {
				return
			}
			c := exec.Command(exe, args...)
			c.Stdin = os.Stdin
			c.Stdout = os.Stdout
			c.Stderr = os.Stderr
			_ = c.Run()
		})
		return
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
	case "tor":
		cmdTor(local, client, args)
	case "setup":
		runOrForward(client, "/tor/setup", nil, local.TorSetup)
	case "browser":
		cmdBrowser(local, client)
	case "ssh":
		cmdSSH(local, args)
	case "env":
		cmdEnv(local, args)
	case "run":
		cmdRun(local, args)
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

func runOrForward(client *daemon.Client, path string, payload any, localFn func() daemon.ActionResponse) daemon.ActionResponse {
	var res daemon.ActionResponse
	if client.Ping() {
		r, err := client.Post(path, payload)
		if err != nil {
			die("service request failed: %v", err)
		}
		res = r
	} else {
		res = localFn()
	}
	printAction(res)
	return res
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
	res := runOrForward(client, "/system", map[string]string{"mode": mode}, func() daemon.ActionResponse {
		return local.SetSystem(mode)
	})
	if sshPath, err := sshcfg.DefaultConfigPath(); err == nil {
		if mode == "proxy" && res.Warning == "" {
			if addr := local.Store.Get(config.KeyProxyAddr); config.ValidAddr(addr) {
				if err := sshcfg.Apply(sshPath, addr); err != nil {
					warn("github ssh over 443 skipped: %v", err)
				}
			}
		} else {
			_ = sshcfg.Remove(sshPath)
		}
	}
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

func cmdTor(local *daemon.Daemon, client *daemon.Client, args []string) {
	if len(args) < 1 {
		die("tor takes exit, stop, newip, or rotate")
	}
	switch args[0] {
	case "exit":
		if len(args) < 2 {
			die("tor exit takes direct or proxy")
		}
		mode := args[1]
		runOrForward(client, "/tor/exit", map[string]string{"mode": mode}, func() daemon.ActionResponse {
			return local.SetTorExit(mode)
		})
	case "stop":
		runOrForward(client, "/tor/stop", nil, local.TorStop)
	case "newip":
		runOrForward(client, "/tor/newip", nil, local.TorNewIP)
	case "rotate":
		if len(args) < 2 {
			die("tor rotate takes seconds (>=10) or off")
		}
		sec := 0
		if args[1] != "off" && args[1] != "0" {
			v, err := strconv.Atoi(args[1])
			if err != nil || v < tor.RotateMinSeconds {
				die("rotate takes seconds (at least %d) or off", tor.RotateMinSeconds)
			}
			sec = v
		}
		runOrForward(client, "/tor/rotate", map[string]int{"seconds": sec}, func() daemon.ActionResponse {
			return local.TorRotate(sec)
		})
	default:
		die("tor takes exit, stop, newip, or rotate")
	}
}

func cmdBrowser(local *daemon.Daemon, client *daemon.Client) {
	if !local.Tor.Running() {
		want := local.Store.Get(config.KeyTorExit)
		if want == "" {
			want = "direct"
		}
		runOrForward(client, "/tor/exit", map[string]string{"mode": want}, func() daemon.ActionResponse {
			return local.SetTorExit(want)
		})
	}
	if err := tor.LaunchBrowser(local.Tor.SocksAddr, local.Tor.ControlAddr, local.Tor.CookiePath()); err != nil {
		die("%v", err)
	}
	ok("Tor Browser launched")
}

func cmdSSH(local *daemon.Daemon, args []string) {
	if len(args) < 1 {
		die("ssh takes on, off, or status")
	}
	p, err := sshcfg.DefaultConfigPath()
	if err != nil {
		die("%v", err)
	}
	switch args[0] {
	case "on":
		addr := local.Store.Get(config.KeyProxyAddr)
		if !config.ValidAddr(addr) {
			die("no proxy address: SupsNetworkController addr host:port")
		}
		if err := sshcfg.Apply(p, addr); err != nil {
			die("%v", err)
		}
		ok("ssh to GitHub over 443 enabled (%s)", p)
	case "off":
		if err := sshcfg.Remove(p); err != nil {
			die("%v", err)
		}
		ok("ssh to GitHub over 443 removed")
	case "status":
		if sshcfg.Present(p) {
			ok("ssh to GitHub over 443 active (%s)", p)
		} else {
			off("ssh to GitHub over 443 off")
		}
	default:
		die("ssh takes on, off, or status")
	}
}

func cmdEnv(local *daemon.Daemon, args []string) {
	if len(args) < 1 {
		die("env takes off, proxy, or tor")
	}
	pwsh := runtime.GOOS == "windows"
	for _, a := range args[1:] {
		if a == "--sh" {
			pwsh = false
		} else if a == "--pwsh" {
			pwsh = true
		}
	}
	switch args[0] {
	case "off":
		if pwsh {
			for _, v := range append(proxyEnvVars, "no_proxy", "NO_PROXY") {
				fmt.Printf("Remove-Item Env:%s -ErrorAction SilentlyContinue\n", v)
			}
		} else {
			fmt.Print("unset")
			for _, v := range append(proxyEnvVars, "no_proxy", "NO_PROXY") {
				fmt.Printf(" %s", v)
			}
			fmt.Println()
		}
	case "proxy", "tor":
		var u string
		if args[0] == "proxy" {
			addr := local.Store.Get(config.KeyProxyAddr)
			if !config.ValidAddr(addr) {
				die("no proxy address: SupsNetworkController addr host:port")
			}
			u = "http://" + addr
		} else {
			u = "socks5h://" + tor.DefaultSocksAddr
		}
		for _, v := range proxyEnvVars {
			if pwsh {
				fmt.Printf("$env:%s=\"%s\"\n", v, u)
			} else {
				fmt.Printf("export %s=%s\n", v, u)
			}
		}
		if pwsh {
			fmt.Printf("$env:no_proxy=\"%s\"\n$env:NO_PROXY=\"%s\"\n", noProxyList, noProxyList)
		} else {
			fmt.Printf("export no_proxy=%s\nexport NO_PROXY=%s\n", noProxyList, noProxyList)
		}
	default:
		die("env takes off, proxy, or tor")
	}
}

func cmdRun(local *daemon.Daemon, args []string) {
	if len(args) < 3 || args[1] != "--" || (args[0] != "proxy" && args[0] != "tor") {
		die("usage: SupsNetworkController run proxy|tor -- CMD...")
	}
	var u string
	if args[0] == "proxy" {
		addr := local.Store.Get(config.KeyProxyAddr)
		if !config.ValidAddr(addr) {
			die("no proxy address: SupsNetworkController addr host:port")
		}
		u = "http://" + addr
	} else {
		u = "socks5h://" + tor.DefaultSocksAddr
	}
	c := exec.Command(args[2], args[3:]...)
	env := os.Environ()
	for _, v := range proxyEnvVars {
		env = append(env, v+"="+u)
	}
	env = append(env, "no_proxy="+noProxyList, "NO_PROXY="+noProxyList)
	c.Env = env
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	if err := c.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			os.Exit(exitErr.ExitCode())
		}
		die("%v", err)
	}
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
		ok("tor exit: %s", local.Store.DefaultTorExit())
		if r := local.Store.DefaultRotate(); r > 0 {
			ok("tor rotate: %d s", r)
		} else {
			ok("tor rotate: off")
		}
	case "save":
		runOrForward(client, "/defaults/save", nil, local.DefaultsSave)
	case "apply":
		runOrForward(client, "/defaults/apply", nil, local.DefaultsApply)
	case "set":
		if len(args) < 3 {
			die("usage: SupsNetworkController defaults set system|nodpi|tor-exit|rotate VALUE")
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

	sshPresent := false
	if p, err := sshcfg.DefaultConfigPath(); err == nil {
		sshPresent = sshcfg.Present(p)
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
		if sshPresent {
			ok("ssh to GitHub over 443")
		}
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

	fmt.Println("Tor:")
	if st.Tor.Active {
		ok("tor running%s", func() string {
			if st.Tor.IP != "" {
				return " (" + st.Tor.IP + ")"
			}
			return ""
		}())
	} else {
		off("tor not running")
	}
	ok("exit %s", st.Tor.Exit)
	if st.Tor.Control {
		ok("control port")
	} else {
		off("control port unavailable")
	}
	if st.Tor.Rotate > 0 {
		ok("new identity every %d s", st.Tor.Rotate)
	} else {
		off("rotation off")
	}

	tag := "built-in"
	if st.Defaults.Saved {
		tag = "saved"
	}
	rotStr := "off"
	if st.Defaults.Rotate > 0 {
		rotStr = fmt.Sprintf("%ds", st.Defaults.Rotate)
	}
	fmt.Printf("Defaults: %s (system=%s, nodpi=%s, tor=%s, rotate=%s)\n",
		tag, st.Defaults.System, st.Defaults.NoDPI, st.Defaults.TorExit, rotStr)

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
