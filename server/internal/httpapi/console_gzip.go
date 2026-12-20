package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

const consoleGzipCacheLimit = 16 << 20

// WriteLargeJSON answers with a large JSON body and negotiates gzip for GET requests.
func WriteLargeJSON(w http.ResponseWriter, r *http.Request, value any) {
	h := w.Header()
	addVaryAcceptEncoding(h)
	if r.Method != http.MethodGet || h.Get("Content-Encoding") != "" || !acceptsGzip(r.Header.Values("Accept-Encoding")) {
		WriteJSON(w, http.StatusOK, value)
		return
	}

	writer := acquireGzipWriter(w)
	defer releaseGzipWriter(writer)
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Content-Encoding", "gzip")
	h.Del("Content-Length")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(writer).Encode(value)
	_ = writer.Close()
}

func (s *Server) serveGzipAsset(w http.ResponseWriter, r *http.Request, name string, info fs.FileInfo) bool {
	ext := path.Ext(name)
	if (ext != ".js" && ext != ".css") || info.Size() < 1024 || info.Size() > 8<<20 {
		return false
	}

	addVaryAcceptEncoding(w.Header())
	// ServeContent can leave the compressed length on an empty 412 response.
	if r.Header.Get("Range") != "" || r.Header.Get("If-Match") != "" || r.Header.Get("If-Unmodified-Since") != "" {
		return false
	}
	if !acceptsGzip(r.Header.Values("Accept-Encoding")) {
		return false
	}

	data := s.consoleGzip.get(s.console, name)
	if len(data) == 0 {
		return false
	}
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	http.ServeContent(w, r, name, info.ModTime(), bytes.NewReader(data))
	return true
}

func acceptsGzip(values []string) bool {
	// A negative quality means the coding was not listed.
	gzipQuality, identityQuality, wildcardQuality := -1.0, -1.0, -1.0
	for _, value := range values {
		for item := range strings.SplitSeq(value, ",") {
			coding, params, hasParams := strings.Cut(item, ";")
			var quality *float64
			switch strings.ToLower(strings.TrimSpace(coding)) {
			case "gzip":
				quality = &gzipQuality
			case "identity":
				quality = &identityQuality
			case "*":
				quality = &wildcardQuality
			default:
				continue
			}
			if !hasParams {
				*quality = 1
				continue
			}

			*quality = 0
			key, weight, found := strings.Cut(params, "=")
			if !found || !strings.EqualFold(strings.TrimSpace(key), "q") {
				continue
			}
			weight = strings.TrimSpace(weight)
			whole, fraction, _ := strings.Cut(weight, ".")
			if (whole != "0" && whole != "1") || len(fraction) > 3 || strings.Trim(fraction, "0123456789") != "" {
				continue
			}
			parsed, _ := strconv.ParseFloat(weight, 64)
			if parsed <= 1 {
				*quality = parsed
			}
		}
	}
	if gzipQuality < 0 {
		gzipQuality = wildcardQuality
	}
	return gzipQuality > 0 && gzipQuality >= identityQuality
}

type cachedIndex struct {
	raw  []byte
	gz   []byte
	etag string
}

type consoleGzipCache struct {
	mu    sync.Mutex
	files map[string][]byte
	used  int

	indexOnce sync.Once
	index     map[string]cachedIndex
	indexErr  error
}

func compressBytes(src []byte) []byte {
	var buf bytes.Buffer
	writer := acquireGzipWriter(&buf)
	_, writeErr := writer.Write(src)
	closeErr := writer.Close()
	releaseGzipWriter(writer)
	if writeErr != nil || closeErr != nil || buf.Len() >= len(src) {
		return nil
	}
	return bytes.Clone(buf.Bytes())
}

func buildCachedIndex(raw []byte) cachedIndex {
	sum := sha256.Sum256(raw)
	entry := cachedIndex{
		raw:  raw,
		etag: `W/"` + hex.EncodeToString(sum[:]) + `"`,
	}
	if len(raw) > gzipMinBytes {
		entry.gz = compressBytes(raw)
	}
	return entry
}

func (c *consoleGzipCache) initIndex(console fs.FS) {
	if console == nil {
		return
	}
	c.indexOnce.Do(func() {
		raw, err := fs.ReadFile(console, "index.html")
		if err != nil {
			c.indexErr = err
			return
		}
		variants := make(map[string]cachedIndex, 3)
		variants[""] = buildCachedIndex(raw)
		base := string(raw)
		for _, lang := range []string{"en", "zh-TW"} {
			replaced := []byte(strings.Replace(base, `lang="zh-CN"`, `lang="`+lang+`"`, 1))
			variants[lang] = buildCachedIndex(replaced)
		}
		c.index = variants
	})
}

func (c *consoleGzipCache) getIndex(console fs.FS, lang string) (cachedIndex, error) {
	c.initIndex(console)
	if c.indexErr != nil {
		return cachedIndex{}, c.indexErr
	}
	if entry, ok := c.index[lang]; ok {
		return entry, nil
	}
	return c.index[""], nil
}

func etagMatches(header, etag string) bool {
	if header == "" || etag == "" {
		return false
	}
	target := strings.TrimPrefix(etag, "W/")
	for item := range strings.SplitSeq(header, ",") {
		candidate := strings.TrimSpace(item)
		if candidate == "*" {
			return true
		}
		if strings.TrimPrefix(candidate, "W/") == target {
			return true
		}
	}
	return false
}

func (c *consoleGzipCache) get(console fs.FS, name string) []byte {
	c.mu.Lock()
	if data, ok := c.files[name]; ok {
		c.mu.Unlock()
		return data
	}
	c.mu.Unlock()

	// Compress outside the lock so concurrent static asset reads do not block each other.
	// A path slice can otherwise keep the whole request URI, including its query.
	clonedName := strings.Clone(name)
	var data []byte
	if file, err := console.Open(clonedName); err == nil {
		var compressed bytes.Buffer
		writer := acquireGzipWriter(&compressed)
		originalSize, copyErr := io.Copy(writer, file)
		closeErr := writer.Close()
		releaseGzipWriter(writer)
		_ = file.Close()
		if copyErr == nil && closeErr == nil && int64(compressed.Len()) < originalSize {
			data = bytes.Clone(compressed.Bytes())
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.files == nil {
		c.files = make(map[string][]byte)
	}
	if existing, ok := c.files[clonedName]; ok {
		return existing
	}
	if data != nil && len(data) > consoleGzipCacheLimit-c.used {
		data = nil
	}
	// Remember files that fell back to identity, too.
	c.files[clonedName] = data
	c.used += len(data)
	return data
}
