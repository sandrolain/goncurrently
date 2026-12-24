package main

import (
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"time"

	"github.com/fatih/color"
)

// Version is the current version of goncurrently.
const Version = "v1.4.0"

func printVersion() {
	fmt.Printf("goncurrently %s\n", Version) //nolint:forbidigo
}

func printHelp() {
	help := `goncurrently - Run multiple commands concurrently

Usage:
  cat config.yaml | goncurrently
  goncurrently < config.yaml
  goncurrently --help
  goncurrently --version

Commands:
  --help, -h       Show this help message
  --version, -v    Show version information

Configuration (via YAML on stdin):
  commands           Non-empty list of commands to run concurrently (required)
  setupCommands      Commands to run sequentially before main commands
  shutdownCommands   Commands to run sequentially after all main commands complete
  killOthers         Stop all commands if any one exits (default: false)
  killTimeout        Milliseconds before force kill (default: 5000, 0 kills immediately)
  noColors           Disable colored output (default: false)
  enableTUI          Enable terminal UI mode (default: false)
  envFile            .env file with variables for all commands

Command Configuration:
  name               Name of the command (auto-generated if not provided)
  cmd                Command to execute (required)
  args               Command arguments
  restartTries       Number of restart attempts (-1 for unlimited)
  restartAfter       Delay before restarting (e.g., "1s", "500ms")
  startAfter         Delay before initial start
  env                Environment variables (map), override envFile
  envFile            .env file for this command, overrides the global envFile
  silent             Suppress command output (default: false)
  watch              Run the command again when files change (main commands only):
                     paths, include, ignore, debounce (default: 300ms)
  duration           Maximum execution time. A setup or shutdown timeout fails
                     the command without retry. A main timeout is successful.

Unknown YAML fields and negative durations are rejected before any command runs.
SIGINT/SIGTERM during setup stops setup and exits 130/143. During the main phase
they stop main commands and then run shutdown. A second signal forces termination
and can interrupt shutdown. A first signal during shutdown also stops shutdown.
Exit status is 1 on setup failure, final main or shutdown failure, or a TUI error.
Successful runs and main commands stopped by a signal or killOthers exit 0.

Examples:
  # Run a simple configuration
  cat <<EOF | goncurrently
  commands:
    - cmd: npm
      args: ["run", "dev"]
    - cmd: go
      args: ["run", "main.go"]
  EOF

For more information, visit: https://github.com/sandrolain/goncurrently
`
	fmt.Print(help) //nolint:forbidigo
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin))
}

func run(args []string, input io.Reader) int {
	if len(args) > 0 {
		return runOption(args[0])
	}
	cfg, err := loadConfig(input)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	assignNames(cfg.Commands)
	assignNames(cfg.SetupCommands)
	assignNames(cfg.ShutdownCommands)
	if err := validateConfig(cfg); err != nil {
		fmt.Fprintf(os.Stderr, "invalid config: %v\n", err)
		return 1
	}
	if err := applyEnvFiles(&cfg); err != nil {
		fmt.Fprintf(os.Stderr, "invalid config: %v\n", err)
		return 1
	}
	if cfg.NoColors {
		oldColor := color.NoColor
		color.NoColor = true
		defer func() { color.NoColor = oldColor }()
	}
	return runConfig(cfg)
}

func runOption(option string) int {
	switch option {
	case "--help", "-h", "help":
		printHelp()
		return 0
	case "--version", "-v", "version":
		printVersion()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "Unknown option: %s\nUse --help for usage information.\n", option)
		return 1
	}
}

func runConfig(cfg Config) int {
	termination := newTerminationManager(nil)
	defer termination.Shutdown()
	router, err := newOutputRouter(cfg.EnableTUI, cfg.Commands, defaultPanelStyles(cfg.Commands))
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to initialize output routing: %v\n", err)
		return 1
	}
	return runWithRouter(cfg, router, termination)
}

func runWithRouter(cfg Config, router outputRouter, termination *terminationManager) (code int) {
	previousOutput := errorOutput
	output := router.BaseWriter()
	errorOutput = output
	termination.setHandler(func(sig os.Signal, immediate bool) {
		message := "Interrupt (%s) received, stopping all processes...\n"
		if immediate {
			message = "Second interrupt (%s) received, forcing termination...\n"
		}
		color.New(color.FgRed, color.Bold).Fprintf(output, message, sig) //nolint:errcheck
	})
	defer func() { errorOutput = previousOutput }()
	defer func() {
		router.Stop()
		if tui, ok := router.(*tuiRouter); ok && tui.runErr != nil {
			fmt.Fprintf(os.Stderr, "TUI failed: %v\n", tui.runErr)
			code = 1
		}
	}()
	if tui, ok := router.(*tuiRouter); ok {
		go func() {
			select {
			case <-termination.firstSignal:
				tui.Stop()
			case <-tui.runDone:
			}
			termination.RequestStop()
		}()
	}

	colors := defaultCommandColors()
	timeout := time.Duration(cfg.KillTimeout) * time.Millisecond
	signals := termination.StopSignals()
	baseLog("Initialized goncurrently | commands=%d setup=%d shutdown=%d killOthers=%t", len(cfg.Commands), len(cfg.SetupCommands), len(cfg.ShutdownCommands), cfg.KillOthers)
	if len(cfg.SetupCommands) > 0 {
		setupFailed := runSequence("setup", cfg.SetupCommands, colors, router, signals, timeout)
		stopped := waitDelay(0, signals.stop)
		if code := termination.setupExitCode(); code != 0 {
			return code
		}
		if setupFailed {
			return 1
		}
		if stopped {
			return 130 // Ctrl-C closed the TUI during setup.
		}
	}

	failed := runMainCommands(cfg, router, termination, timeout)
	shutdownSignals := termination.beginShutdown()
	shutdownFailed := runSequence("shutdown", cfg.ShutdownCommands, colors, router, shutdownSignals, timeout)
	if failed || shutdownFailed {
		return 1
	}
	return 0
}

func runMainCommands(cfg Config, router outputRouter, termination *terminationManager, timeout time.Duration) bool {
	colors := defaultCommandColors()
	if tui, ok := router.(*tuiRouter); ok && waitDelay(0, tui.runDone) {
		termination.RequestStop()
	}
	var failed atomic.Bool
	for i, c := range cfg.Commands {
		router.Add()
		go func() {
			defer router.Done()
			if runManagedCommand(c, colors[i%len(colors)], router, termination.StopSignals(), timeout, cfg.KillOthers, termination.RequestStop) {
				failed.Store(true)
			}
		}()
	}
	if tui, ok := router.(*tuiRouter); ok {
		<-tui.runDone
		termination.RequestStop()
	}
	router.Wait()
	return failed.Load()
}
