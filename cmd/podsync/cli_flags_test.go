package main

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
)

func TestCommandFlagAliasesShareValuesAndAppearTogetherInHelp(t *testing.T) {
	newSyncFlags := func(output *bytes.Buffer) (*commandFlags, *string, *string, *int64, *bool) {
		flags := newFlagSet("sync", "Usage: podsync sync [options]")
		deviceRoot := flags.StringOption("device-root", "d", "", "`PATH` mounted device root")
		tempDir := flags.StringOption("temp-dir", "T", "", "`PATH` host temporary directory")
		maxDownload := flags.Int64Option("max-download-mib", "m", 3072, "`MiB` per-episode limit")
		dryRun := flags.BoolOption("dry-run", "n", false, "preview without changes")
		flags.AddAlias("no-action", "dry-run")
		flags.SetOutput(output)
		return flags, deviceRoot, tempDir, maxDownload, dryRun
	}

	tests := []struct {
		name            string
		args            []string
		wantDeviceRoot  string
		wantTempDir     string
		wantMaxDownload int64
		wantDryRun      bool
	}{
		{
			name:            "short options",
			args:            []string{"-d", "/media/ipod", "-T", "/tmp/podsync", "-m", "64", "-n"},
			wantDeviceRoot:  "/media/ipod",
			wantTempDir:     "/tmp/podsync",
			wantMaxDownload: 64,
			wantDryRun:      true,
		},
		{
			name:            "long options and no-action alias",
			args:            []string{"--device-root=/media/ipod", "--temp-dir=/tmp/podsync", "--max-download-mib=128", "--no-action"},
			wantDeviceRoot:  "/media/ipod",
			wantTempDir:     "/tmp/podsync",
			wantMaxDownload: 128,
			wantDryRun:      true,
		},
		{
			name:            "single dash long options remain accepted",
			args:            []string{"-device-root", "/media/ipod", "-temp-dir", "/tmp/podsync", "-max-download-mib", "256", "-dry-run"},
			wantDeviceRoot:  "/media/ipod",
			wantTempDir:     "/tmp/podsync",
			wantMaxDownload: 256,
			wantDryRun:      true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			flags, deviceRoot, tempDir, maxDownload, dryRun := newSyncFlags(&bytes.Buffer{})
			if help, err := parseFlags(flags, test.args); err != nil || help {
				t.Fatalf("parseFlags() = help %v, error %v", help, err)
			}
			if *deviceRoot != test.wantDeviceRoot || *tempDir != test.wantTempDir || *maxDownload != test.wantMaxDownload || *dryRun != test.wantDryRun {
				t.Fatalf("parsed values: device=%q temp=%q max=%d dry-run=%v", *deviceRoot, *tempDir, *maxDownload, *dryRun)
			}
		})
	}

	var output bytes.Buffer
	flags, _, _, _, _ := newSyncFlags(&output)
	flags.Usage()
	for _, want := range []string{
		"Options:",
		"-d, --device-root PATH",
		"-T, --temp-dir PATH",
		"-m, --max-download-mib MiB",
		"-n, --dry-run, --no-action",
		"Global options:",
		"-h, --help",
		"-q, --quiet",
	} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("help output does not contain %q:\n%s", want, output.String())
		}
	}
	if strings.Index(output.String(), "Global options:") < strings.Index(output.String(), "Options:") {
		t.Fatalf("global options appear before command options:\n%s", output.String())
	}
}

func TestCommandExitCodesDistinguishPartialAndFatalFailures(t *testing.T) {
	if got := commandExitCode(nil); got != 0 {
		t.Fatalf("success exit code = %d, want 0", got)
	}
	if got := commandExitCode(errors.New("fatal")); got != 1 {
		t.Fatalf("fatal exit code = %d, want 1", got)
	}
	if got := commandExitCode(partialCompletion(errors.New("one episode unavailable"))); got != 2 {
		t.Fatalf("partial exit code = %d, want 2", got)
	}
}

func helpOptionSpellings() []string {
	return []string{"-h", "--h", "-help", "--help"}
}

