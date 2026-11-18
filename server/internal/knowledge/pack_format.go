package knowledge

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"time"
)

const (
	importPackMax       = int64(8 << 30)
	packUncompressedMax = int64(16 << 30)
	packDocumentsMax    = 100000
	packRepoFilesMax    = 200000
	packVectorsMax      = 2000000
	packLineMax         = 64 << 20
	manifestMax         = 64 << 10
)

var packNames = []string{"documents.jsonl", "links.jsonl", "repos.jsonl", "repo_files.jsonl", "space.json", "embeddings.bin"}

type packManifest struct {
	Format             int        `json:"format"`
	PackID             string     `json:"pack_id"`
	Origin             string     `json:"origin"`
	ExportedAt         time.Time  `json:"exported_at"`
	PicusVersion       string     `json:"picus_version"`
	ChunkerVersion     int        `json:"chunker_version"`
	RepoChunkerVersion int        `json:"repo_chunker_version"`
	InputVersion       int        `json:"input_version"`
	Files              []packFile `json:"files"`
	Signature          string     `json:"signature"`
}

type packFile struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
	Count  int64  `json:"count"`
}

type packDocument struct {
	Path        string    `json:"path"`
	Title       string    `json:"title"`
	Type        string    `json:"type"`
	Format      string    `json:"format"`
	Owner       string    `json:"owner"`
	Source      string    `json:"source"`
	Service     string    `json:"service"`
	Environment string    `json:"environment"`
	VerifiedAt  *string   `json:"verified_at,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
	SHA256      string    `json:"sha256"`
	Original    []byte    `json:"original"`
	EmbedKeys   []string  `json:"embed_keys"`
}

// Links are for reading the pack without Picus and for counts. Import derives them again from
// the originals through prepare; only their bytes, hash and line count are checked here.
type packLink struct {
	Path         string `json:"path"`
	Ordinal      int    `json:"ordinal"`
	Section      int    `json:"section"`
	Label        string `json:"label"`
	Target       string `json:"target"`
	TargetPath   string `json:"target_path"`
	TargetAnchor string `json:"target_anchor"`
	External     bool   `json:"external"`
}

// An explicit allowlist keeps credentials and provider addresses out of the pack.
type packRepo struct {
	Name          string   `json:"name"`
	URL           string   `json:"url"`
	Branch        string   `json:"branch"`
	Version       string   `json:"version"`
	IndexedCommit string   `json:"indexed_commit"`
	IncludePaths  []string `json:"include_paths"`
	ExcludePaths  []string `json:"exclude_paths"`
	Extensions    []string `json:"extensions"`
	VectorEnabled *bool    `json:"vector_enabled,omitempty"`
}

type packRepoFile struct {
	Repo      string   `json:"repo"`
	Path      string   `json:"path"`
	Blob      string   `json:"blob"`
	Content   string   `json:"content"`
	Notes     bool     `json:"notes"`
	EmbedKeys []string `json:"embed_keys"`
}

type packSpace struct {
	Model             string    `json:"model"`
	Dimensions        int       `json:"dimensions"`
	RequestDimensions int       `json:"request_dimensions"`
	MaxInputTokens    int       `json:"max_input_tokens"`
	QueryPrefix       string    `json:"query_prefix"`
	DocumentPrefix    string    `json:"document_prefix"`
	InputVersion      int       `json:"input_version"`
	Fingerprint       []float32 `json:"fingerprint"`
}

type packVisitor struct {
	document func(packDocument) error
	repo     func(packRepo) error
	repoFile func(packRepoFile) error
	vector   func([]byte, []float32) error
}

type packRead struct {
	manifest     packManifest
	manifestHash string
	space        *packSpace
	keys         map[string]bool
	listedKeys   int64
	vectors      int64
}

type packTrust struct {
	passphrase string
	// A checked job trusts exactly the manifest whose signature was verified on upload. No
	// passphrase is stored; every data entry still has to match this manifest on every read.
	manifestHash string
}

func randomPackID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

func packInvalid() error {
	return userErrorCode("knowledge.pack_invalid", "知识库包已损坏或内容不符合格式")
}

func packLimitInvalid(limit string) error {
	return userErrorCode("knowledge.pack_invalid", "知识库包超过上限：%s", limit)
}

func packSignature() error {
	return userErrorCode("knowledge.pack_signature", "知识库包的口令或签名不匹配")
}

func packHex(value string, size int) bool {
	data, err := hex.DecodeString(value)
	return err == nil && len(data) == size && hex.EncodeToString(data) == value
}

func signManifest(manifest packManifest, passphrase string) (string, error) {
	manifest.Signature = ""
	raw, err := json.Marshal(manifest)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, []byte(passphrase))
	_, _ = mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func regularPackEntry(h *tar.Header) bool {
	// Fixed short names need no PAX or GNU metadata entries, which tar.Reader hides from Next.
	return (h.Typeflag == tar.TypeReg || h.Typeflag == tar.TypeRegA) && h.Format == tar.FormatUSTAR && h.Linkname == ""
}

// readPack never extracts entries. Visitors receive one bounded line or one vector at a time.
func readPack(input io.Reader, trust packTrust, visit packVisitor) (_ packRead, resultErr error) {
	out := packRead{keys: map[string]bool{}}
	raw := bufio.NewReader(input)
	gz, err := gzip.NewReader(raw)
	if err != nil {
		return out, packInvalid()
	}
	defer gz.Close()
	gz.Multistream(false)
	// Bound decompression too, including metadata tar.Reader consumes internally.
	expanded := &io.LimitedReader{R: gz, N: packUncompressedMax + 1}
	defer func() {
		if expanded.N == 0 {
			resultErr = packLimitInvalid("packUncompressedMax (16 GiB)")
		}
	}()
	tr := tar.NewReader(expanded)
	h, err := tr.Next()
	if err != nil || h.Name != "manifest.json" || !regularPackEntry(h) || h.Size <= 0 || h.Size > manifestMax {
		return out, packInvalid()
	}
	manifestJSON, err := io.ReadAll(io.LimitReader(tr, h.Size+1))
	if err != nil || int64(len(manifestJSON)) != h.Size || json.Unmarshal(manifestJSON, &out.manifest) != nil {
		return out, packInvalid()
	}
	mf := out.manifest
	if mf.Format > 1 {
		return out, &userError{code: "knowledge.pack_format", message: fmt.Sprintf("包的格式版本 %d 比本平台新，请升级后再导入", mf.Format), params: map[string]any{"version": mf.Format}}
	}
	if mf.Format != 1 || !packHex(mf.PackID, 16) || !packHex(mf.Origin, 16) || mf.ExportedAt.IsZero() ||
		(len(mf.Files) != 4 && len(mf.Files) != 6) {
		return out, packInvalid()
	}
	sum := sha256.Sum256(manifestJSON)
	out.manifestHash = hex.EncodeToString(sum[:])
	if trust.manifestHash != "" {
		if out.manifestHash != trust.manifestHash {
			return out, packInvalid()
		}
	} else {
		if (mf.Signature == "") != (trust.passphrase == "") {
			return out, packSignature()
		}
		if mf.Signature != "" {
			expected, err := signManifest(mf, trust.passphrase)
			got, decodeErr := hex.DecodeString(mf.Signature)
			want, _ := hex.DecodeString(expected)
			if err != nil || decodeErr != nil || !hmac.Equal(got, want) {
				return out, packSignature()
			}
		}
	}
	uncompressed := h.Size
	for i, f := range mf.Files {
		if f.Name != packNames[i] || f.Bytes < 0 || f.Bytes == math.MaxInt64 || f.Count < 0 || !packHex(f.SHA256, sha256.Size) {
			return out, packInvalid()
		}
		if f.Bytes > packUncompressedMax-uncompressed {
			return out, packLimitInvalid("packUncompressedMax (16 GiB)")
		}
		uncompressed += f.Bytes
		switch {
		case f.Name == "documents.jsonl" && f.Count > packDocumentsMax:
			return out, packLimitInvalid("packDocumentsMax (100000)")
		case f.Name == "repo_files.jsonl" && f.Count > packRepoFilesMax:
			return out, packLimitInvalid("packRepoFilesMax (200000)")
		case f.Name == "embeddings.bin" && f.Count > packVectorsMax:
			return out, packLimitInvalid("packVectorsMax (2000000)")
		}
	}
	docPaths, repos, filePaths := map[string]bool{}, map[string]bool{}, map[string]bool{}
	vectorKeys := map[string]bool{}
	addKeys := func(keys []string) error {
		for _, key := range keys {
			if !packHex(key, sha256.Size) {
				return packInvalid()
			}
			if !out.keys[key] && len(out.keys) >= packVectorsMax {
				return packLimitInvalid("packVectorsMax (2000000)")
			}
			out.keys[key] = true
			out.listedKeys++
		}
		return nil
	}
	for _, f := range mf.Files {
		h, err = tr.Next()
		if err != nil || h.Name != f.Name || !regularPackEntry(h) || h.Size != f.Bytes {
			return out, packInvalid()
		}
		hash := sha256.New()
		limited := &io.LimitedReader{R: tr, N: f.Bytes + 1}
		r := io.TeeReader(limited, hash)
		var count int64
		switch f.Name {
		case "space.json":
			if f.Bytes > packLineMax {
				return out, packInvalid()
			}
			data, readErr := io.ReadAll(r)
			sp := &packSpace{}
			if readErr != nil || json.Unmarshal(data, sp) != nil || sp.Dimensions < 1 || sp.Dimensions > 4000 ||
				len(sp.Fingerprint) == 0 || len(sp.Fingerprint)%sp.Dimensions != 0 || !finiteVector(sp.Fingerprint) {
				return out, packInvalid()
			}
			out.space, count = sp, 1
		case "embeddings.bin":
			sp := out.space
			if sp == nil || f.Bytes%int64(sha256.Size+4*sp.Dimensions) != 0 {
				return out, packInvalid()
			}
			for count < f.Count {
				key, vector := make([]byte, sha256.Size), make([]float32, sp.Dimensions)
				if _, err = io.ReadFull(r, key); err != nil || binary.Read(r, binary.LittleEndian, vector) != nil ||
					!finiteVector(vector) || !normalizeVector(vector) {
					return out, packInvalid()
				}
				encoded := hex.EncodeToString(key)
				if !out.keys[encoded] || vectorKeys[encoded] {
					return out, packInvalid()
				}
				vectorKeys[encoded] = true
				if visit.vector != nil {
					if err := visit.vector(key, vector); err != nil {
						return out, err
					}
				}
				count++
			}
			out.vectors = count
		default:
			count, err = packLines(r, func(line []byte) error {
				switch f.Name {
				case "documents.jsonl":
					if len(docPaths) >= packDocumentsMax {
						return packLimitInvalid("packDocumentsMax (100000)")
					}
					var d packDocument
					if json.Unmarshal(line, &d) != nil || docPaths[d.Path] || d.Path == "" {
						return packInvalid()
					}
					docPaths[d.Path] = true
					if err := addKeys(d.EmbedKeys); err != nil {
						return err
					}
					if visit.document != nil {
						return visit.document(d)
					}
				case "repos.jsonl":
					var repo packRepo
					if json.Unmarshal(line, &repo) != nil || repo.Name == "" || repos[repo.Name] {
						return packInvalid()
					}
					repos[repo.Name] = true
					if visit.repo != nil {
						return visit.repo(repo)
					}
				case "repo_files.jsonl":
					if len(filePaths) >= packRepoFilesMax {
						return packLimitInvalid("packRepoFilesMax (200000)")
					}
					var file packRepoFile
					if json.Unmarshal(line, &file) != nil || !repos[file.Repo] || file.Path == "" || filePaths[file.Repo+"\x00"+file.Path] {
						return packInvalid()
					}
					filePaths[file.Repo+"\x00"+file.Path] = true
					if err := addKeys(file.EmbedKeys); err != nil {
						return err
					}
					if visit.repoFile != nil {
						return visit.repoFile(file)
					}
				}
				return nil
			})
			if err != nil {
				return out, err
			}
		}
		// Reading one byte beyond the declaration detects visitors that left data unread.
		var extra [1]byte
		if n, endErr := r.Read(extra[:]); n != 0 || !errors.Is(endErr, io.EOF) || limited.N != 1 ||
			count != f.Count || hex.EncodeToString(hash.Sum(nil)) != f.SHA256 {
			return out, packInvalid()
		}
	}
	if _, err := tr.Next(); !errors.Is(err, io.EOF) {
		return out, packInvalid()
	}
	// Finish gzip's checksum and refuse appended archives or hidden trailing entries.
	if n, err := io.CopyN(io.Discard, expanded, 1); n != 0 || !errors.Is(err, io.EOF) {
		return out, packInvalid()
	}
	if _, err := raw.ReadByte(); !errors.Is(err, io.EOF) {
		return out, packInvalid()
	}
	return out, nil
}

func finiteVector(vector []float32) bool {
	for _, v := range vector {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return false
		}
	}
	return true
}

// Reader fragments keep small rows cheap while bounding an original's base64 line at 64 MiB.
func packLines(input io.Reader, visit func([]byte) error) (int64, error) {
	r := bufio.NewReaderSize(input, 64<<10)
	var count int64
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		size := len(line) + len(part)
		if len(part) > 0 && part[len(part)-1] == '\n' {
			size--
		}
		if size > packLineMax {
			return count, packInvalid()
		}
		line = append(line, part...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return count, packInvalid()
		}
		if len(line) > 0 {
			if err := visit(bytes.TrimSuffix(line, []byte{'\n'})); err != nil {
				return count, err
			}
			count++
			line = line[:0]
		}
		if errors.Is(err, io.EOF) {
			return count, nil
		}
	}
}

func writePack(output io.Writer, manifest packManifest, open func(string) (io.ReadCloser, error)) error {
	gz := gzip.NewWriter(output)
	tr := tar.NewWriter(gz)
	defer gz.Close()
	defer tr.Close()
	data, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	write := func(name string, size int64, r io.Reader) error {
		if err := tr.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: size, Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}); err != nil {
			return err
		}
		_, err := io.CopyN(tr, r, size)
		return err
	}
	if err := write("manifest.json", int64(len(data)), bytes.NewReader(data)); err != nil {
		return err
	}
	for _, f := range manifest.Files {
		r, err := open(f.Name)
		if err != nil {
			return err
		}
		err = write(f.Name, f.Bytes, r)
		closeErr := r.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if err := tr.Close(); err != nil {
		return fmt.Errorf("close knowledge tar: %w", err)
	}
	return gz.Close()
}
