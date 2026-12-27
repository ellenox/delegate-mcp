package main

import (
	"fmt"
	"os"
)

const versionString = "0.0.1"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "dashboard":
			if err := runDashboard(os.Args[2:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		case "version", "--version", "-v":
			fmt.Printf("delegate-mcp %s\n", versionString)
			return
		case "help", "--help", "-h":
			fmt.Println("Usage:")
			fmt.Println("  delegate-mcp               Run MCP stdio server (default)")
			fmt.Println("  delegate-mcp dashboard     Run live local web dashboard (default http://127.0.0.1:8787)")
			fmt.Println("  delegate-mcp version       Print version")
			return
		}
	}
	if err := runStdio(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
