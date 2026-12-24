# goncurrently

A powerful, flexible command-line tool for running multiple commands concurrently in Go. Perfect for development workflows, build processes, and managing multiple services.

*Partially inspired by the [concurrently](https://www.npmjs.com/package/concurrently) npm package.*

[![Go Report Card](https://goreportcard.com/badge/github.com/sandrolain/goncurrently)](https://goreportcard.com/report/github.com/sandrolain/goncurrently)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)

## Demo

### Terminal User Interface (TUI) Mode

![TUI Mode Demo](tapes/tui-example.gif)

The TUI mode provides a beautiful terminal interface with split panels for each command, showing real-time output and status.

### Microservices Architecture

![Microservices Demo](tapes/microservices.gif)

Run multiple services concurrently with setup commands, auto-restart, and graceful shutdown.

### Development Servers

![Dev Servers Demo](tapes/dev-servers.gif)

Perfect for running multiple development servers (frontend, backend, watchers) with colored output and auto-restart on failure.

### Basic Concurrent Execution

![Basic Demo](tapes/basic.gif)

Simple concurrent command execution with color-coded output for easy identification.

---

See the [`tapes/`](tapes/) directory for VHS tape files used to generate these demos.

## Features

- 🚀 **Concurrent Execution**: Run multiple commands simultaneously
- 🔄 **Auto-restart**: Automatically restart failed processes with configurable retry logic
- 🎨 **Color-coded Output**: Distinguish between different processes with colored output
- 📊 **TUI Mode**: Optional terminal user interface for better visualization
- ⏱️ **Timing Control**: Set delays before starting or restarting commands
- 👀 **File Watching**: Run commands again when files change
- 🔧 **Setup Commands**: Run initialization commands before starting main processes
- 🛑 **Graceful Shutdown**: Handle SIGINT/SIGTERM signals with graceful termination
- ⚙️ **Environment Variables**: Set custom environment variables per command or load them from `.env` files
- 🔇 **Silent Mode**: Suppress output from specific commands
- ⏰ **Command Timeouts**: Set maximum execution time for commands

## Installation

### Using go install

```bash
go install github.com/sandrolain/goncurrently@latest
```

This will install the `goncurrently` binary in your `$GOPATH/bin` directory. Make sure `$GOPATH/bin` is in your `PATH`.

### From Source

```bash
git clone https://github.com/sandrolain/goncurrently.git
cd goncurrently
go build -o goncurrently .
```

## Usage

> 💡 **Tip**: Check out the [Demo section](#demo) above to see goncurrently in action with animated examples!

goncurrently reads its configuration from YAML via stdin:

```bash
cat config.yaml | goncurrently
```

Or using a heredoc:

```bash
goncurrently << EOF
commands:
  - cmd: npm
    args: ["run", "dev"]
  - cmd: go
    args: ["run", "main.go"]
EOF
```

## Configuration

### Basic Configuration

```yaml
commands:
  - cmd: echo
    args: ["Hello, World!"]
```

### Full Configuration Example

```yaml
# Setup commands run sequentially before main commands
setupCommands:
  - name: database-migration
    cmd: ./scripts/migrate.sh
    args: ["up"]
    restartTries: 3
    restartAfter: "1s"

# Main commands run concurrently
commands:
  - name: frontend
    cmd: npm
    args: ["run", "dev"]
    restartTries: -1  # Unlimited restarts
    restartAfter: "2s"
    startAfter: "1s"  # Wait 1s before starting
    env:
      PORT: "3000"
      NODE_ENV: "development"

  - name: backend
    cmd: go
    args: ["run", "cmd/server/main.go"]
    restartTries: 5
    restartAfter: "1s"
    env:
      PORT: "8080"
      LOG_LEVEL: "debug"

  - name: watcher
    cmd: nodemon
    args: ["--watch", "src", "--exec", "npm run build"]
    silent: true  # Don't show output

  - name: cleanup
    cmd: ./cleanup.sh
    duration: "5m"  # Auto-stop after 5 minutes

# Shutdown commands run sequentially after all main commands complete
shutdownCommands:
  - name: stop-services
    cmd: docker
    args: ["compose", "down"]

  - name: cleanup-temp
    cmd: rm
    args: ["-rf", "/tmp/app-cache"]

# Global settings
killOthers: true      # Stop all commands if one exits
killTimeout: 5000     # Wait 5s before force-killing (milliseconds)
noColors: false       # Enable colored output
enableTUI: false      # Enable terminal UI mode
```

### Editor Support

[`goncurrently.schema.json`](goncurrently.schema.json) is a JSON Schema of the
configuration. Editors that use `yaml-language-server`, such as VS Code with the
YAML extension, offer completion and validation when the file starts with:

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/sandrolain/goncurrently/main/goncurrently.schema.json
```

The configuration can also be written in JSON: `goncurrently < config.json`.

### Configuration Fields

#### Command Configuration

| Field | Type | Description | Default |
|-------|------|-------------|---------|
| `name` | string | Name of the command (auto-generated from cmd if not provided) | - |
| `cmd` | string | **Required**. Command to execute | - |
| `args` | []string | Command arguments | `[]` |
| `restartTries` | int | Number of restart attempts (-1 for unlimited) | `0` |
| `restartAfter` | string | Delay before restarting (e.g., "1s", "500ms") | `0` |
| `startAfter` | string | Delay before initial start | `0` |
| `env` | map[string]string | Environment variables | `{}` |
| `envFile` | string | `.env` file with variables for this command | - |
| `watch` | object | Run the command again when files change ([details](#watching-files)) | - |
| `silent` | bool | Suppress command output | `false` |
| `duration` | string | Maximum execution time | - |

#### Global Configuration

| Field | Type | Description | Default |
|-------|------|-------------|---------|
| `commands` | []CommandConfig | **Required**. Commands to run concurrently | - |
| `setupCommands` | []CommandConfig | Commands to run sequentially before main commands | `[]` |
| `shutdownCommands` | []CommandConfig | Commands to run sequentially after all main commands complete | `[]` |
| `killOthers` | bool | Stop all commands if any one exits | `false` |
| `killTimeout` | int | Milliseconds before force kill (use `0` for immediate kill) | `5000` |
| `noColors` | bool | Disable colored output | `false` |
| `enableTUI` | bool | Enable terminal UI mode | `false` |
| `envFile` | string | `.env` file with variables for all commands | - |

## Examples

For ready-to-run examples, see the [`examples/`](examples/) directory. You can try them immediately:

```bash
# Build the tool first
go build -o goncurrently .

# Run any example
./examples/run-basic.sh
./examples/run-dev-servers.sh
./examples/run-tui.sh
```

See the [examples README](examples/README.md) for a complete list of available examples.

### Development Server

Run a frontend and backend server concurrently:

```yaml
commands:
  - name: frontend
    cmd: npm
    args: ["start"]
    env:
      PORT: "3000"
  
  - name: backend
    cmd: go
    args: ["run", "main.go"]
    env:
      PORT: "8080"

killOthers: true  # Stop both if either crashes
```

### Microservices with Setup

```yaml
setupCommands:
  - name: postgres
    cmd: docker
    args: ["start", "postgres"]
  
  - name: redis
    cmd: docker
    args: ["start", "redis"]

commands:
  - name: auth-service
    cmd: ./bin/auth-service
    restartTries: -1
    restartAfter: "2s"
  
  - name: api-gateway
    cmd: ./bin/api-gateway
    restartTries: -1
    restartAfter: "2s"
    startAfter: "3s"  # Wait for auth service
```

### Watch and Build

```yaml
commands:
  - name: watch-ts
    cmd: tsc
    args: ["--watch"]
  
  - name: watch-sass
    cmd: sass
    args: ["--watch", "src:dist"]
  
  - name: dev-server
    cmd: node
    args: ["server.js"]
    restartTries: -1
    restartAfter: "1s"
```

### Testing with Timeout

```yaml
commands:
  - name: unit-tests
    cmd: go
    args: ["test", "./..."]
    duration: "5m"  # Timeout after 5 minutes
  
  - name: integration-tests
    cmd: npm
    args: ["run", "test:integration"]
    duration: "10m"
    startAfter: "2s"
```

## TUI Mode

Enable the Terminal User Interface for a better visualization of multiple processes:

```yaml
enableTUI: true
commands:
  - cmd: npm
    args: ["start"]
  - cmd: go
    args: ["run", "main.go"]
```

In TUI mode, each command gets its own panel with colored borders and dedicated output area. The layout automatically adjusts based on the number of commands.

## Signal Handling

During setup, SIGINT or SIGTERM interrupts the running command or delay, skips the
remaining phases, and exits with status 130 or 143, respectively.

During the main phase, either signal asks main commands to stop and then runs
shutdown commands. On Unix, goncurrently sends SIGTERM to each command's process
group and sends SIGKILL to any remaining processes after `killTimeout` (5000 ms
by default). A second signal forces termination and can interrupt shutdown.
A first signal received during shutdown also stops that phase. In TUI mode,
Ctrl-C quits the UI and waits for main commands to stop before running shutdown
on the console. The TUI stays open when main commands finish on their own.

## Exit Status

- **0** when the run succeeds. Main commands stopped by a signal, `killOthers`,
  or their own `duration` count as successful.
- **1** for invalid configuration, a setup failure, a final main or shutdown
  failure after retries, or a TUI error. Shutdown still runs after a main
  failure. A setup or shutdown command that exceeds its `duration` fails
  immediately without retrying.
- **130 / 143** when SIGINT / SIGTERM interrupts setup.

The YAML configuration rejects unknown fields, requires a non-empty `commands`
list and requires `cmd` for each command in all three phases. All durations
must be valid and non-negative before any command starts.

## Duration Format

Duration strings support the following units:

- `ns` - nanoseconds
- `us` or `µs` - microseconds
- `ms` - milliseconds
- `s` - seconds
- `m` - minutes
- `h` - hours

Examples: `"100ms"`, `"2s"`, `"1.5m"`, `"1h30m"`

## Environment Variables

Commands inherit all environment variables from the parent process. Additional variables can be set per command:

```yaml
commands:
  - cmd: node
    args: ["server.js"]
    env:
      NODE_ENV: "production"
      PORT: "3000"
      DEBUG: "*"
```

### Loading `.env` files

Set `envFile` at the top level to load variables for every command, including
setup and shutdown commands, or on a single command:

```yaml
envFile: .env
commands:
  - cmd: node
    args: ["server.js"]
    envFile: .env.server
    env:
      PORT: "3000"
```

When a variable is defined more than once, the last of these wins:

1. the environment goncurrently runs in
2. the global `envFile`
3. the command's `envFile`
4. the command's `env`

Relative paths start from the directory goncurrently runs in. Files are read
once at startup, before setup commands, so a setup command cannot create them. A
missing or invalid file stops goncurrently with exit status 1.

Files use the usual `.env` syntax: `KEY=value` lines, `#` comments, an optional
`export` prefix and quoted values. `$NAME` and `${NAME}` refer to variables
defined earlier in the same file; use single quotes to keep a `$` as is.

## Watching Files

A main command with `watch` runs again each time the selected files change:

```yaml
commands:
  - name: api
    cmd: go
    args: ["run", "."]
    watch:
      paths: ["."]
      include: ["*.go"]
      ignore: ["dist"]

  - name: migrate
    cmd: ./scripts/migrate.sh
    watch:
      paths: ["migrations"]
```

| Field | Type | Description | Default |
|-------|------|-------------|---------|
| `paths` | []string | **Required**. Files and directories to watch, including subdirectories | - |
| `include` | []string | Patterns of the files that count as changes | all files |
| `ignore` | []string | Patterns of files and directories to skip, besides `.git` and `node_modules` | `[]` |
| `debounce` | string | Quiet time to wait after the last change | `300ms` |

The command also runs at startup. If it is still running when files change, it is
stopped like on shutdown, respecting `killTimeout`, and started again. If it has
finished, successfully or after its last restart attempt, goncurrently waits for
the next change. For this reason a watched command never triggers `killOthers`,
and its failures do not affect the exit status.

Patterns use `*`, `?` and `[...]`. A pattern without a slash, such as `*.go`,
matches names at any depth. One with a slash, such as `cmd/*.go`, matches the path
relative to the watched directory. `**` is not supported.

If the command writes to a watched directory, use `include` or `ignore` to leave
its output out, or it will keep restarting. Changes on network drives and some
container mounts may not be detected.

## Exit Behavior

### Default Behavior

By default, goncurrently continues running even if individual commands exit.

### Kill Others Mode

With `killOthers: true`, goncurrently stops all commands when any command exits (excluding successful timeouts and restart-eligible failures).

## Restart Logic

Commands can be configured to restart automatically:

- `restartTries: -1` - Unlimited restarts
- `restartTries: 0` - No restarts (default)
- `restartTries: N` - Restart up to N times

Successful completions and timeout exits don't trigger restarts. Only error exits trigger the restart logic.

## Release Notes

See the [changelog](CHANGELOG.md) for changes in each version.

## Contributing

Contributions are welcome! Please feel free to submit a Pull Request.

## License

[MIT License](LICENSE)

## Related Projects

- [concurrently](https://github.com/open-cli-tools/concurrently) - Node.js version
- [hivemind](https://github.com/DarthSim/hivemind) - Process manager written in Go
- [overmind](https://github.com/DarthSim/overmind) - Tmux-based process manager

## Author

Sandro Lain

## Support

For issues and questions, please use the [GitHub issue tracker](https://github.com/sandrolain/goncurrently/issues).
