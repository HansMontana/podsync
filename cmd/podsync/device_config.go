package main

import (
	"context"
	"fmt"

	"github.com/HansMontana/podsync/internal/adapters/tomlconfig"
)

func configCommand(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		return printCommandHelp("config")
	}
	switch args[0] {
	case "install":
		return installDeviceConfig(ctx, args[1:])
	default:
		return fmt.Errorf("unknown config command %q", args[0])
	}
}

func installDeviceConfig(ctx context.Context, args []string) error {
	flags := newFlagSet("config install", "Usage: podsync config install -c, --config PATH [-d, --device-root PATH]")
	deviceRoot := flags.StringOption("device-root", "d", hostConfigFromContext(ctx).Device.Root, "mounted iPod root (auto-detected if omitted)")
	configPath := flags.StringOption("config", "c", "", "path to device TOML configuration to install")
	if help, err := parseFlags(flags, args); err != nil {
		return err
	} else if help {
		return nil
	}
	if *configPath == "" {
		return fmt.Errorf("--config is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := tomlconfig.Load(*configPath); err != nil {
		return fmt.Errorf("validate configuration before installation: %w", err)
	}
	_, err := reconcileDeviceWithLockContext(ctx, *deviceRoot, *configPath, false, nil)
	if err != nil {
		return err
	}
	logger := commandLogger("config")
	logger.Info("Installed device configuration")
	logger.Info("Reconciled source feeds")
	return nil
}
