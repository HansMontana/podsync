package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
)

func TestRunCLIParserInvocationContract(t *testing.T) {
	type invocation struct {
		name        string
		args        []string
		help        string
		failure     string
		quiet       bool
		invalidHost bool
	}
	var tests []invocation
	for _, spelling := range helpOptionSpellings() {
		for _, suffix := range []string{"", "=false", "=anything"} {
			help := spelling + suffix
			tests = append(tests,
				invocation{
					name: "help stops before malformed options " + help,
					args: []string{"refresh", "--plain=false", "-plain", help, "--bogus", "-d", "--"},
					help: "refresh",
				},
				invocation{
					name:    "unknown before help is quiet " + help,
					args:    []string{"verify", "--bogus", help, "-q"},
					failure: "flag provided but not defined: -bogus",
					quiet:   true,
				},
				invocation{
					name:    "unknown before help is diagnostic " + help,
					args:    []string{"sync", "--bogus", help},
					failure: "flag provided but not defined: -bogus",
				},
				invocation{
					name:    "invalid value before help is quiet " + help,
					args:    []string{"update", "--max-download-mib", "invalid", help, "-q"},
					failure: "invalid value",
					quiet:   true,
				},
				invocation{
					name:    "invalid value before help is diagnostic " + help,
					args:    []string{"sync", "--dry-run=invalid", help},
					failure: "invalid boolean value",
				},
			)
		}
		for _, command := range []string{"refresh", "update", "sync", "verify"} {
			tests = append(tests,
				invocation{
					name:        command + " help-looking root loads host config " + spelling,
					args:        []string{command, "-d", spelling},
					failure:     "load host config",
					invalidHost: true,
				},
			)
		}
		tests = append(tests,
			invocation{
				name:        "equals help-looking temp directory loads host config " + spelling,
				args:        []string{"update", "--temp-dir=" + spelling},
				failure:     "load host config",
				invalidHost: true,
			},
			invocation{
				name:    "help-looking numeric value fails before later help " + spelling,
				args:    []string{"update", "-m", spelling, "--help", "-q"},
				failure: "invalid value",
				quiet:   true,
			},
		)
	}
	tests = append(tests,
		invocation{name: "empty equals help", args: []string{"verify", "--h=", "--bogus"}, help: "verify"},
		invocation{name: "true equals help", args: []string{"update", "--help=true", "--bogus"}, help: "update"},
		invocation{name: "global quiet before command", args: []string{"-q", "verify", "--bogus", "--help"}, failure: "flag provided but not defined: -bogus", quiet: true},
		invocation{name: "global quiet after parser stops", args: []string{"verify", "--bogus", "-d", "-q", "--help"}, failure: "flag provided but not defined: -bogus", quiet: true},
		invocation{name: "global quiet last value wins", args: []string{"-q", "verify", "--bogus", "--help", "--quiet=false"}, failure: "flag provided but not defined: -bogus"},
		invocation{name: "recognized option consumes quiet", args: []string{"verify", "-d", "-q", "--bogus", "--help"}, failure: "flag provided but not defined: -bogus"},
		invocation{name: "refresh root consumes help before error", args: []string{"refresh", "-d", "--help", "--bogus", "--h"}, failure: "flag provided but not defined: -bogus"},
		invocation{name: "sync temp directory consumes help before error", args: []string{"sync", "-T", "--h", "--bogus", "--help", "-q"}, failure: "flag provided but not defined: -bogus", quiet: true},
		invocation{name: "config consumes help before error", args: []string{"validate-device-config", "-c", "-help", "--bogus", "--h"}, failure: "flag provided but not defined: -bogus"},
		invocation{name: "equals root consumes help", args: []string{"verify", "--device-root=--help", "--bogus", "--h", "-q"}, failure: "flag provided but not defined: -bogus", quiet: true},
		invocation{name: "positional stops parsing", args: []string{"verify", "unexpected", "-d", "--", "--help"}, failure: "unexpected argument"},
		invocation{name: "lone hyphen stops parsing", args: []string{"refresh", "-", "-plain=invalid", "--help", "-q"}, failure: "unexpected argument", quiet: true},
		invocation{name: "unknown stops before missing value and delimiter", args: []string{"verify", "--bogus", "-d", "--", "--help", "-q"}, failure: "flag provided but not defined: -bogus"},
		invocation{name: "invalid value stops before missing value and delimiter", args: []string{"update", "-m", "invalid", "-d", "--", "--help"}, failure: "invalid value"},
		invocation{name: "delimiter prevents quiet and help", args: []string{"verify", "--", "--help", "-q"}, failure: "unexpected argument"},
		invocation{name: "delimiter cannot be a required value", args: []string{"verify", "--device-root", "--", "--help", "-q"}, failure: "flag needs an argument: --device-root"},
		invocation{name: "help before delimiter missing value", args: []string{"verify", "--h", "-d", "--", "--bogus"}, help: "verify"},
		invocation{name: "invalid plain before help", args: []string{"verify", "--plain=false", "-plain=invalid", "--help", "-q"}, failure: "invalid value for --plain", quiet: true},
	)

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			logDirectory := invocationTestLogDirectory(t)
			configHome := filepath.Join(os.Getenv("HOME"), "config")
			t.Setenv("XDG_CONFIG_HOME", configHome)
			t.Setenv("APPDATA", configHome)
			if test.invalidHost {
				configPath, err := hostconfig.DefaultPath()
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(configPath, []byte("[cache]\nmax_size_mib = -1\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			code, stdout, stderr := runCLIWithCapturedStreams(t, test.args)
			if test.help != "" {
				if code != 0 || !strings.Contains(stdout, "Usage: podsync "+test.help) || stderr != "" {
					t.Fatalf("runCLI(%v) = %d/%q/%q; want successful help only on stdout", test.args, code, stdout, stderr)
				}
				if _, err := os.Stat(logDirectory); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("successful help created invocation-log directory: %v", err)
				}
				return
			}
			if code != 1 || stdout != "" {
				t.Fatalf("runCLI(%v) = %d/%q/%q; want failure without stdout", test.args, code, stdout, stderr)
			}
			if test.quiet && stderr != "" {
				t.Fatalf("quiet parser failure wrote to stderr: %q", stderr)
			}
			if !test.quiet && !strings.Contains(stderr, test.failure) {
				t.Fatalf("stderr = %q; want %q", stderr, test.failure)
			}
			entries, err := os.ReadDir(logDirectory)
			if err != nil || countLogs(entries) != 1 {
				t.Fatalf("failure logs = %v, error %v; want one", entries, err)
			}
			assertInvocationLogContains(t, logDirectory, test.failure)
			assertInvocationLogContains(t, logDirectory, "Command outcome: failure")
			if test.invalidHost {
				assertInvocationLogContains(t, logDirectory, "maximum cache size must not be negative")
			}
		})
	}
}
