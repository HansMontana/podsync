package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	devicefs "github.com/HansMontana/podsync/internal/adapters/devicefs"
	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/httpclient"
	"github.com/HansMontana/podsync/internal/adapters/logging"
	"github.com/HansMontana/podsync/internal/version"
	"github.com/mattn/go-isatty"
)

type httpClientContextKey struct{}

const mediaDownloadTimeout = 2 * time.Hour

var invocationPotentialDeviceRoots = devicefs.PotentialRoots

func withHTTPClient(ctx context.Context, client *http.Client) context.Context {
	return context.WithValue(ctx, httpClientContextKey{}, client)
}

func httpClientFromContext(ctx context.Context) *http.Client {
	if client, ok := ctx.Value(httpClientContextKey{}).(*http.Client); ok && client != nil {
		return client
	}
	return httpclient.New(10 * time.Minute)
}

func mediaDownloadHTTPClient(client *http.Client) *http.Client {
	copy := *client
	if copy.Timeout < mediaDownloadTimeout {
		copy.Timeout = mediaDownloadTimeout
	}
	return httpclient.WithPerHostLimit(&copy, 1)
}

func main() {
	os.Exit(runCLI(os.Args[1:]))
}

func runCLI(rawArgs []string) int {
	started := time.Now()
	args, outputOptions, optionErr := parseOutputOptions(rawArgs)
	quiet := outputOptions.Quiet
	settings := hostconfig.Default()
	if optionErr == nil && printHelpWithoutInvocationLog(args, settings) {
		return 0
	}
	command := commandName(args)
	var configErr error
	if commandUsesHostConfig(args) {
		settings, configErr = hostconfig.LoadDefault()
	}
	deviceRoots, rootsErr := invocationDeviceRoots(args, settings)
	home, homeErr := os.UserHomeDir()
	var logDirectory string
	var logDirectoryErr error
	if homeErr == nil {
		logDirectory, logDirectoryErr = logging.LogDirectory(runtime.GOOS, home, os.Getenv("XDG_STATE_HOME"))
	} else {
		logDirectoryErr = homeErr
	}
	interactive := commandRendererEnabled(args, quiet, outputOptions.Plain, optionErr == nil && configErr == nil && logDirectoryErr == nil, isatty.IsTerminal(os.Stderr.Fd()), os.Getenv("TERM"))
	mode := logging.OutputMirror
	if quiet {
		mode = logging.OutputQuiet
	}
	var invocation *logging.InvocationLog
	var logErr error
	if logDirectoryErr == nil {
		invocation, logErr = logging.OpenInvocationLog(logging.InvocationOptions{
			Directory:   logDirectory,
			Command:     command,
			Version:     version.Version,
			DeviceRoots: deviceRoots,
			Console:     os.Stderr,
			Mode:        mode,
			StartedAt:   started,
		})
	} else {
		logErr = logDirectoryErr
	}
	diagnosticOutput := io.Writer(os.Stderr)
	if quiet {
		diagnosticOutput = io.Discard
	}
	var logger *logging.Logger
	if invocation != nil {
		logger = invocation.Logger()
	} else {
		logger = logging.New(diagnosticOutput)
	}
	if rootsErr != nil {
		logger.WithComponent("cli").Warn("Mounted device discovery unavailable: " + rootsErr.Error())
	}
	restoreRuntime := setCommandRuntime(logger, diagnosticOutput, quiet, invocation, interactive)
	defer restoreRuntime()
	restorePlain := setCommandPlain(outputOptions.Plain)
	defer restorePlain()
	if logErr != nil {
		interactive = false
		setCommandInteractive(false)
		logger.Warn("Persistent invocation logging unavailable: " + logErr.Error())
		logger.WithComponent("cli").Info("Starting podsync command " + command)
	}

	var commandErr error
	if optionErr != nil {
		if !quiet {
			if help, err := commandHelpText(command); err == nil {
				_, _ = fmt.Fprintln(commandDiagnosticOutput(), help)
			} else {
				printUsage(commandDiagnosticOutput())
			}
		}
		commandErr = optionErr
	} else if configErr != nil {
		commandErr = fmt.Errorf("load host config: %w", configErr)
	} else {
		commandErr = runWithSettings(args, nil, settings)
	}
	exitCode := commandExitCode(commandErr)
	outcome := "success"
	if commandErr != nil {
		if exitCode == 2 {
			outcome = "partial success"
			logger.WithComponent("cli").Warn("Command completed with partial success: " + commandErr.Error())
		} else {
			outcome = "failure"
			logger.WithComponent("cli").Error("Command failed: " + commandErr.Error())
		}
		if invocation != nil && !quiet {
			logger.WithComponent("cli").Info("Diagnostic log: " + invocation.Path())
		}
	} else if invocation == nil {
		logger.WithComponent("cli").Info(fmt.Sprintf("Command %s complete", command))
	}
	if invocation != nil {
		if err := invocation.Finish(outcome, time.Since(started)); err != nil && !quiet && commandPresentationSafe() {
			if invocation.FileError() != nil {
				invocation.SetOutputMode(logging.OutputMirror)
				if warning := invocation.FileFailureWarning(); warning != "" {
					_, _ = io.WriteString(os.Stderr, warning)
				}
			} else {
				message := logging.SanitizeTerminalText("podsync: warning: finalize invocation log: " + err.Error() + "\n")
				_, _ = io.WriteString(os.Stderr, message)
			}
		}
	} else {
		logger.WithComponent("cli").Info("Command outcome: " + outcome)
		logger.WithComponent("cli").Info(fmt.Sprintf("Command duration: %s", time.Since(started).Round(time.Millisecond)))
	}
	return exitCode
}

