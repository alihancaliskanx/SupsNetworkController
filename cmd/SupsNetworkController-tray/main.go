package main

import (
	"fmt"
	"os"

	"github.com/sups/SupsNetworkController/internal/tray"
)

func main() {
	if len(os.Args) == 3 && os.Args[1] == "--write-icon" {
		if err := os.WriteFile(os.Args[2], tray.ICOBytes(tray.IconGreen), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	openPanel := false
	for _, a := range os.Args[1:] {
		if a == "--panel" {
			if err := tray.RunPanel(); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			return
		}
		if a == "--open" {
			openPanel = true
		}
	}
	if err := tray.Run(openPanel); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
