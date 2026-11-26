//go:build !linux

package edge

import (
	"errors"
	"os"
)

var errChangePlatform = errors.New("unsupported_platform")

func syncChangeDir(string) error                        { return nil }
func openChangeDir(string, bool) (*os.File, error)      { return nil, errChangePlatform }
func openChangeFile(*os.File, string) (*os.File, error) { return nil, errChangePlatform }
func changeFileOwner(*os.File) (int, int, error)        { return 0, 0, errChangePlatform }
func changeDiskFree(string) int64                       { return 0 }
func lockChangeDir(*os.File) error                      { return errChangePlatform }
func isChangeLockBusy(error) bool                       { return false }
func packageManagerBusy(string) bool                    { return true }
func replaceChangeFile(*os.File, *os.File, []byte, string, uint32, int, int) error {
	return errChangePlatform
}
