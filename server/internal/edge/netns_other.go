//go:build !linux

package edge

import (
	"context"

	"picus/internal/edgeproto"
)

// Containers with network namespaces of their own are a Linux thing.

func scanProcesses(context.Context, procReader) *procScan {
	return &procScan{namespaces: map[string][]nsMember{}, containerOf: map[int32]string{},
		members: map[string][]int32{}, scopes: map[string]string{}}
}

func namespaceSockets(context.Context, procReader, *procScan, func(int32) string) ([]edgeproto.Listener, []sock) {
	return nil, nil
}
