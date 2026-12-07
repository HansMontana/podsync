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
