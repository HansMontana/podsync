package main

import (
	"bytes"
	"context"
	"fmt"
	"os"

	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
	"github.com/HansMontana/podsync/internal/adapters/tomlconfig"
)

func validateDeviceConfig(args []string) error {
	flags := newFlagSet("validate-device-config", "Usage: podsync validate-device-config -c, --config PATH")
	configPath := flags.StringOption("config", "c", "", "path to device TOML configuration")
	if help, err := parseFlags(flags, args); err != nil {
		return err
	} else if help {
		return nil
	}
	if *configPath == "" {
		return fmt.Errorf("--config is required")
	}
	if _, err := tomlconfig.Load(*configPath); err != nil {
		return err
	}
	commandLogger("config").Info("Device configuration is valid")
	return nil
}

func validateHostConfig(args []string) error {
	flags := newFlagSet("validate-host-config", "Usage: podsync validate-host-config -c, --config PATH")
	configPath := flags.StringOption("config", "c", "", "path to host TOML configuration")
	if help, err := parseFlags(flags, args); err != nil {
		return err
	} else if help {
		return nil
	}
	if *configPath == "" {
		return fmt.Errorf("--config is required")
	}
	if _, err := hostconfig.Load(*configPath); err != nil {
		return err
	}
	commandLogger("config").Info("Host configuration is valid")
	return nil
}

func installDeviceConfig(ctx context.Context, args []string) error {
	flags := newFlagSet("install-device-config", "Usage: podsync install-device-config -c, --config PATH [-d, --device-root PATH]")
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
	contents, err := os.ReadFile(*configPath)
	if err != nil {
		return fmt.Errorf("read device configuration: %w", err)
	}
	if _, err := tomlconfig.Parse(bytes.NewReader(contents)); err != nil {
		return fmt.Errorf("validate configuration before installation: %w", err)
	}
	_, err = reconcileDeviceWithLockContext(ctx, *deviceRoot, *configPath, contents, false, nil)
	if err != nil {
		return err
	}
	logger := commandLogger("config")
	logger.Info("Installed device configuration")
	logger.Info("Reconciled source feeds")
	return nil
}

func installHostConfig(args []string) error {
	flags := newFlagSet("install-host-config", "Usage: podsync install-host-config -c, --config PATH")
	configPath := flags.StringOption("config", "c", "", "path to host TOML configuration to install")
	if help, err := parseFlags(flags, args); err != nil {
		return err
	} else if help {
		return nil
	}
	if *configPath == "" {
		return fmt.Errorf("--config is required")
	}
	contents, err := os.ReadFile(*configPath)
	if err != nil {
		return fmt.Errorf("read host configuration: %w", err)
	}
	if _, err := hostconfig.Parse(bytes.NewReader(contents)); err != nil {
		return fmt.Errorf("validate configuration before installation: %w", err)
	}
	destination, err := hostconfig.DefaultPath()
	if err != nil {
		return err
	}
	if err := tomlconfig.SaveFormatted(destination, contents); err != nil {
		return fmt.Errorf("install host configuration: %w", err)
	}
	commandLogger("config").Info("Installed host configuration at " + destination)
	return nil
}
