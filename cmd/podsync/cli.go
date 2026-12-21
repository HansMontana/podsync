package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/version"
)

func runContext(ctx context.Context, args []string) error {
	if len(args) == 0 {
		printUsage(os.Stdout)
		return nil
	}
	if args[0] == "--help" || args[0] == "-h" {
		printUsage(os.Stdout)
		return nil
	}
	if args[0] == "version" || args[0] == "--version" || args[0] == "-V" {
		if len(args) > 1 {
			return fmt.Errorf("unexpected argument")
		}
		fmt.Println(versionText())
		return nil
	}
	if args[0] == "help" {
		if len(args) > 2 {
			return fmt.Errorf("unexpected argument")
		}
		if len(args) == 1 {
			printUsage(os.Stdout)
			return nil
		}
		return printCommandHelp(args[1])
	}
	switch args[0] {
	case "validate-device-config":
		return validateDeviceConfig(args[1:])
	case "validate-host-config":
		return validateHostConfig(args[1:])
	case "install-device-config":
		return installDeviceConfig(ctx, args[1:])
	case "install-host-config":
		return installHostConfig(args[1:])
	case "refresh":
		return refresh(ctx, args[1:])
	case "update":
		return update(ctx, args[1:])
	case "status":
		return status(ctx, args[1:])
	case "verify":
		return verify(ctx, args[1:])
	case "sync":
		return sync(ctx, args[1:])
	default:
		return fmt.Errorf("unknown command\n\n%s", usageText())
	}
}

func usageText() string {
	return `Usage: podsync <command> [options]

Commands:
  validate-device-config  Validate device configuration without changing a device.
  validate-host-config    Validate host configuration without installing it.
  install-device-config   Install device configuration and reconcile its sources.
  install-host-config     Install host configuration in the OS user config directory.
  refresh                 Reconcile and refresh all configured source feeds.
  update                  Refresh feeds, sync selected media, and verify the device.
  status                  Show device state and playback summary.
  verify                  Verify manifest-managed device files without changing them.
  sync                    Download selected audio and apply device files.
  version                 Show the podsync version.

Options:
  -h, --help       Show help.
  -V, --version    Show the podsync version.
  -q, --quiet      Suppress podsync diagnostics and progress on stderr.

Use "podsync help <command>" for details. Commands with options also accept
"podsync <command> --help".`
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, usageText())
}

func printCommandHelp(command string) error {
	text, err := commandHelpText(command)
	if err != nil {
		return fmt.Errorf("unknown help topic\n\n%s", usageText())
	}
	fmt.Println(text)
	return nil
}

func commandHelpText(command string) (string, error) {
	description, knownCommand := commandDescription(command)
	if !knownCommand {
		return "", fmt.Errorf("unknown help topic")
	}

	flags, hasCommandOptions := newCommandFlagSet(command, hostconfig.Default())
	if !hasCommandOptions {
		usage := "Usage: podsync " + command
		if command == "version" {
			usage = "Usage: podsync version or podsync -V, --version"
		}
		flags.flags = newFlagSet(command, usage)
	}
	flags.flags.description = description
	var output bytes.Buffer
	flags.flags.printHelp(&output)
	return strings.TrimSuffix(output.String(), "\n"), nil
}

func commandDescription(command string) (string, bool) {
	switch command {
	case "validate-device-config":
		return "Validate device configuration without changing a device or fetching feeds.", true
	case "validate-host-config":
		return "Validate host configuration without installing it.", true
	case "install-device-config":
		return "Install device configuration and reconcile its source feeds.", true
	case "install-host-config":
		return "Install host configuration in the OS user configuration directory.", true
	case "refresh":
		return "Reconcile and refresh all source feeds in the installed device configuration.", true
	case "update":
		return "Refresh feeds, sync selected media, and verify the device.", true
	case "status":
		return "Show feed, episode, and playback counts.", true
	case "verify":
		return "Verify manifest-managed device files without changing them.", true
	case "sync":
		return "Apply the installed device configuration's selected audio, playlists, and managed-file cleanup.", true
	case "version":
		return "Show the podsync version.", true
	default:
		return "", false
	}
}

