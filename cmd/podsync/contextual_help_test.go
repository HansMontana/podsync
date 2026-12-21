package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
)

func TestRunCLIHelpLookingTempDirectoryValuesStillLoadHostConfig(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "separate -h", args: []string{"update", "--temp-dir", "-h"}},
		{name: "separate --h", args: []string{"update", "--temp-dir", "--h"}},
		{name: "separate -help", args: []string{"update", "--temp-dir", "-help"}},
		{name: "separate --help", args: []string{"update", "--temp-dir", "--help"}},
		{name: "equals -h", args: []string{"update", "--temp-dir=-h"}},
		{name: "equals --h", args: []string{"update", "--temp-dir=--h"}},
		{name: "equals -help", args: []string{"update", "--temp-dir=-help"}},
		{name: "equals --help", args: []string{"update", "--temp-dir=--help"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			logDirectory := invocationTestLogDirectory(t)
			home, err := os.UserHomeDir()
			if err != nil {
				t.Fatal(err)
			}
			configHome := filepath.Join(home, "host-config")
			t.Setenv("XDG_CONFIG_HOME", configHome)
			t.Setenv("APPDATA", configHome)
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

			code, _, _ := runCLIWithCapturedStreams(t, test.args)
			if code != 1 {
				t.Fatalf("runCLI(%v) exit code = %d, want 1", test.args, code)
			}
			assertInvocationLogContains(t, logDirectory, "load host config")
			assertInvocationLogContains(t, logDirectory, "maximum cache size must not be negative")
		})
	}
}

func TestRunCLIHelpLookingDeviceRootValuesKeepParserErrorRouting(t *testing.T) {
	for _, spelling := range helpOptionSpellings() {
		for _, equals := range []bool{false, true} {
			for _, quiet := range []bool{false, true} {
				name := spelling + "/separate/nonquiet"
				deviceRoot := []string{"-d", spelling}
				if equals {
					name = spelling + "/equals/nonquiet"
					deviceRoot = []string{"-d=" + spelling}
				}
				if quiet {
					name = strings.TrimSuffix(name, "nonquiet") + "quiet"
				}
				args := append([]string{"verify"}, deviceRoot...)
				args = append(args, "--bogus")
				if quiet {
					args = append(args, "-q")
				}
				t.Run(name, func(t *testing.T) {
					logDirectory := invocationTestLogDirectory(t)
					code, stdout, stderr := runCLIWithCapturedStreams(t, args)
					if code != 1 || stdout != "" {
						t.Fatalf("runCLI(%v) = %d, stdout %q; want parser failure without help output", args, code, stdout)
					}
					if quiet && stderr != "" {
						t.Fatalf("quiet parser failure stderr = %q, want empty", stderr)
					}
					if !quiet && !strings.Contains(stderr, "flag provided but not defined: -bogus") {
						t.Fatalf("nonquiet parser failure stderr = %q, want unknown-option diagnostic", stderr)
					}
					assertInvocationLogContains(t, logDirectory, "flag provided but not defined: -bogus")
				})
			}
		}
	}
}