func TestOutputOptionsParseAliasesPlacementAndPrecedence(t *testing.T) {
	type outputTest struct {
		name      string
		args      []string
		wantArgs  []string
		wantQuiet bool
		wantPlain bool
		wantErr   bool
	}
	tests := []outputTest{
		{name: "quiet long before command", args: []string{"--quiet", "update"}, wantArgs: []string{"update"}, wantQuiet: true},
		{name: "quiet short after command", args: []string{"update", "-q"}, wantArgs: []string{"update"}, wantQuiet: true},
		{name: "quiet explicit false", args: []string{"update", "--quiet=false"}, wantArgs: []string{"update"}},
		{name: "plain short", args: []string{"update", "-p", "-e"}, wantArgs: []string{"update", "-e"}, wantPlain: true},
		{name: "plain long", args: []string{"update", "--plain"}, wantArgs: []string{"update"}, wantPlain: true},
		{name: "plain long explicit false", args: []string{"update", "--plain=false"}, wantArgs: []string{"update"}},
		{name: "plain single-dash long spelling", args: []string{"update", "-plain"}, wantArgs: []string{"update"}, wantPlain: true},
		{name: "quiet overrides plain", args: []string{"update", "-p", "-q"}, wantArgs: []string{"update"}, wantQuiet: true, wantPlain: true},
		{name: "last repeated boolean wins", args: []string{"update", "-p", "--plain=false", "--quiet", "-q=false"}, wantArgs: []string{"update"}},
		{name: "refresh reported mixed plain order false", args: []string{"refresh", "-plain", "--plain=false"}, wantArgs: []string{"refresh"}},
		{name: "refresh reported mixed plain order true", args: []string{"refresh", "--plain=false", "-plain"}, wantArgs: []string{"refresh"}, wantPlain: true},
		{name: "update mixed plain spellings last wins", args: []string{"update", "-p=false", "-plain", "--plain=false"}, wantArgs: []string{"update"}},
		{name: "sync mixed plain spellings last wins", args: []string{"sync", "--plain=false", "-p", "-plain=false"}, wantArgs: []string{"sync"}},
		{name: "invalid single-dash long plain value", args: []string{"refresh", "-plain=maybe"}, wantArgs: []string{"refresh"}, wantErr: true},
		{name: "invalid plain before help remains invalid", args: []string{"refresh", "-plain=maybe", "--help"}, wantArgs: []string{"refresh", "--help"}, wantErr: true},
		{name: "positional argument stops plain preprocessing", args: []string{"refresh", "unexpected", "-plain=maybe"}, wantArgs: []string{"refresh", "unexpected", "-plain=maybe"}},
		{name: "quiet remains global after help", args: []string{"help", "sync", "-q"}, wantArgs: []string{"help", "sync"}, wantQuiet: true},
		{name: "quiet remains global after positional argument", args: []string{"refresh", "unexpected", "-q"}, wantArgs: []string{"refresh", "unexpected"}, wantQuiet: true},
		{name: "lone hyphen stops plain preprocessing", args: []string{"refresh", "-", "-plain=maybe"}, wantArgs: []string{"refresh", "-", "-plain=maybe"}},
		{name: "quiet takes precedence after plain", args: []string{"refresh", "-p", "unexpected", "-q"}, wantArgs: []string{"refresh", "unexpected"}, wantQuiet: true, wantPlain: true},
		{name: "option value resembling quiet", args: []string{"update", "--device-root", "--quiet"}, wantArgs: []string{"update", "--device-root", "--quiet"}},
		{name: "device root delimiter remains separate", args: []string{"update", "-d", "--", "-p"}, wantArgs: []string{"update", "-d", "--", "-p"}},
		{name: "long device root delimiter remains separate", args: []string{"update", "--device-root", "--", "-p"}, wantArgs: []string{"update", "--device-root", "--", "-p"}},
		{name: "equals value resembling quiet", args: []string{"update", "--config=--quiet"}, wantArgs: []string{"update", "--config=--quiet"}},
		{name: "end of options", args: []string{"update", "--", "--quiet", "--plain"}, wantArgs: []string{"update", "--", "--quiet", "--plain"}},
		{name: "invalid quiet value", args: []string{"update", "--quiet=maybe"}, wantArgs: []string{"update"}, wantErr: true},
		{name: "invalid plain value", args: []string{"update", "-p=no"}, wantArgs: []string{"update"}, wantErr: true},
		{name: "invalid output option preserves device arguments", args: []string{"--quiet=maybe", "update", "-d", "/synthetic/ipod"}, wantArgs: []string{"update", "-d", "/synthetic/ipod"}, wantErr: true},
		{name: "sync plain long option", args: []string{"sync", "--plain"}, wantArgs: []string{"sync"}, wantPlain: true},
		{name: "sync plain short option", args: []string{"sync", "-p"}, wantArgs: []string{"sync"}, wantPlain: true},
		{name: "refresh plain long option", args: []string{"refresh", "--plain"}, wantArgs: []string{"refresh"}, wantPlain: true},
		{name: "refresh plain short option", args: []string{"refresh", "-p"}, wantArgs: []string{"refresh"}, wantPlain: true},
		{name: "verify plain long option", args: []string{"verify", "--plain"}, wantArgs: []string{"verify"}, wantPlain: true},
		{name: "verify plain short option", args: []string{"verify", "-p"}, wantArgs: []string{"verify"}, wantPlain: true},
		{name: "verify plain explicit false", args: []string{"verify", "--plain=false"}, wantArgs: []string{"verify"}},
		{name: "verify quiet overrides plain", args: []string{"verify", "-p", "-q"}, wantArgs: []string{"verify"}, wantQuiet: true, wantPlain: true},
		{name: "verify positional stops plain preprocessing", args: []string{"verify", "unexpected", "-plain=maybe"}, wantArgs: []string{"verify", "unexpected", "-plain=maybe"}},
		{name: "verify option value resembling quiet", args: []string{"verify", "--device-root", "--quiet"}, wantArgs: []string{"verify", "--device-root", "--quiet"}},
		{name: "verify registered alias consumes quiet-looking value", args: []string{"verify", "--d", "--quiet"}, wantArgs: []string{"verify", "--d", "--quiet"}},
		{name: "unknown command does not consume option-looking values", args: []string{"unknown", "--device-root", "--quiet"}, wantArgs: []string{"unknown", "--device-root"}, wantQuiet: true},
		{name: "verify unexpected argument leaves quiet global", args: []string{"verify", "unexpected", "--d", "--quiet"}, wantArgs: []string{"verify", "unexpected", "--d"}, wantQuiet: true},
		{name: "verify unregistered config does not consume quiet", args: []string{"verify", "--c", "--quiet"}, wantArgs: []string{"verify", "--c"}, wantQuiet: true},
		{name: "verify root value resembling plain", args: []string{"verify", "--d", "--plain", "--help"}, wantArgs: []string{"verify", "--d", "--plain", "--help"}},
		{name: "lone hyphen stops command option values but quiet remains global", args: []string{"verify", "-", "--d", "--quiet"}, wantArgs: []string{"verify", "-", "--d"}, wantQuiet: true},
		{name: "help stops command option values but quiet remains global", args: []string{"verify", "--help", "--d", "--quiet"}, wantArgs: []string{"verify", "--help", "--d"}, wantQuiet: true},
		{name: "update temp dir value resembling plain", args: []string{"update", "--temp-dir", "--plain", "--help"}, wantArgs: []string{"update", "--temp-dir", "--plain", "--help"}},
		{name: "sync max download value resembling plain", args: []string{"sync", "--max-download-mib", "--plain", "--help"}, wantArgs: []string{"sync", "--max-download-mib", "--plain", "--help"}},
		{name: "refresh root value resembling plain", args: []string{"refresh", "--device-root", "--plain", "--help"}, wantArgs: []string{"refresh", "--device-root", "--plain", "--help"}},
		{name: "unknown option stops command preprocessing", args: []string{"verify", "--temp-dir", "--plain"}, wantArgs: []string{"verify", "--temp-dir", "--plain"}},
		{name: "unknown option leaves quiet global", args: []string{"verify", "--c", "--d", "--quiet"}, wantArgs: []string{"verify", "--c", "--d"}, wantQuiet: true},
		{name: "invalid update value stops command preprocessing", args: []string{"update", "--max-download-mib", "invalid", "--device-root", "--quiet"}, wantArgs: []string{"update", "--max-download-mib", "invalid", "--device-root"}, wantQuiet: true},
		{name: "invalid sync value leaves quiet global", args: []string{"sync", "--dry-run=invalid", "--temp-dir", "--quiet"}, wantArgs: []string{"sync", "--dry-run=invalid", "--temp-dir"}, wantQuiet: true},
		{name: "unknown refresh option leaves quiet global", args: []string{"refresh", "--max-download-mib", "--device-root", "--quiet"}, wantArgs: []string{"refresh", "--max-download-mib", "--device-root"}, wantQuiet: true},
		{name: "verify delimiter preserves following output options", args: []string{"verify", "--", "-q", "-p"}, wantArgs: []string{"verify", "--", "-q", "-p"}},
		{name: "refresh quiet overrides plain", args: []string{"refresh", "--plain", "--quiet"}, wantArgs: []string{"refresh"}, wantQuiet: true, wantPlain: true},
		{name: "refresh invalid plain value", args: []string{"refresh", "--plain=maybe"}, wantArgs: []string{"refresh"}, wantErr: true},
		{name: "plain remains command scoped", args: []string{"status", "--plain"}, wantArgs: []string{"status", "--plain"}},
	}
	for _, spelling := range helpOptionSpellings() {
		for _, command := range []string{"refresh", "verify"} {
			tests = append(tests, outputTest{
				name:     command + " " + spelling + " stops plain preprocessing",
				args:     []string{command, spelling, "-plain=maybe"},
				wantArgs: []string{command, spelling, "-plain=maybe"},
			})
		}
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args, options, err := parseOutputOptions(test.args)
			if (err != nil) != test.wantErr {
				t.Fatalf("parseOutputOptions() error = %v, wantErr %v", err, test.wantErr)
			}
			if !slices.Equal(args, test.wantArgs) || options.Quiet != test.wantQuiet || options.Plain != test.wantPlain {
				t.Fatalf("parseOutputOptions() = %v, %+v; want %v quiet=%v plain=%v", args, options, test.wantArgs, test.wantQuiet, test.wantPlain)
			}
		})
	}
}