type commandFlagSet struct {
	flags             *commandFlags
	configPath        *string
	deviceRoot        *string
	tempDir           *string
	maxDownloadMiB    *int64
	dryRun            *bool
	repairMetadata    *bool
	extractVideoAudio *bool
	plain             *bool
}

func newCommandFlagSet(command string, settings hostconfig.Config) (commandFlagSet, bool) {
	var result commandFlagSet
	switch command {
	case "validate-device-config":
		result.flags = newFlagSet(command, "Usage: podsync validate-device-config [options]")
		result.configPath = result.flags.StringOption("config", "c", "", "`PATH` required path to device TOML configuration")
	case "validate-host-config":
		result.flags = newFlagSet(command, "Usage: podsync validate-host-config [options]")
		result.configPath = result.flags.StringOption("config", "c", "", "`PATH` required path to host TOML configuration")
	case "install-device-config":
		result.flags = newFlagSet(command, "Usage: podsync install-device-config [options]")
		result.deviceRoot = result.flags.StringOption("device-root", "d", settings.Device.Root, "`PATH` mounted iPod root (auto-detected if omitted)")
		result.configPath = result.flags.StringOption("config", "c", "", "`PATH` required path to device TOML configuration to install")
	case "install-host-config":
		result.flags = newFlagSet(command, "Usage: podsync install-host-config [options]")
		result.configPath = result.flags.StringOption("config", "c", "", "`PATH` required path to host TOML configuration to install")
	case "refresh":
		result.flags = newFlagSet(command, "Usage: podsync refresh [options]")
		result.deviceRoot = result.flags.StringOption("device-root", "d", settings.Device.Root, "`PATH` mounted iPod root (auto-detected if omitted)")
		result.plain = result.flags.BoolOption("plain", "p", false, "use append-only diagnostics without inline progress or terminal styling")
	case "update":
		result.flags = newFlagSet(command, "Usage: podsync update [options]")
		result.deviceRoot = result.flags.StringOption("device-root", "d", settings.Device.Root, "`PATH` mounted iPod root (auto-detected if omitted)")
		result.tempDir = result.flags.StringOption("temp-dir", "T", settings.Temp.Directory, "`PATH` host parent directory for temporary staging files")
		result.maxDownloadMiB = result.flags.Int64Option("max-download-mib", "m", settings.Downloads.MaxSizeMiB, "`MiB` maximum media download size per episode")
		result.repairMetadata = result.flags.BoolOption("repair-metadata", "r", false, "check selected existing MP3 tags and fill missing podcast metadata fields")
		result.extractVideoAudio = result.flags.BoolOption("extract-video-audio", "e", false, "extract audio from video responses for audio-declared feeds")
		result.plain = result.flags.BoolOption("plain", "p", false, "use append-only diagnostics without inline progress or terminal styling")
	case "status":
		result.flags = newFlagSet(command, "Usage: podsync status [options]")
		result.deviceRoot = result.flags.StringOption("device-root", "d", settings.Device.Root, "`PATH` mounted iPod root (auto-detected if omitted)")
	case "verify":
		result.flags = newFlagSet(command, "Usage: podsync verify [options]")
		result.deviceRoot = result.flags.StringOption("device-root", "d", settings.Device.Root, "`PATH` mounted iPod root (auto-detected if omitted)")
		result.plain = result.flags.BoolOption("plain", "p", false, "use append-only diagnostics without inline progress or terminal styling")
	case "sync":
		result.flags = newFlagSet(command, "Usage: podsync sync [options]")
		result.deviceRoot = result.flags.StringOption("device-root", "d", settings.Device.Root, "`PATH` mounted iPod root (auto-detected if omitted)")
		result.tempDir = result.flags.StringOption("temp-dir", "T", settings.Temp.Directory, "`PATH` host parent directory for temporary staging files")
		result.maxDownloadMiB = result.flags.Int64Option("max-download-mib", "m", settings.Downloads.MaxSizeMiB, "`MiB` maximum media download size per episode")
		result.dryRun = result.flags.BoolOption("dry-run", "n", false, "preview the planned sync without downloading media or applying device changes")
		result.flags.AddAlias("no-action", "dry-run")
		result.repairMetadata = result.flags.BoolOption("repair-metadata", "r", false, "check selected existing MP3 tags and fill missing podcast metadata fields")
		result.extractVideoAudio = result.flags.BoolOption("extract-video-audio", "e", false, "extract audio from video responses for audio-declared feeds")
		result.plain = result.flags.BoolOption("plain", "p", false, "use append-only diagnostics without inline progress or terminal styling")
	default:
		return commandFlagSet{}, false
	}
	result.flags.description, _ = commandDescription(command)
	return result, true
}

