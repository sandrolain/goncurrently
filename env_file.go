package main

import (
	"fmt"
	"maps"
	"os"

	"github.com/joho/godotenv"
)

// applyEnvFiles merges the global and per-command env files into each command's
// environment. Later sources win: global envFile, command envFile, command env.
func applyEnvFiles(cfg *Config) error {
	global, err := readEnvFile(cfg.EnvFile)
	if err != nil {
		return err
	}
	for _, commands := range [][]CommandConfig{cfg.SetupCommands, cfg.Commands, cfg.ShutdownCommands} {
		for i := range commands {
			c := &commands[i]
			local, err := readEnvFile(c.EnvFile)
			if err != nil {
				return fmt.Errorf("command %q: %w", c.Name, err)
			}
			if len(global)+len(local) == 0 {
				continue
			}
			env := make(map[string]string, len(global)+len(local)+len(c.Env))
			maps.Copy(env, global)
			maps.Copy(env, local)
			maps.Copy(env, c.Env)
			c.Env = env
		}
	}
	return nil
}

func readEnvFile(path string) (map[string]string, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path) // #nosec G304 -- path chosen by the user in the config
	if err != nil {
		return nil, fmt.Errorf("read envFile: %w", err)
	}
	env, err := godotenv.UnmarshalBytes(data)
	if err != nil {
		// The parser error quotes the file, which may contain secrets.
		return nil, fmt.Errorf("envFile %q is not a valid .env file", path)
	}
	return env, nil
}
