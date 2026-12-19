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
	flags, _ := newCommandFlagSet("validate-device-config", hostconfig.Default())
	if help, err := flags.parse(args, nil); err != nil {
		return err
	} else if help {
		return nil
	}
	if *flags.configPath == "" {
		return fmt.Errorf("--config is required")
	}
	if _, err := tomlconfig.Load(*flags.configPath); err != nil {
		return err
	}
	commandLogger("config").Info("Device configuration is valid")
	return nil
}

func validateHostConfig(args []string) error {
	flags, _ := newCommandFlagSet("validate-host-config", hostconfig.Default())
	if help, err := flags.parse(args, nil); err != nil {
		return err
	} else if help {
		return nil
	}
	if *flags.configPath == "" {
		return fmt.Errorf("--config is required")
	}
	if _, err := hostconfig.Load(*flags.configPath); err != nil {
		return err
	}
	commandLogger("config").Info("Host configuration is valid")
	return nil
}

func installDeviceConfig(ctx context.Context, args []string) error {
	flags, _ := newCommandFlagSet("install-device-config", hostConfigFromContext(ctx))
	if help, err := flags.parse(args, nil); err != nil {
		return err
	} else if help {
		return nil
	}
	if *flags.configPath == "" {
		return fmt.Errorf("--config is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	contents, err := os.ReadFile(*flags.configPath)
	if err != nil {
		return fmt.Errorf("read device configuration: %w", err)
	}
	if _, err := tomlconfig.Parse(bytes.NewReader(contents)); err != nil {
		return fmt.Errorf("validate configuration before installation: %w", err)
	}
	_, err = reconcileDeviceWithLockContext(ctx, *flags.deviceRoot, *flags.configPath, contents, false, nil)
	if err != nil {
		return err
	}
	logger := commandLogger("config")
	logger.Info("Installed device configuration")
	logger.Info("Reconciled source feeds")
	return nil
}

func installHostConfig(args []string) error {
	flags, _ := newCommandFlagSet("install-host-config", hostconfig.Default())
	if help, err := flags.parse(args, nil); err != nil {
		return err
	} else if help {
		return nil
	}
	if *flags.configPath == "" {
		return fmt.Errorf("--config is required")
	}
	contents, err := os.ReadFile(*flags.configPath)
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