func printHelpWithoutInvocationLog(args []string, settings hostconfig.Config) bool {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		printUsage(os.Stdout)
		return true
	}
	if args[0] == "help" {
		switch len(args) {
		case 1:
			printUsage(os.Stdout)
			return true
		case 2:
			if text, err := commandHelpText(args[1]); err == nil {
				fmt.Fprintln(os.Stdout, text)
				return true
			}
		}
		return false
	}

	// A help token only triggers a side-effect-free parse preflight. The
	// parser's successful help result, not the token itself, skips logging.
	hasHelpOption := false
	for _, arg := range args[1:] {
		if arg == "-h" || arg == "--help" {
			hasHelpOption = true
			break
		}
	}
	if !hasHelpOption {
		return false
	}
	flags, knownCommand := newCommandFlagSet(args[0], settings)
	if !knownCommand {
		return false
	}
	var output bytes.Buffer
	help, err := flags.parse(args[1:], &output)
	if err != nil || !help {
		return false
	}
	_, _ = io.Copy(os.Stdout, &output)
	return true
}

type commandOutputOptions struct {
	Quiet bool
	Plain bool
}

func parseOutputOptions(args []string) ([]string, commandOutputOptions, error) {
	filtered := make([]string, 0, len(args))
	var options commandOutputOptions
	var optionErr error
	command := ""
	commandIndex := -1
	plainOptionsStopped := false
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			filtered = append(filtered, args[index:]...)
			break
		}
		if consumesOptionValue(arg) {
			filtered = append(filtered, arg)
			if !strings.Contains(arg, "=") && index+1 < len(args) && args[index+1] != "--" {
				index++
				filtered = append(filtered, args[index])
			}
			continue
		}
		if command == "" && !strings.HasPrefix(arg, "-") {
			command = arg
			commandIndex = index
		} else if commandIndex >= 0 && index > commandIndex && (arg == "-h" || arg == "--help" || arg == "-" || !strings.HasPrefix(arg, "-")) {
			plainOptionsStopped = true
		}
		value, matched, err := outputBooleanOption(arg, "--quiet", "-q")
		if matched {
			if err != nil {
				if optionErr == nil {
					optionErr = fmt.Errorf("invalid value for --quiet: %w", err)
				}
				continue
			}
			options.Quiet = value
			continue
		}
		if !plainOptionsStopped && (command == "refresh" || command == "update" || command == "sync" || command == "verify") {
			value, matched, err = outputBooleanOption(arg, "--plain", "-p", "-plain", "--p")
			if matched {
				if err != nil {
					if optionErr == nil {
						optionErr = fmt.Errorf("invalid value for --plain: %w", err)
					}
					continue
				}
				options.Plain = value
				continue
			}
		}
		filtered = append(filtered, arg)
	}
	return filtered, options, optionErr
}

