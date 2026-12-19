package main

import (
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

Use "podsync help <command>" or "podsync <command> --help" for details.`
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
	var text string
	switch command {
	case "validate-device-config":
		text = "Usage: podsync validate-device-config -c, --config PATH\n\nValidate device configuration without changing a device or fetching feeds."
	case "validate-host-config":
		text = "Usage: podsync validate-host-config -c, --config PATH\n\nValidate host configuration without installing it."
	case "install-device-config":
		text = "Usage: podsync install-device-config -c, --config PATH [-d, --device-root PATH]\n\nInstall device configuration and reconcile its source feeds."
	case "install-host-config":
		text = "Usage: podsync install-host-config -c, --config PATH\n\nInstall host configuration in the OS user configuration directory."
	case "refresh":
		text = "Usage: podsync refresh [-d, --device-root PATH]\n\nReconcile and refresh all source feeds in the installed device configuration."
	case "update":
		text = "Usage: podsync update [-d, --device-root PATH] [-T, --temp-dir PATH] [-m, --max-download-mib N] [-r, --repair-metadata] [-e, --extract-video-audio] [-p, --plain]\n\nRefresh feeds, sync selected media, and verify the device."
	case "status":
		text = "Usage: podsync status [-d, --device-root PATH]\n\nShow feed, episode, and playback counts."
	case "verify":
		text = "Usage: podsync verify [-d, --device-root PATH]\n\nVerify manifest-managed device files without changing them."
	case "sync":
		text = "Usage: podsync sync [-d, --device-root PATH] [-T, --temp-dir PATH] [-m, --max-download-mib N] [-n, --dry-run, --no-action] [-r, --repair-metadata] [-e, --extract-video-audio]\n\nApply the installed device configuration's selected audio, playlists, and managed-file cleanup."
	case "version":
		text = "Usage: podsync version or podsync -V, --version\n\nShow the podsync version."
	default:
		return "", fmt.Errorf("unknown help topic")
	}
	text += "\n\nGlobal options:\n  -q, --quiet  Suppress podsync diagnostics and progress on stderr."
	return text, nil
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
		result.flags = newFlagSet(command, "Usage: podsync validate-device-config -c, --config PATH")
		result.configPath = result.flags.StringOption("config", "c", "", "path to device TOML configuration")
	case "validate-host-config":
		result.flags = newFlagSet(command, "Usage: podsync validate-host-config -c, --config PATH")
		result.configPath = result.flags.StringOption("config", "c", "", "path to host TOML configuration")
	case "install-device-config":
		result.flags = newFlagSet(command, "Usage: podsync install-device-config -c, --config PATH [-d, --device-root PATH]")
		result.deviceRoot = result.flags.StringOption("device-root", "d", settings.Device.Root, "mounted iPod root (auto-detected if omitted)")
		result.configPath = result.flags.StringOption("config", "c", "", "path to device TOML configuration to install")
	case "install-host-config":
		result.flags = newFlagSet(command, "Usage: podsync install-host-config -c, --config PATH")
		result.configPath = result.flags.StringOption("config", "c", "", "path to host TOML configuration to install")
	case "refresh":
		result.flags = newFlagSet(command, "Usage: podsync refresh [-d, --device-root PATH]")
		result.deviceRoot = result.flags.StringOption("device-root", "d", settings.Device.Root, "mounted iPod root (auto-detected if omitted)")
	case "update":
		result.flags = newFlagSet(command, "Usage: podsync update [-d, --device-root PATH] [-T, --temp-dir PATH] [-m, --max-download-mib N] [-r, --repair-metadata] [-e, --extract-video-audio] [-p, --plain]")
		result.deviceRoot = result.flags.StringOption("device-root", "d", settings.Device.Root, "mounted iPod root (auto-detected if omitted)")
		result.tempDir = result.flags.StringOption("temp-dir", "T", settings.Temp.Directory, "host-side temporary directory parent")
		result.maxDownloadMiB = result.flags.Int64Option("max-download-mib", "m", settings.Downloads.MaxSizeMiB, "maximum download size in MiB")
		result.repairMetadata = result.flags.BoolOption("repair-metadata", "r", false, "inspect existing MP3 tags and repair missing fields")
		result.extractVideoAudio = result.flags.BoolOption("extract-video-audio", "e", false, "extract audio from video responses for audio-declared feeds")
		result.plain = result.flags.BoolOption("plain", "p", false, "use append-only diagnostic output without animation or styling")
	case "status":
		result.flags = newFlagSet(command, "Usage: podsync status [-d, --device-root PATH]")
		result.deviceRoot = result.flags.StringOption("device-root", "d", settings.Device.Root, "mounted iPod root (auto-detected if omitted)")
	case "verify":
		result.flags = newFlagSet(command, "Usage: podsync verify [-d, --device-root PATH]")
		result.deviceRoot = result.flags.StringOption("device-root", "d", settings.Device.Root, "mounted iPod root (auto-detected if omitted)")
	case "sync":
		result.flags = newFlagSet(command, "Usage: podsync sync [-d, --device-root PATH] [-T, --temp-dir PATH] [-m, --max-download-mib N] [-n, --dry-run, --no-action] [-r, --repair-metadata] [-e, --extract-video-audio]")
		result.deviceRoot = result.flags.StringOption("device-root", "d", settings.Device.Root, "mounted iPod root (auto-detected if omitted)")
		result.tempDir = result.flags.StringOption("temp-dir", "T", settings.Temp.Directory, "host-side temporary directory parent")
		result.maxDownloadMiB = result.flags.Int64Option("max-download-mib", "m", settings.Downloads.MaxSizeMiB, "maximum download size in MiB")
		result.dryRun = result.flags.BoolOption("dry-run", "n", false, "show the sync plan without downloading or changing the device")
		result.flags.AddAlias("no-action", "dry-run")
		result.repairMetadata = result.flags.BoolOption("repair-metadata", "r", false, "inspect existing MP3 tags and repair missing fields")
		result.extractVideoAudio = result.flags.BoolOption("extract-video-audio", "e", false, "extract audio from video responses for audio-declared feeds")
	default:
		return commandFlagSet{}, false
	}
	return result, true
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
	aliases   map[string]string
	shortName map[string]string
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
	}
	flags.SetOutput(commandDiagnosticOutput())
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), "%s\n\nOptions:\n", usage)
		flags.printDefaults()
		fmt.Fprintf(flags.Output(), "  %-48s %s\n", "-h, --help", "show this help")
		fmt.Fprintf(flags.Output(), "  %-48s %s\n", "-q, --quiet", "suppress podsync diagnostics and progress on stderr")
	}
	return flags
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

func (flags *commandFlags) printDefaults() {
	var primary []*flag.Flag
	flags.VisitAll(func(item *flag.Flag) {
		if _, alias := flags.aliases[item.Name]; !alias {
			primary = append(primary, item)
		}
	})
	sort.Slice(primary, func(i, j int) bool { return primary[i].Name < primary[j].Name })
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
		}
		if item.DefValue != "" && item.DefValue != "false" && item.DefValue != "0" && item.DefValue != "0s" {
			usage += " (default " + item.DefValue + ")"
		}
		fmt.Fprintf(flags.Output(), "  %-48s %s\n", option, usage)
	}
}

func parseFlags(flags *commandFlags, args []string) (bool, error) {
	return parseFlagsWithHelpOutput(flags, args, os.Stdout)
}

func parseFlagsWithHelpOutput(flags *commandFlags, args []string, helpOutput io.Writer) (bool, error) {
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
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
		if !strings.HasPrefix(arg, "-") || arg == "-" || strings.Contains(arg, "=") {
			continue
		}
		name := strings.TrimLeft(arg, "-")
		item := flags.Lookup(name)
		if item == nil {
			continue
		}
		if boolean, ok := item.Value.(interface{ IsBoolFlag() bool }); ok && boolean.IsBoolFlag() {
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
