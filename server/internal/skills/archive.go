package skills

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"picus/internal/skilltool"
)

// unpack checks an uploaded archive and writes its files into dest, an empty directory. The
// archive holds one skill: SKILL.md at its root, or everything inside one top-level directory,
// which is dropped. It answers the files written (slash-separated paths relative to dest, sorted,
// SKILL.md included). Findings accompanied by files are binary scripts to report if the manifest
// checks pass. With other findings the caller removes dest. err is for disk failures.
func unpack(data []byte, dest string) (files []string, findings []Finding, err error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, []Finding{finding("zip-invalid", "", "", 0)}, nil
	}
	// Archives made on Windows (Compress-Archive) separate with backslashes. They are read as
	// slashes, so the checks below see the path the entry would really get.
	for _, entry := range reader.File {
		entry.Name = strings.ReplaceAll(entry.Name, "\\", "/")
	}
	entries, prefix, findings := checkSkillZip(reader.File)
	if len(findings) != 0 {
		return nil, findings, nil
	}

	root, err := os.OpenRoot(dest)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()

	hasManifest := slices.ContainsFunc(entries, func(entry *zip.File) bool {
		return strings.TrimPrefix(entry.Name, prefix) == skilltool.File
	})
	files = make([]string, 0, len(entries))
	total := 0
	for _, entry := range entries {
		name := strings.TrimPrefix(entry.Name, prefix)
		content, err := readSkillZipFile(entry)
		if len(content) > maxFileBytes {
			return nil, []Finding{finding("zip-file-too-large", name, "", 0, name, maxFileBytes>>20)}, nil
		}
		total += len(content)
		if total > maxPackageBytes {
			return nil, []Finding{finding("zip-too-large", "", "", 0, maxPackageBytes>>20)}, nil
		}
		if err != nil {
			return nil, []Finding{finding("zip-invalid", name, "", 0)}, nil
		}
		if name != skilltool.File && (!utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0) &&
			!allowsSkillZipBinary(name) {
			binary := finding("zip-binary", name, "", 0, name)
			if !hasManifest || !strings.HasPrefix(name, "scripts/") {
				return nil, []Finding{binary}, nil
			}
			// Let the declaration checker report an invalid script referenced by a tool.
			findings = append(findings, binary)
		}
		if err := writeSkillZipFile(root, name, content); err != nil {
			return nil, nil, err
		}
		files = append(files, name)
	}
	slices.Sort(files)
	return files, findings, nil
}

func checkSkillZip(entries []*zip.File) (files []*zip.File, prefix string, findings []Finding) {
	var skillPath string
	skillCount := 0
	for _, entry := range entries {
		name := entry.Name
		base := path.Base(name)
		mode := entry.Mode()
		if mode.Type() == fs.ModeDir || strings.HasPrefix(name, "__MACOSX/") || base == ".DS_Store" {
			continue
		}
		if len(files) == maxPackageFiles {
			return nil, "", append(findings, finding("zip-too-many-files", "", "", 0, maxPackageFiles))
		}
		files = append(files, entry)
		if !safeSkillZipPath(name) {
			findings = append(findings, finding("zip-unsafe-path", name, "", 0, name))
		}
		if !mode.IsRegular() {
			findings = append(findings, finding("zip-symlink", name, "", 0, name))
		}
		if base == skillFile {
			skillPath = name
			skillCount++
		}
	}

	if skillCount != 1 {
		findings = append(findings, finding("zip-layout", "", "", 0))
	} else if skillPath != skillFile {
		top, relative, _ := strings.Cut(skillPath, "/")
		prefix = top + "/"
		if relative != skillFile || slices.ContainsFunc(files, func(entry *zip.File) bool {
			return !strings.HasPrefix(entry.Name, prefix)
		}) {
			findings = append(findings, finding("zip-layout", "", "", 0))
			prefix = ""
		}
	}

	var declared uint64
	for i, entry := range files {
		name := strings.TrimPrefix(entry.Name, prefix)
		if slices.ContainsFunc(files[:i], func(previous *zip.File) bool {
			return skillZipPathsConflict(strings.TrimPrefix(previous.Name, prefix), name)
		}) {
			findings = append(findings, finding("zip-duplicate", name, "", 0, name))
		}
		if entry.UncompressedSize64 > maxFileBytes {
			findings = append(findings, finding("zip-file-too-large", name, "", 0, name, maxFileBytes>>20))
		}
		// Clamp each term before adding so a malicious ZIP64 size cannot wrap the sum.
		declared += min(entry.UncompressedSize64, maxPackageBytes+1)
	}
	if declared > maxPackageBytes {
		findings = append(findings, finding("zip-too-large", "", "", 0, maxPackageBytes>>20))
	}
	return files, prefix, findings
}

func safeSkillZipPath(name string) bool {
	if strings.ContainsAny(name, `\:`) || strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return false
		}
	}
	return true
}

// A file cannot also be a directory implied by another file's path.
func skillZipPathsConflict(a, b string) bool {
	for {
		aPart, aRest, aMore := strings.Cut(a, "/")
		bPart, bRest, bMore := strings.Cut(b, "/")
		if !strings.EqualFold(aPart, bPart) {
			return false
		}
		if !aMore || !bMore {
			return true
		}
		a, b = aRest, bRest
	}
}

func readSkillZipFile(entry *zip.File) ([]byte, error) {
	reader, err := entry.Open()
	if err != nil {
		return nil, err
	}
	content, readErr := io.ReadAll(io.LimitReader(reader, maxFileBytes+1))
	closeErr := reader.Close()
	if !errors.Is(readErr, zip.ErrFormat) {
		return content, errors.Join(readErr, closeErr)
	}

	// archive/zip can stop at the declared size before the read limit is reached. Measure the
	// invalid stream separately for size findings, and keep the original error in every case.
	raw, err := entry.OpenRaw()
	if err != nil {
		return content, readErr
	}
	switch entry.Method {
	case zip.Deflate:
		inflated := flate.NewReader(raw)
		defer inflated.Close()
		raw = inflated
	case zip.Store:
	default:
		return content, readErr
	}
	content, _ = io.ReadAll(io.LimitReader(raw, maxFileBytes+1))
	return content, readErr
}

func allowsSkillZipBinary(name string) bool {
	if !strings.HasPrefix(name, "assets/") {
		return false
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".pdf":
		return true
	}
	return false
}

func writeSkillZipFile(root *os.Root, name string, content []byte) error {
	for i := range len(name) {
		if name[i] == '/' {
			if err := root.Mkdir(name[:i], 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
		}
	}
	file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(content)
	return errors.Join(writeErr, file.Close())
}

// pack writes the skill in dir as a zip whose entries are under name/.
func pack(w io.Writer, dir, name string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()

	var files []string
	err = fs.WalkDir(root.FS(), ".", func(relative string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if relative != "." && strings.HasPrefix(entry.Name(), ".") {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Type().IsRegular() {
			files = append(files, relative)
		}
		return nil
	})
	if err != nil {
		return err
	}
	slices.Sort(files)

	writer := zip.NewWriter(w)
	for _, relative := range files {
		if err := packSkillZipFile(writer, root, relative, name+"/"+relative); err != nil {
			return err
		}
	}
	return writer.Close()
}

func packSkillZipFile(writer *zip.Writer, root *os.Root, relative, name string) error {
	file, err := root.Open(relative)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}

	header := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: info.ModTime()}
	header.SetMode(0o644)
	entry, err := writer.CreateHeader(header)
	if err != nil {
		return err
	}
	_, err = io.Copy(entry, file)
	return err
}