func outputBooleanOption(arg, long, short string, aliases ...string) (bool, bool, error) {
	for _, spelling := range append([]string{long, short}, aliases...) {
		if arg == spelling {
			return true, true, nil
		}
		if strings.HasPrefix(arg, spelling+"=") {
			value, err := strconv.ParseBool(strings.TrimPrefix(arg, spelling+"="))
			return value, true, err
		}
	}
	return false, false, nil
}

func consumesOptionValue(arg string) bool {
	if strings.Contains(arg, "=") {
		return false
	}
	name := arg
	if strings.HasPrefix(name, "--") {
		name = strings.TrimPrefix(name, "--")
	} else if strings.HasPrefix(name, "-") {
		name = strings.TrimPrefix(name, "-")
	} else {
		return false
	}
	switch name {
	case "config", "c",
		"device-root", "d",
		"temp-dir", "T",
		"max-download-mib", "m":
		return true
	default:
		return false
	}
}

func commandName(args []string) string {
	if len(args) == 0 {
		return "help"
	}
	switch args[0] {
	case "--help", "-h":
		return "help"
	case "--version", "-V", "version":
		return "version"
	case "help":
		return "help"
	case "validate-device-config", "validate-host-config", "install-device-config", "install-host-config", "refresh", "update", "status", "verify", "sync":
		return args[0]
	default:
		return "unknown"
	}
}

func invocationDeviceRoots(args []string, settings hostconfig.Config) ([]string, error) {
	var roots []string
	if settings.Device.Root != "" {
		roots = append(roots, settings.Device.Root)
	}
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			break
		}
		if consumesOptionValue(arg) {
			if arg == "-d" || arg == "--device-root" || arg == "-device-root" {
				if index+1 < len(args) && args[index+1] != "--" {
					roots = append(roots, args[index+1])
				}
			}
			if index+1 < len(args) && args[index+1] != "--" {
				index++
			}
			continue
		}
		for _, prefix := range []string{"--device-root=", "-device-root=", "-d="} {
			if strings.HasPrefix(arg, prefix) {
				roots = append(roots, strings.TrimPrefix(arg, prefix))
			}
		}
	}
	potential, err := invocationPotentialDeviceRoots()
	if err != nil {
		return roots, err
	}
	roots = append(roots, potential...)
	return uniqueDeviceRoots(roots), nil
}

func uniqueDeviceRoots(roots []string) []string {
	seen := make(map[string]struct{}, len(roots))
	unique := make([]string, 0, len(roots))
	for _, root := range roots {
		if root == "" {
			continue
		}
		if _, exists := seen[root]; exists {
			continue
		}
		seen[root] = struct{}{}
		unique = append(unique, root)
	}
	return unique
}

func run(args []string) error {
	return runWithSettings(args, nil, hostconfig.Default())
}

func runWithSettings(args []string, client *http.Client, settings hostconfig.Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if client == nil {
		client = httpclient.New(10 * time.Minute)
	}
	ctx = withHTTPClient(ctx, client)
	return runContext(withHostConfig(ctx, settings), args)
}

func runWithHTTPClient(args []string, client *http.Client) error {
	return runWithSettings(args, client, hostconfig.Default())
}

func commandUsesHostConfig(args []string) bool {
	if len(args) == 0 {
		return false
	}
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			return false
		}
	}
	switch args[0] {
	case "validate-device-config", "validate-host-config", "install-host-config":
		return false
	case "install-device-config", "refresh", "update", "status", "verify", "sync":
		return true
	default:
		return false
	}
}
