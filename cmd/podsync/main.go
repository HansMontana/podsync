package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/httpclient"
	"github.com/HansMontana/podsync/internal/adapters/logging"
)

type httpClientContextKey struct{}

const mediaDownloadTimeout = 2 * time.Hour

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
	logger := commandLogger("cli")
	started := time.Now()
	command := "help"
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	logger.Info("Starting podsync command " + command)
	settings := hostconfig.Default()
	if commandUsesHostConfig(os.Args[1:]) {
		var err error
		settings, err = hostconfig.LoadDefault()
		if err != nil {
			logger.Error("Command failed: load host config: " + err.Error())
			os.Exit(1)
		}
	}
	if err := runWithSettings(os.Args[1:], nil, settings); err != nil {
		exitCode := commandExitCode(err)
		if exitCode == 2 {
			logger.Warn("Command completed with partial success: " + err.Error())
		} else {
			logger.Error("Command failed: " + err.Error())
		}
		os.Exit(exitCode)
	}
	logger.Info(fmt.Sprintf("Command %s complete", command))
	logger.Info(fmt.Sprintf("Command time: %s", time.Since(started).Round(time.Millisecond)))
}

func commandLogger(component string) *logging.Logger {
	return logging.New(os.Stderr).WithComponent(component)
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
