package edge

import (
	"context"
	"encoding/json"
	"time"

	"picus/internal/edgeproto"
)

func diskUsageMethod(slots chan struct{}) Method {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p edgeproto.DiskUsageParams
		if err := decodeParams(raw, &p); err != nil {
			return nil, err
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			return nil, reasonError{edgeproto.CodeBusy, errBusy}
		}
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		return readDiskUsage(ctx, p.Mountpoint)
	}
}
