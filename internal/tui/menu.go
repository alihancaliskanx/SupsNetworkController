package tui

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

type ActionFn func(args ...string)

func Run(execCmd ActionFn) {
	sc := bufio.NewScanner(os.Stdin)
	for {
		fmt.Println()
		fmt.Println("=== SupsNetworkController ===")
		fmt.Println("  1) Status")
		fmt.Println("  2) System -> Proxy")
		fmt.Println("  3) System -> Normal")
		fmt.Println("  4) NoDPI -> On")
		fmt.Println("  5) NoDPI -> Off")
		fmt.Println("  6) Set Proxy Address")
		fmt.Println("  7) Tor Exit -> Proxy")
		fmt.Println("  8) Tor Exit -> Direct")
		fmt.Println("  9) Tor New IP")
		fmt.Println(" 10) Tor Rotate")
		fmt.Println(" 11) Save Current as Defaults")
		fmt.Println(" 12) Apply Defaults")
		fmt.Println("  0) Quit")
		fmt.Print("Select: ")
		if !sc.Scan() {
			return
		}
		choice := strings.TrimSpace(sc.Text())
		switch choice {
		case "0", "q", "quit":
			return
		case "1":
			execCmd("status")
		case "2":
			execCmd("system", "proxy")
		case "3":
			execCmd("system", "normal")
		case "4":
			execCmd("nodpi", "on")
		case "5":
			execCmd("nodpi", "off")
		case "6":
			fmt.Print("Proxy address (host:port): ")
			if sc.Scan() {
				execCmd("addr", strings.TrimSpace(sc.Text()))
			}
		case "7":
			execCmd("tor", "exit", "proxy")
		case "8":
			execCmd("tor", "exit", "direct")
		case "9":
			execCmd("tor", "newip")
		case "10":
			fmt.Print("Seconds (>=10) or off: ")
			if sc.Scan() {
				execCmd("tor", "rotate", strings.TrimSpace(sc.Text()))
			}
		case "11":
			execCmd("defaults", "save")
		case "12":
			execCmd("defaults", "apply")
		default:
			fmt.Println("Invalid selection.")
		}
	}
}
