package hostconfig

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

const (
	defaultMaxDownloadMiB int64 = 5120
	defaultMaxCacheMiB    int64 = 2048
	bytesPerMiB           int64 = 1 << 20
)

type Config struct {
	Device    DeviceConfig   `toml:"device"`
	Temp      TempConfig     `toml:"temp"`
	Downloads DownloadConfig `toml:"downloads"`
	Cache     CacheConfig    `toml:"cache"`
}

type DeviceConfig struct {
	Root string `toml:"root"`
}

type TempConfig struct {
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
	config, parseErr := Parse(file)
	closeErr := file.Close()
	if parseErr != nil {
		return Config{}, fmt.Errorf("load host config %q: %w", path, parseErr)
	}
	if closeErr != nil {
		return Config{}, fmt.Errorf("close host config %q: %w", path, closeErr)
	}
	return config, nil
}

func Parse(reader io.Reader) (Config, error) {
	config := Default()
	metadata, err := toml.NewDecoder(reader).Decode(&config)
	if err != nil {
		return Config{}, fmt.Errorf("decode host config: %w", err)
	}
	if undecoded := metadata.Undecoded(); len(undecoded) > 0 {
		return Config{}, fmt.Errorf("unknown host configuration key %q", undecoded[0])
	}
	if err := config.validateFileValues(); err != nil {
		return Config{}, fmt.Errorf("validate host config: %w", err)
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
	if c.Temp.Directory != "" && !filepath.IsAbs(c.Temp.Directory) {
		return fmt.Errorf("temp.directory must be an absolute path")
	}
	_, err := c.DownloadLimitBytes()
	if err != nil {
		return err
	}
	_, err = c.CacheLimitBytes()
	return err
}