func optionFlagParts(arg string) (name, value string, hasValue, ok bool) {
	name, value, hasValue = strings.Cut(arg, "=")
	if strings.HasPrefix(name, "--") {
		name = strings.TrimPrefix(name, "--")
	} else if strings.HasPrefix(name, "-") {
		name = strings.TrimPrefix(name, "-")
	} else {
		return "", "", false, false
	}
	if name == "" || strings.HasPrefix(name, "-") {
		return "", "", false, false
	}
	return name, value, hasValue, true
}

func isHelpOption(arg string) bool {
	name, _, _, ok := optionFlagParts(arg)
	return ok && (name == "h" || name == "help")
}

func registeredOption(flags *flag.FlagSet, arg string) (*flag.Flag, string, bool) {
	if flags == nil {
		return nil, "", false
	}
	name, value, hasValue, ok := optionFlagParts(arg)
	if !ok {
		return nil, "", false
	}
	return flags.Lookup(name), value, hasValue
}

func flagTakesValue(item *flag.Flag) bool {
	if item == nil {
		return false
	}
	boolean, ok := item.Value.(interface{ IsBoolFlag() bool })
	return !ok || !boolean.IsBoolFlag()
}

func commandParsingState(command string, args []string) (active, needsValue bool) {
	set, ok := newCommandFlagSet(command, hostconfig.Config{})
	if !ok {
		return false, false
	}
	help, err := set.parse(args, io.Discard)
	if err == nil {
		return !help && set.flags.NArg() == 0, false
	}
	if len(args) == 0 {
		return false, false
	}
	last, _, hasValue := registeredOption(set.flags.FlagSet, args[len(args)-1])
	if last == nil || hasValue || !flagTakesValue(last) {
		return false, false
	}

	// A valid probe distinguishes a dangling final value flag from an earlier parse error.
	probeArgs := append(append([]string(nil), args...), "0")
	probe, _ := newCommandFlagSet(command, hostconfig.Config{})
	help, err = probe.parse(probeArgs, io.Discard)
	if err != nil || help || probe.flags.NArg() != 0 {
		return false, false
	}
	return true, true
}

func (set commandFlagSet) parse(args []string, helpOutput io.Writer) (bool, error) {
	if helpOutput == nil {
		return parseFlags(set.flags, args)
	}
	set.flags.SetOutput(helpOutput)
	return parseFlagsWithHelpOutput(set.flags, args, helpOutput)
}

func versionText() string {
	return "podsync " + version.Version
}

type commandFlags struct {
	*flag.FlagSet
	aliases     map[string]string
	shortName   map[string]string
	usage       string
	description string
}

type partialCompletionError struct {
	err error
}

func (err *partialCompletionError) Error() string {
	return err.err.Error()
}

func (err *partialCompletionError) Unwrap() error { return err.err }

func partialCompletion(err error) error {
	if err == nil {
		return nil
	}
	if existing, ok := err.(*partialCompletionError); ok {
		return existing
	}
	return &partialCompletionError{err: err}
}

func commandExitCode(err error) int {
	if err == nil {
		return 0
	}
	var partial *partialCompletionError
	if errors.As(err, &partial) {
		return 2
	}
	return 1
}

func newFlagSet(name, usage string) *commandFlags {
	flags := &commandFlags{
		FlagSet:   flag.NewFlagSet(name, flag.ContinueOnError),
		aliases:   make(map[string]string),
		shortName: make(map[string]string),
		usage:     usage,
	}
	flags.SetOutput(commandDiagnosticOutput())
	flags.Usage = func() {
		flags.printHelp(flags.Output())
	}
	return flags
}

