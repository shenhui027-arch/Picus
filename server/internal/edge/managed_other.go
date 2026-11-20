//go:build !linux

package edge

import "picus/internal/edgeproto"

func replaceManaged(file, content string) (replaced, error) {
	return replaced{}, errUnsupported
}

func restoreManaged(file string, r replaced) error {
	return errUnsupported
}

func managedState(file string) (reason, detail string) {
	return edgeproto.ReasonNotApplicable, "unsupported_platform"
}
