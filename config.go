package main

import (
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"github.com/go-playground/validator/v10"
	"gopkg.in/yaml.v3"
)

// CommandConfig describes an individual command to run either during setup or main execution.
type CommandConfig struct {
	Name         string            `yaml:"name"`
	Cmd          string            `yaml:"cmd" validate:"required"`
	Args         []string          `yaml:"args"`
	RestartTries int               `yaml:"restartTries"`
	RestartAfter string            `yaml:"restartAfter"`
	Env          map[string]string `yaml:"env"`
	EnvFile      string            `yaml:"envFile"`
	Watch        *WatchConfig      `yaml:"watch"`
	StartAfter   string            `yaml:"startAfter"`
	Silent       bool              `yaml:"silent"`
	Duration     string            `yaml:"duration"`
}

// Config aggregates the complete execution plan for the tool.
type Config struct {
	Commands         []CommandConfig `yaml:"commands" validate:"required,min=1,dive"`
	KillOthers       bool            `yaml:"killOthers"`
	KillTimeout      int             `yaml:"killTimeout"`
	NoColors         bool            `yaml:"noColors"`
	SetupCommands    []CommandConfig `yaml:"setupCommands" validate:"dive"`
	ShutdownCommands []CommandConfig `yaml:"shutdownCommands" validate:"dive"`
	EnableTUI        bool            `yaml:"enableTUI"`
	EnvFile          string          `yaml:"envFile"`
}

// loadConfig fully reads configuration data from the provided reader.
func loadConfig(r io.Reader) (Config, error) {
	cfg := Config{KillTimeout: 5000}
	decoder := yaml.NewDecoder(r)
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("parse config: %w", err)
	}
	return cfg, nil
}

// assignNames fills missing command names with the executable basename.
func assignNames(cmds []CommandConfig) {
	for i := range cmds {
		if cmds[i].Name != "" {
			continue
		}
		cmd := cmds[i].Cmd
		if idx := strings.LastIndex(cmd, "/"); idx >= 0 && idx+1 < len(cmd) {
			cmds[i].Name = cmd[idx+1:]
			continue
		}
		cmds[i].Name = cmd
	}
}

func validateConfig(cfg Config) error {
	if err := validator.New().Struct(cfg); err != nil {
		return err
	}
	if cfg.KillTimeout < 0 || uint64(cfg.KillTimeout) > math.MaxInt64/uint64(time.Millisecond) {
		return fmt.Errorf("killTimeout must be a non-negative timeout in milliseconds within range")
	}
	for _, commands := range [][]CommandConfig{cfg.SetupCommands, cfg.ShutdownCommands} {
		for _, c := range commands {
			if c.Watch != nil {
				return fmt.Errorf("command %q: watch is only supported in commands", c.Name)
			}
		}
	}
	for _, c := range cfg.Commands {
		if c.Watch == nil {
			continue
		}
		if err := validateWatchPatterns(c); err != nil {
			return err
		}
		if _, err := parseDurationField("watch.debounce", c.Watch.Debounce, c.Name); err != nil {
			return err
		}
	}
	for _, commands := range [][]CommandConfig{cfg.SetupCommands, cfg.Commands, cfg.ShutdownCommands} {
		for _, c := range commands {
			for _, field := range []struct{ name, value string }{
				{"restartAfter", c.RestartAfter}, {"startAfter", c.StartAfter}, {"duration", c.Duration},
			} {
				if _, err := parseDurationField(field.name, field.value, c.Name); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func parseDurationField(field, value, commandName string) (time.Duration, error) {
	if value == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(value)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid duration %q for %s in command %q: expected a non-negative Go duration", value, field, commandName)
	}
	return d, nil
}
