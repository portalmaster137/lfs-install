package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	mode := "menu"
	if len(args) > 0 {
		switch args[0] {
		case "doctor", "plan":
			mode, args = args[0], args[1:]
		case "help":
			usage()
			return 0
		}
	}
	fs := flag.NewFlagSet("lfs-install "+mode, flag.ContinueOnError)
	configPath := fs.String("config", "", "load a saved JSON config")
	asJSON := fs.Bool("json", false, "emit the plan as JSON (plan only)")
	fs.Usage = usage
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || (*asJSON && mode != "plan") || (*configPath != "" && mode == "doctor") {
		usage()
		return 2
	}
	c := defaults()
	if *configPath != "" {
		var err error
		c, err = loadConfig(*configPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Load config:", err)
			return 2
		}
	}
	h := inspectHost()
	switch mode {
	case "doctor":
		fmt.Println(hostReport(h))
		if len(h.blockers()) != 0 {
			return 1
		}
	case "plan":
		p := makePlan(c, h)
		if *asJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			if err := enc.Encode(p); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
		} else {
			fmt.Println(planReport(p))
		}
		if len(p.Problems) != 0 {
			return 1
		}
	default:
		_, err := tea.NewProgram(menu{config: c, host: h, height: 24}, tea.WithAltScreen()).Run()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return 0
}

func usage() {
	fmt.Fprintln(os.Stderr, `Usage:
  lfs-install [--config FILE]              Open the configuration menu
  lfs-install doctor                       Read-only host and disk checks
  lfs-install plan [--config FILE] [--json]  Validate and preview a layout

Planning preview only: does not partition, mount, download or build.`)
}
