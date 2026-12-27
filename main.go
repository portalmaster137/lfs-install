package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	mode := "menu"
	if len(args) > 0 {
		switch args[0] {
		case "doctor", "plan", "prefetch", "stage-sources":
			mode, args = args[0], args[1:]
		case "help":
			usage()
			return 0
		}
	}
	fs := flag.NewFlagSet("lfs-install "+mode, flag.ContinueOnError)
	configPath := fs.String("config", "", "load a saved JSON config")
	asJSON := fs.Bool("json", false, "emit the plan as JSON (plan only)")
	target := fs.String("target", "", "manually mounted LFS root (stage-sources only)")
	fs.Usage = usage
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	usesSources := mode == "prefetch" || mode == "stage-sources"
	if fs.NArg() != 0 || (*asJSON && mode != "plan") || (*configPath != "" && mode == "doctor") || (usesSources && *configPath == "") || (*target != "") != (mode == "stage-sources") {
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
	if usesSources {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		var err error
		if mode == "prefetch" {
			err = prefetchSources(ctx, c.CacheDir, os.Stdout)
		} else {
			err = stageSources(ctx, c, *target, os.Stdout)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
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
  lfs-install prefetch --config FILE       Download and verify the pinned archives
  lfs-install stage-sources --config FILE --target DIR
                                          Copy verified sources into a prepared target

No command partitions, mounts filesystems, or builds packages.`)
}
