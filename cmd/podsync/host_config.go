package main

import (
	"context"

	"github.com/HansMontana/podsync/internal/adapters/hostconfig"
)

type hostConfigContextKey struct{}

func withHostConfig(ctx context.Context, config hostconfig.Config) context.Context {
	return context.WithValue(ctx, hostConfigContextKey{}, config)
}

func hostConfigFromContext(ctx context.Context) hostconfig.Config {
	if config, ok := ctx.Value(hostConfigContextKey{}).(hostconfig.Config); ok {
		return config
	}
	return hostconfig.Default()
}

func hostCacheFromSettings(settings hostconfig.Config, warn func(string)) (string, int64, error) {
	maxBytes, err := settings.CacheLimitBytes()
	if err != nil {
		return "", 0, err
	}
	if maxBytes == 0 {
		return "", 0, nil
	}
	directory, err := settings.CacheDirectory()
	if err != nil {
		if warn != nil {
			warn("episode cache disabled: " + err.Error())
		}
		return "", 0, nil
	}
	return directory, maxBytes, nil
}
