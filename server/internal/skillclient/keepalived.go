package skillclient

import (
	"context"
	"io"

	"picus/internal/skilltool"
)

type keepalivedDriver struct{}

func init() { Register(keepalivedDriver{}) }

func (keepalivedDriver) Protocol() string { return skilltool.ProtocolKeepalived }

func (keepalivedDriver) Run(ctx context.Context, t *Target, call Call, out io.Writer) error {
	if v := skilltool.CheckRequest(t.Component, call.Request); v != nil {
		return v
	}
	return outputError(t, ctx, readKeepalived(ctx, call.Request.Keepalived, call.rowLimit(), out))
}

func (driver keepalivedDriver) Probe(ctx context.Context, t *Target) (string, error) {
	return probeKeepalived(ctx, t, driver)
}

func (keepalivedDriver) Version(ctx context.Context, t *Target) (Detected, error) {
	return keepalivedVersion(ctx)
}