func TestOutputPlainAcceptedSpellingsAndLastOptionWins(t *testing.T) {
	spellings := []string{"-p", "--p", "-plain", "--plain"}
	for _, command := range []string{"update", "sync", "refresh", "verify"} {
		for _, spelling := range spellings {
			for _, value := range []string{"", "=true", "=false"} {
				t.Run(command+"/"+spelling+value, func(t *testing.T) {
					args, options, err := parseOutputOptions([]string{command, spelling + value})
					if err != nil {
						t.Fatal(err)
					}
					want := value != "=false"
					if !slices.Equal(args, []string{command}) || options.Plain != want {
						t.Fatalf("parseOutputOptions() = %v, plain=%v; want command only, plain=%v", args, options.Plain, want)
					}
				})
			}
		}

		for _, test := range []struct {
			name string
			args []string
			want bool
		}{
			{name: "long then alias false", args: []string{command, "--plain", "--p=false"}},
			{name: "alias then long false", args: []string{command, "--p", "--plain=false"}},
			{name: "single-dash alias then double-dash long", args: []string{command, "-plain=false", "--p"}, want: true},
			{name: "double-dash alias then short false", args: []string{command, "--p", "-p=false"}},
		} {
			t.Run(command+"/"+test.name, func(t *testing.T) {
				args, options, err := parseOutputOptions(test.args)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(args, []string{command}) || options.Plain != test.want {
					t.Fatalf("parseOutputOptions() = %v, plain=%v; want plain=%v", args, options.Plain, test.want)
				}
			})
		}
	}
}

