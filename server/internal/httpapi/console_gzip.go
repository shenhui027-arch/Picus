package httpapi

import (
	"bytes"
	"compress/gzip"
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
	h.Add("Vary", "Accept-Encoding")
	if r.Method != http.MethodGet || h.Get("Content-Encoding") != "" || !acceptsGzip(r.Header.Values("Accept-Encoding")) {
		WriteJSON(w, http.StatusOK, value)
		return
	}

	writer, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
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

	w.Header().Add("Vary", "Accept-Encoding")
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

type consoleGzipCache struct {
	mu    sync.Mutex
	files map[string][]byte
	used  int
}

func (c *consoleGzipCache) get(console fs.FS, name string) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()

	if data, ok := c.files[name]; ok {
		return data
	}
	if c.files == nil {
		c.files = make(map[string][]byte)
	}
	// A path slice can otherwise keep the whole request URI, including its query.
	name = strings.Clone(name)
	// Remember files that fell back to identity, too.
	c.files[name] = nil
	file, err := console.Open(name)
	if err != nil {
		return nil
	}
	defer file.Close()

	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	originalSize, copyErr := io.Copy(writer, file)
	closeErr := writer.Close()
	if copyErr != nil || closeErr != nil || int64(compressed.Len()) >= originalSize ||
		compressed.Len() > consoleGzipCacheLimit-c.used {
		return nil
	}

	data := bytes.Clone(compressed.Bytes())
	c.files[name] = data
	c.used += len(data)
	return data
}
