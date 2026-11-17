//go:build !linux

package edge

import (
	"context"

	"picus/internal/edgeproto"
)

// containerListeners: containers with network namespaces of their own are a Linux thing.
func (c *collector) containerListeners(context.Context, *processNames) []edgeproto.Listener {
	return nil
}
