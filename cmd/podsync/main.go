package main

import (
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
	command := commandName(args)
	settings := hostconfig.Default()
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
	interactive := updateRendererEnabled(args, quiet, outputOptions.Plain, configErr == nil && logDirectoryErr == nil, isatty.IsTerminal(os.Stderr.Fd()), os.Getenv("TERM"))
	mode := logging.OutputMirror
	if quiet {
		mode = logging.OutputQuiet
	} else if interactive {
		mode = logging.OutputFileOnly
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

type commandOutputOptions struct {
	Quiet bool
	Plain bool
}

func parseOutputOptions(args []string) ([]string, commandOutputOptions, error) {
	filtered := make([]string, 0, len(args))
	var options commandOutputOptions
	var optionErr error
	command := ""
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
		if command == "update" {
			value, matched, err = outputBooleanOption(arg, "--plain", "-p")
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

func outputBooleanOption(arg, long, short string) (bool, bool, error) {
	if arg == long || arg == short {
		return true, true, nil
	}
	for _, prefix := range []string{long + "=", short + "="} {
		if strings.HasPrefix(arg, prefix) {
			value, err := strconv.ParseBool(strings.TrimPrefix(arg, prefix))
			return value, true, err
		}
	}
	return false, false, nil
}

func consumesOptionValue(arg string) bool {
	if strings.Contains(arg, "=") {
		return false
	}
	switch arg {
	case "--config", "-config", "-c",
		"--device-root", "-device-root", "-d",
		"--temp-dir", "-temp-dir", "-T",
		"--max-download-mib", "-max-download-mib", "-m",
		"--id", "-id", "-i":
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
	case "feed":
		if len(args) > 1 && args[1] == "list" {
			return "feed-list"
		}
		return "feed"
	case "validate-device-config", "validate-host-config", "install-device-config", "install-host-config", "reconcile", "refresh", "update", "status", "verify", "playlist", "briefing", "sync":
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
	if args[0] == "feed" && len(args) == 1 {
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
	case "install-device-config", "reconcile", "refresh", "update", "status", "verify", "feed", "playlist", "briefing", "sync":
		return true
	default:
		return false
	}
}