func TestParseFlagsRejectsDelimiterAsRequiredOptionValue(t *testing.T) {
	for _, option := range []string{"-d", "--device-root"} {
		t.Run(option, func(t *testing.T) {
			flags := newFlagSet("test", "Usage: test")
			deviceRoot := flags.StringOption("device-root", "d", "", "mounted device root")
			if _, err := parseFlags(flags, []string{option, "--", "-p"}); err == nil {
				t.Fatal("parseFlags() accepted -- as a device-root value")
			}
			if *deviceRoot != "" {
				t.Fatalf("device root = %q, want it to remain unset", *deviceRoot)
			}
		})
	}
}

func TestRequiredValueValidationRespectsHelpParsingBoundary(t *testing.T) {
	type parseTest struct {
		name     string
		args     []string
		wantHelp bool
		wantErr  bool
		wantRoot string
	}
	var tests []parseTest
	for _, spelling := range helpOptionSpellings() {
		tests = append(tests,
			parseTest{name: "help before later missing value " + spelling, args: []string{spelling, "-d", "--"}, wantHelp: true},
			parseTest{name: "missing value before help delimiter " + spelling, args: []string{"-d", "--", spelling}, wantErr: true},
			parseTest{name: "help token consumed as option value " + spelling, args: []string{"-d", spelling}, wantRoot: spelling},
		)
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			flags, _ := newCommandFlagSet("verify", hostconfig.Config{})
			var output bytes.Buffer
			help, err := flags.parse(test.args, &output)
			if help != test.wantHelp || (err != nil) != test.wantErr {
				t.Fatalf("parse() = help %v, error %v; want help %v, error %v (%q)", help, err, test.wantHelp, test.wantErr, output.String())
			}
			if got := *flags.deviceRoot; got != test.wantRoot {
				t.Fatalf("device root = %q, want %q", got, test.wantRoot)
			}
		})
	}
}

