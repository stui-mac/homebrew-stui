package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/app"
	"stui/internal/logredact"
)

var Version = "v0.1.0"

const bundlePath = "./build/openssh/"

func main() {
	// 1. Parse command-line flags
	var (
		showVersion bool
		debugLog    bool
		editorFlag  string
		configFlag  string
	)

	flag.BoolVar(&showVersion, "version", false, "Print version information and exit")
	flag.BoolVar(&showVersion, "v", false, "Print version information and exit (shorthand)")
	flag.BoolVar(&debugLog, "debug", false, "Enable debug logging to stui-debug.log")
	flag.BoolVar(&debugLog, "d", false, "Enable debug logging (shorthand)")
	flag.StringVar(&editorFlag, "editor", "", "Set or overwrite the SFTP editor preference (e.g. nvim, vim, nano)")
	flag.StringVar(&editorFlag, "e", "", "Set or overwrite the SFTP editor preference (shorthand)")
	flag.StringVar(&configFlag, "config", "", "Set or overwrite the SSH config file stui uses (e.g. ~/.ssh/config, saved as a preference)")
	flag.StringVar(&configFlag, "c", "", "Set or overwrite the SSH config file stui uses (shorthand)")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: %s [flags] [host]\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "stui - A Custom Terminal SSH/SFTP Client in Go\n\nFlags:\n")
		flag.PrintDefaults()
	}

	flag.Parse()

	// Never write Go log output to stderr while the TUI owns the terminal:
	// stray lines scroll the rendered frame and corrupt the UI. Only emit
	// logs to a file in debug mode; discard otherwise.
	if !debugLog {
		log.SetOutput(io.Discard)
	}

	// Setup debug logging if requested. All debug output passes through a
	// redaction writer: stui-debug.log must never contain secrets (passphrases,
	// key material, tokens) even with -debug on. Redaction is always on; there
	// is no opt-out (see TASK-secrets-hygiene.md Part 3).
	if debugLog {
		f, err := tea.LogToFile("stui-debug.log", "stui")
		if err == nil {
			defer f.Close()
			log.SetOutput(logredact.NewWriter(f))
			log.Printf("stui started (version=%s, configFlag=%q, bundlePath=%q)", Version, configFlag, bundlePath)
		} else {
			fmt.Fprintf(os.Stderr, "Warning: failed to initialize debug log: %v\n", err)
		}
	}

	if showVersion {
		fmt.Printf("stui %s\n", Version)
		return
	}

	// Optional positional argument for target host
	var targetHost string
	if flag.NArg() > 0 {
		targetHost = flag.Arg(0)
	}

	if debugLog && targetHost != "" {
		log.Printf("targetHost argument: %q", targetHost)
	}

	// 3. Initialize application model
	cfg := app.AppConfig{
		BundlePath:    bundlePath,
		Version:       Version,
		Debug:         debugLog,
		TargetHost:    targetHost,
		Editor:        editorFlag,
		SSHConfigPath: configFlag,
	}

	appModel := app.New(cfg)

	// Ensure cleanup is executed on unhandled exit / panic / normal completion.
	// Shutdown always runs here, on the main goroutine after Run returns, so
	// it never touches model state concurrently with the UI's Update loop.
	defer func() {
		_ = appModel.Shutdown()
	}()

	// 4. Run Bubble Tea Program
	p := tea.NewProgram(
		appModel,
		tea.WithAltScreen(),
		tea.WithMouseCellMotion(),
	)

	// Trap OS signals for graceful shutdown: ask the program to quit and let
	// the deferred Shutdown above do the cleanup once Run returns.
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigChan)
	go func() {
		sig := <-sigChan
		log.Printf("Received termination signal %v, requesting quit...", sig)
		p.Send(tea.Quit())
	}()

	if _, err := p.Run(); err != nil {
		log.Printf("Error running stui: %v", err)
		fmt.Fprintf(os.Stderr, "Error running stui: %v\n", err)
		os.Exit(1)
	}
	log.Printf("stui exited cleanly")
}
