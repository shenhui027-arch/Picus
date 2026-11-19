//go:build !linux

package edge

import "errors"

func secTCPSockets(_ *secEnv) ([]secSocket, error) {
	return nil, errors.ErrUnsupported
}

func secProcTCPSockets(_ *secEnv, _ int) ([]secSocket, error) {
	return nil, errors.ErrUnsupported
}

func secSocketOwners(_ *secEnv) map[string]int {
	return map[string]int{}
}

func secTCPCoverage(e *secEnv) string { return "" }

func secSameNetNS(e *secEnv) bool { return false }
