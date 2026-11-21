//go:build !linux

package edge

import "picus/internal/edgeproto"

func (r *replaced) close() {}

func replaceManaged(file, content string, newMode uint32, check func(old []byte, oldOK bool) error) (replaced, error) {
	return replaced{dfd: -1}, errUnsupported
}

func restoreManaged(r replaced) error {
	return errUnsupported
}

func managedState(file string) (reason, detail string) {
	return edgeproto.ReasonNotApplicable, "unsupported_platform"
}
