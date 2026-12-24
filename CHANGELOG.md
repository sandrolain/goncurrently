# Changelog

## Unreleased

### Added

- `envFile` loads variables from a `.env` file, for all commands or for one.
- `watch` runs a main command again when files change.
- `goncurrently.schema.json` describes the configuration, for completion and
  validation in editors.

## v1.3.0

This release fixes lost output, orphaned processes and TUI hangs. Some defaults
change as a result: read the next section before upgrading.

### Breaking changes

- **Exit status**: goncurrently exits with 1 when a main or shutdown command
  fails after its retries. It previously always exited with 0. Main commands
  stopped by a signal, `killOthers` or their own `duration` still count as
  successful.
- **Signals during setup**: SIGINT and SIGTERM stop the running setup command,
  skip the remaining phases and exit with 130 or 143.
- **`killTimeout`** defaults to 5000 ms instead of 0, so commands have time to
  stop cleanly. Set `killTimeout: 0` to kill them immediately, as before.
- **Setup timeouts**: a setup command that exceeds its `duration` is a failure,
  and main commands do not start.
- **Strict configuration**: unknown fields, invalid or negative durations, an
  empty `commands` list and setup or shutdown commands without `cmd` are
  rejected before anything runs.

### Fixed

- Command output is no longer truncated when a command exits.
- Lines longer than 64 KB no longer block the command.
- On Unix, stopping a command also stops the processes it started.
- The TUI no longer hangs when `shutdownCommands` run after quitting.
- Quitting the TUI, or sending SIGTERM, stops main commands and waits for them
  before running shutdown commands.
- Bracketed text such as `[INFO]` is no longer dropped from TUI panels.
- Colors are disabled when output is not a terminal or `NO_COLOR` is set.

### Changed

- Building from source requires Go 1.27.5 or later.
- All dependencies are updated.

### Known limitations

- On Unix, commands run in a background process group. A command that prompts on
  the terminal, such as `sudo` asking for a password, may block.
- When a command exits but leaves a background process holding its output open,
  goncurrently waits up to 2 seconds before treating it as finished.
