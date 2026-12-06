package server

import (
	"context"

	"github.com/developers-homelab/qalum/internal/logging"
)

// reqIDFromCtx returns the correlation id stored in ctx, or "" if none. Used
// to stamp X-Qalum-Request-Id on responses (OBS-004) and lifecycle logs.
func reqIDFromCtx(ctx context.Context) string {
	return logging.CorrelationFrom(ctx)
}
