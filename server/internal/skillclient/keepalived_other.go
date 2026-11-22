//go:build !linux

package skillclient

import (
	"context"
	"io"

	"picus/internal/skilltool"
)

func readKeepalived(context.Context, *skilltool.KeepalivedRequest, int, io.Writer) error {
	return Errorf(KindConfig, "Keepalived inspection is only supported on Linux")
}

func probeKeepalived(context.Context, *Target, keepalivedDriver) (string, error) {
	return "", Errorf(KindConfig, "Keepalived inspection is only supported on Linux")
}

func keepalivedVersion(context.Context) (Detected, error) {
	return Detected{}, Errorf(KindConfig, "Keepalived inspection is only supported on Linux")
}