func (flags *commandFlags) printHelp(output io.Writer) {
	fmt.Fprintln(output, flags.usage)
	fmt.Fprintln(output)
	fmt.Fprintln(output, flags.description)
	fmt.Fprintln(output)
	if flags.printDefaults(output) {
		fmt.Fprintln(output)
	}
	fmt.Fprintln(output, "Global options:")
	if flags.Name() != "version" {
		fmt.Fprintf(output, "  %-48s %s\n", "-h, --help", "show this help")
	}
	fmt.Fprintf(output, "  %-48s %s\n", "-q, --quiet", "suppress podsync diagnostics and progress on stderr")
}

func (flags *commandFlags) StringOption(name, shorthand, value, usage string) *string {
	result := flags.FlagSet.String(name, value, usage)
	flags.addAlias(name, shorthand)
	return result
}

func (flags *commandFlags) BoolOption(name, shorthand string, value bool, usage string) *bool {
	result := flags.FlagSet.Bool(name, value, usage)
	flags.addAlias(name, shorthand)
	return result
}

func (flags *commandFlags) Int64Option(name, shorthand string, value int64, usage string) *int64 {
	result := flags.FlagSet.Int64(name, value, usage)
	flags.addAlias(name, shorthand)
	return result
}

func (flags *commandFlags) AddAlias(name, target string) {
	flags.addAlias(target, name)
}

func (flags *commandFlags) addAlias(target, alias string) {
	primary := flags.Lookup(target)
	if primary == nil {
		panic(fmt.Sprintf("cannot alias unregistered flag %q", target))
	}
	flags.Var(primary.Value, alias, "")
	flags.aliases[alias] = target
	if len(alias) == 1 {
		flags.shortName[target] = alias
	}
}

func (flags *commandFlags) printDefaults(output io.Writer) bool {
	var primary []*flag.Flag
	flags.VisitAll(func(item *flag.Flag) {
		if _, alias := flags.aliases[item.Name]; !alias {
			primary = append(primary, item)
		}
	})
	sort.Slice(primary, func(i, j int) bool { return primary[i].Name < primary[j].Name })
	if len(primary) == 0 {
		return false
	}
	fmt.Fprintln(output, "Options:")
	for _, item := range primary {
		var names []string
		if shorthand := flags.shortName[item.Name]; shorthand != "" {
			names = append(names, "-"+shorthand)
		}
		names = append(names, "--"+item.Name)
		var longAliases []string
		for alias, target := range flags.aliases {
			if target == item.Name && len(alias) > 1 {
				longAliases = append(longAliases, "--"+alias)
			}
		}
		sort.Strings(longAliases)
		names = append(names, longAliases...)
		name, usage := flag.UnquoteUsage(item)
		option := strings.Join(names, ", ")
		if name != "" {
			option += " " + name
			if strings.HasPrefix(usage, name+" ") {
				usage = strings.TrimSpace(strings.TrimPrefix(usage, name))
			}
		}
		if item.DefValue != "" && item.DefValue != "false" && item.DefValue != "0" && item.DefValue != "0s" {
			usage += " (default " + item.DefValue + ")"
		}
		fmt.Fprintf(output, "  %-48s %s\n", option, usage)
	}
	return true
}

func parseFlags(flags *commandFlags, args []string) (bool, error) {
	return parseFlagsWithHelpOutput(flags, args, os.Stdout)
}

func parseFlagsWithHelpOutput(flags *commandFlags, args []string, helpOutput io.Writer) (bool, error) {
	for _, arg := range args {
		if isHelpOption(arg) {
			flags.SetOutput(helpOutput)
			break
		}
	}
	if err := validateRequiredFlagValues(flags.FlagSet, args); err != nil {
		fmt.Fprintln(flags.Output(), err)
		return false, err
	}
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return true, nil
	}
	if err == nil && flags.NArg() > 0 {
		return false, fmt.Errorf("unexpected argument")
	}
	return false, err
}

func validateRequiredFlagValues(flags *flag.FlagSet, args []string) error {
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			break
		}
		// A preceding value-taking option skips its value, so only parser-visible help ends validation.
		if isHelpOption(arg) {
			return nil
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" || strings.Contains(arg, "=") {
			continue
		}
		item, _, hasValue := registeredOption(flags, arg)
		if item == nil || hasValue || !flagTakesValue(item) {
			continue
		}
		if index+1 < len(args) {
			if args[index+1] == "--" {
				return fmt.Errorf("flag needs an argument: %s", arg)
			}
			index++
		}
	}
	return nil
}
