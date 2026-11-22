//go:build !linux

package edge

import "io"

func lockConnections(_ string, _ io.Writer) (unlock func(), err error) {
	return func() {}, nil
}
