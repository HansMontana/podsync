package hostconfig

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"

	"github.com/BurntSushi/toml"
)

const (
	defaultMaxDownloadMiB int64 = 5120
	defaultMaxCacheMiB    int64 = 2048
	bytesPerMiB           int64 = 1 << 20
)

type Config struct {
	Device    DeviceConfig   `toml:"device"`
	Staging   StagingConfig  `toml:"staging"`
	Downloads DownloadConfig `toml:"downloads"`
	Cache     CacheConfig    `toml:"cache"`
}

type DeviceConfig struct {
	Root string `toml:"root"`
}

type StagingConfig struct {
	Directory string `toml:"directory"`
}

type DownloadConfig struct {
	MaxSizeMiB int64 `toml:"max_size_mib"`
}

type CacheConfig struct {
	MaxSizeMiB int64 `toml:"max_size_mib"`
}

func Default() Config {
	return Config{
		Downloads: DownloadConfig{MaxSizeMiB: defaultMaxDownloadMiB},
		Cache:     CacheConfig{MaxSizeMiB: defaultMaxCacheMiB},
	}
}

func DefaultPath() (string, error) {
	directory, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate user config directory: %w", err)
	}
	return filepath.Join(directory, "podsync", "config.toml"), nil
}

func (Config) CacheDirectory() (string, error) {
	directory, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locate user cache directory: %w", err)
	}
	path := filepath.Join(directory, "podsync", "episode-cache-v1")
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("user cache directory must be an absolute path")
	}
	return path, nil
}

func LoadDefault() (Config, error) {
	path, err := DefaultPath()
	if err != nil {
		return Config{}, err
	}
	config, err := Load(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return Config{}, err
		}
		config = Default()
	}
	if err := applyEnvironment(&config); err != nil {
		return Config{}, err
	}
	if _, err := config.DownloadLimitBytes(); err != nil {
		return Config{}, err
	}
	if _, err := config.CacheLimitBytes(); err != nil {
		return Config{}, err
	}
	return config, nil
}

func Load(path string) (Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("open host config %q: %w", path, err)
	}
	config := Default()
	metadata, decodeErr := toml.NewDecoder(file).Decode(&config)
	closeErr := file.Close()
	if decodeErr != nil {
		return Config{}, fmt.Errorf("decode host config %q: %w", path, decodeErr)
	}
	if closeErr != nil {
		return Config{}, fmt.Errorf("close host config %q: %w", path, closeErr)
	}
	if undecoded := metadata.Undecoded(); len(undecoded) > 0 {
		return Config{}, fmt.Errorf("unknown host configuration key %q", undecoded[0])
	}
	if err := config.validateFileValues(); err != nil {
		return Config{}, fmt.Errorf("validate host config %q: %w", path, err)
	}
	return config, nil
}

func (c Config) DownloadLimitBytes() (int64, error) {
	return BytesFromMiB(c.Downloads.MaxSizeMiB)
}

func (c Config) CacheLimitBytes() (int64, error) {
	if c.Cache.MaxSizeMiB == 0 {
		return 0, nil
	}
	if c.Cache.MaxSizeMiB < 0 {
		return 0, fmt.Errorf("maximum cache size must not be negative")
	}
	if c.Cache.MaxSizeMiB > math.MaxInt64/bytesPerMiB {
		return 0, fmt.Errorf("maximum cache size overflows bytes")
	}
	return c.Cache.MaxSizeMiB * bytesPerMiB, nil
}

func BytesFromMiB(maxSizeMiB int64) (int64, error) {
	if maxSizeMiB <= 0 {
		return 0, fmt.Errorf("maximum download size must be a positive number of MiB")
	}
	if maxSizeMiB > math.MaxInt64/bytesPerMiB {
		return 0, fmt.Errorf("maximum download size overflows bytes")
	}
	return maxSizeMiB * bytesPerMiB, nil
}

func (c Config) validateFileValues() error {
	if c.Device.Root != "" && !filepath.IsAbs(c.Device.Root) {
		return fmt.Errorf("device.root must be an absolute path")
	}
	if c.Staging.Directory != "" && !filepath.IsAbs(c.Staging.Directory) {
		return fmt.Errorf("staging.directory must be an absolute path")
	}
	_, err := c.DownloadLimitBytes()
	if err != nil {
		return err
	}
	_, err = c.CacheLimitBytes()
	return err
}

func applyEnvironment(config *Config) error {
	if value, exists := os.LookupEnv("PODSYNC_DEVICE_ROOT"); exists && value != "" {
		config.Device.Root = value
	}
	if value, exists := os.LookupEnv("PODSYNC_STAGING"); exists && value != "" {
		config.Staging.Directory = value
	}
	if value, exists := os.LookupEnv("PODSYNC_MAX_DOWNLOAD_MIB"); exists && value != "" {
		limit, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmt.Errorf("parse PODSYNC_MAX_DOWNLOAD_MIB: %w", err)
		}
		config.Downloads.MaxSizeMiB = limit
	}
	if value, exists := os.LookupEnv("PODSYNC_CACHE_MAX_MIB"); exists && value != "" {
		limit, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return fmt.Errorf("parse PODSYNC_CACHE_MAX_MIB: %w", err)
		}
		config.Cache.MaxSizeMiB = limit
	}
	return nil
}
