package devices

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"picus/internal/edgeproto"
)

// checksums hashes the Edge binaries for the install script. The hash is cached per file and
// recomputed when the file's size or modification time changes, so a 6 MB binary is not read on
// every request and a replaced binary is never reported with its old hash.
type checksums struct {
	dir string

	mu    sync.Mutex
	cache map[string]cachedSum
}

type cachedSum struct {
	size    int64
	modTime time.Time
	sum     string
}

func newChecksums(dir string) *checksums {
	return &checksums{dir: dir, cache: map[string]cachedSum{}}
}

// of returns the lowercase hex SHA-256 of picus-edge-linux-<arch>, or "" when the file is missing
// or unreadable.
func (c *checksums) of(arch string) string {
	path := filepath.Join(c.dir, "picus-edge-linux-"+arch)
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if hit, ok := c.cache[arch]; ok && hit.size == info.Size() && hit.modTime.Equal(info.ModTime()) {
		return hit.sum
	}
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return ""
	}
	sum := hex.EncodeToString(h.Sum(nil))
	c.cache[arch] = cachedSum{size: info.Size(), modTime: info.ModTime(), sum: sum}
	return sum
}

// fill puts the binaries' hashes and the Edge's container socket list into the install script's
// placeholders, so the installer looks where the Edge looks.
func (c *checksums) fill(script []byte) []byte {
	script = bytes.ReplaceAll(script, []byte("__CONTAINER_SOCKETS__"), []byte(strings.Join(edgeproto.ContainerSockets, " ")))
	return fillChecksums(script, c.of("amd64"), c.of("arm64"))
}

// fillChecksums replaces the script's hash placeholders; an empty hash means the architecture is
// not shipped, which the script reports.
func fillChecksums(script []byte, amd64, arm64 string) []byte {
	script = bytes.ReplaceAll(script, []byte("__SHA256_AMD64__"), []byte(amd64))
	return bytes.ReplaceAll(script, []byte("__SHA256_ARM64__"), []byte(arm64))
}