func TestParserVisibleHelpOptionRespectsCommandArgumentContext(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{name: "recognized option consumes help spelling", args: []string{"-d", "-help"}},
		{name: "equals value consumes help spelling", args: []string{"-d=-help"}},
		{name: "positional argument stops parsing", args: []string{"unexpected", "--help"}},
		{name: "lone hyphen stops parsing", args: []string{"-", "--help"}},
		{name: "delimiter stops parsing", args: []string{"--", "--help"}},
		{name: "unknown option retains existing help routing", args: []string{"--bogus", "--help"}, want: true},
	}
	for _, spelling := range helpOptionSpellings() {
		tests = append(tests,
			struct {
				name string
				args []string
				want bool
			}{name: "help spelling " + spelling, args: []string{spelling}, want: true},
			struct {
				name string
				args []string
				want bool
			}{name: "equals help spelling " + spelling, args: []string{spelling + "=false"}, want: true},
		)
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			flags, _ := newCommandFlagSet("verify", hostconfig.Config{})
			if got := parserVisibleHelpOption(flags.flags.FlagSet, test.args); got != test.want {
				t.Fatalf("parserVisibleHelpOption(%v) = %v, want %v", test.args, got, test.want)
			}
		})
	}
}

func TestInvocationDeviceRootsParsesAliasesWithoutReadingOptionValuesAsRoots(t *testing.T) {
	for _, args := range [][]string{
		{"update", "-d", "/synthetic/ipod"},
		{"update", "--d", "/synthetic/ipod"},
		{"update", "--device-root=/synthetic/ipod"},
		{"update", "-d=/synthetic/ipod"},
		{"update", "--config", "-d"},
		{"update", "-d", "--", "-p"},
		{"update", "--device-root", "--", "-p"},
	} {
		roots, err := invocationDeviceRoots(args, hostconfig.Config{})
		if err != nil {
			t.Fatal(err)
		}
		containsRoot := slices.Contains(roots, "/synthetic/ipod")
		if slices.Contains(args, "--") {
			if slices.Contains(roots, "--") || containsRoot {
				t.Fatalf("end-of-options delimiter or following argument was interpreted as a device root: %v", roots)
			}
			continue
		}
		if args[len(args)-1] == "-d" && containsRoot {
			t.Fatalf("option value -d was interpreted as a device root: %v", roots)
		}
		if args[len(args)-1] != "-d" && !containsRoot {
			t.Fatalf("selected device root missing from %v", roots)
		}
	}
}

func TestInvocationDeviceRootsUsesSelectedCommandAndParsingBoundary(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantRoot bool
	}{
		{name: "recognized device root", args: []string{"verify", "--d", "/synthetic/ipod"}, wantRoot: true},
		{name: "positional stops command options", args: []string{"verify", "unexpected", "--device-root", "/synthetic/ipod"}},
		{name: "unknown command has no registered options", args: []string{"unknown", "--device-root", "/synthetic/ipod"}},
		{name: "unknown option stops command parsing", args: []string{"verify", "--config", "--device-root", "/synthetic/ipod"}},
		{name: "invalid value stops command parsing", args: []string{"update", "--max-download-mib", "invalid", "--device-root", "/synthetic/ipod"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			roots, err := invocationDeviceRoots(test.args, hostconfig.Config{})
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(roots, "/synthetic/ipod"); got != test.wantRoot {
				t.Fatalf("invocationDeviceRoots(%v) contains selected root = %v, want %v", test.args, got, test.wantRoot)
			}
		})
	}
}
