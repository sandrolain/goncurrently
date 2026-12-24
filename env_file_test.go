//go:build unix

package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeEnvFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestApplyEnvFilesPrecedence(t *testing.T) {
	global := writeEnvFile(t, "A=global\nB=global\nC=global\n")
	local := writeEnvFile(t, "B=local\nC=local\n")
	command := func() []CommandConfig {
		return []CommandConfig{{Name: "x", EnvFile: local, Env: map[string]string{"C": "inline"}}, {Name: "plain"}}
	}
	cfg := Config{EnvFile: global, SetupCommands: command(), Commands: command(), ShutdownCommands: command()}
	if err := applyEnvFiles(&cfg); err != nil {
		t.Fatal(err)
	}
	for _, commands := range [][]CommandConfig{cfg.SetupCommands, cfg.Commands, cfg.ShutdownCommands} {
		if want := map[string]string{"A": "global", "B": "local", "C": "inline"}; !maps.Equal(commands[0].Env, want) {
			t.Errorf("env = %v, want %v", commands[0].Env, want)
		}
		if want := map[string]string{"A": "global", "B": "global", "C": "global"}; !maps.Equal(commands[1].Env, want) {
			t.Errorf("env without overrides = %v, want %v", commands[1].Env, want)
		}
	}
}

func TestReadEnvFileSyntax(t *testing.T) {
	path := writeEnvFile(t, "# comment\n\nexport PLAIN=one\nQUOTED=\"two words\"\nLITERAL='$PLAIN'\nEXPANDED=${PLAIN}-x\nEMPTY=\nTRAILING=v # note\nCRLF=yes\r\n")
	got, err := readEnvFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"PLAIN": "one", "QUOTED": "two words", "LITERAL": "$PLAIN", "EXPANDED": "one-x", "EMPTY": "", "TRAILING": "v", "CRLF": "yes"}
	if !maps.Equal(got, want) {
		t.Errorf("env = %q, want %q", got, want)
	}
}

func TestCLIEnvFile(t *testing.T) {
	t.Setenv("ENV_FILE_A", "inherited")
	path := writeEnvFile(t, "ENV_FILE_A=file\nENV_FILE_B=file\n")
	print := `{cmd: sh, args: [-c, 'echo "$ENV_FILE_A/$ENV_FILE_B"'], env: {ENV_FILE_B: inline}}`
	yaml := fmt.Sprintf("envFile: %q\nsetupCommands: [%s]\ncommands: [%s]\nshutdownCommands: [%s]", path, print, print, print)
	if out := startCLI(t, yaml).finish(t, 0); strings.Count(out, "file/inline") != 3 {
		t.Errorf("env file not applied to every phase:\n%s", out)
	}
}

func TestCLIEnvFileErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.env")
	invalid := writeEnvFile(t, "OK=1\nmy secret-value\n")
	for _, tc := range []struct{ name, global, local, want string }{
		{"missing global", missing, "", missing},
		{"missing for command", "", missing, `command "bad"`},
		{"invalid syntax", "", invalid, "not a valid .env file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			yaml := fmt.Sprintf("envFile: %q\nsetupCommands: [{cmd: echo, args: [unexpected]}]\ncommands: [{name: bad, cmd: 'true', envFile: %q}]", tc.global, tc.local)
			out := startCLI(t, yaml).finish(t, 1)
			if !strings.Contains(out, tc.want) || strings.Contains(out, "unexpected") || strings.Contains(out, "secret-value") {
				t.Errorf("incorrect env file error:\n%s", out)
			}
		})
	}
}
