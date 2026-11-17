//go:build linux

package edge

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"picus/internal/edgeproto"
)

// RunFileHelper is the hidden "picus-edge file-helper" command: it does one file operation, as
// whoever runs it, following the helper protocol in files.go. It has no privileges of its own:
// the Edge starts it as the terminal user, and the kernel decides what it may read and write.
func RunFileHelper(in io.Reader, out io.Writer) int {
	br := bufio.NewReaderSize(in, 64<<10)
	bw := bufio.NewWriterSize(out, 64<<10)
	defer bw.Flush()
	// A path that is not UTF-8 comes as its rendering (up to 4 bytes a byte) and in base64.
	line, err := readLine(br, 8*edgeproto.FileMaxPath+256)
	if err != nil {
		return 2
	}
	var req helperRequest
	var p string
	if decodeStrict(line, &req) == nil {
		p = edgeproto.RawPath(req.Path, req.PathRaw)
	}
	if p == "" || !path.IsAbs(p) || path.Clean(p) != p || strings.ContainsRune(p, 0) {
		writeHelperStatus(bw, helperStatus{Error: edgeproto.FileReasonInvalidPath})
		return 1
	}
	var reason string
	var status helperStatus
	switch req.Op {
	case edgeproto.FileOpList:
		reason = helperList(bw, p)
	case edgeproto.FileOpDownload:
		reason = helperDownload(bw, p)
	case edgeproto.FileOpUpload:
		reason = helperUpload(br, bw, p, req.Size, req.Overwrite)
	case helperOpCleanup:
		// Only clean a recorded upload's temporary name: it must match our format and
		// identify a regular file owned by the terminal user.
		// The check and unlink may race with replacement. Cleanup runs as the terminal
		// user; anyone able to replace the entry already has directory write access and
		// could delete it themselves. Sticky-directory ownership rules still apply to unlink.
		base := path.Base(p)
		if !uploadTempNamePattern.MatchString(base) {
			reason = edgeproto.FileReasonInvalidPath
			break
		}
		dfd, err := unix.Open(path.Dir(p), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) {
			break
		}
		if err != nil {
			reason = errReason(err)
			break
		}
		defer unix.Close(dfd)
		var st unix.Stat_t
		if err := unix.Fstatat(dfd, base, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if !errors.Is(err, unix.ENOENT) {
				reason = errReason(err)
			}
			break
		}
		if st.Mode&unix.S_IFMT != unix.S_IFREG {
			reason = edgeproto.FileReasonNotRegular
			break
		}
		if st.Uid != uint32(os.Getuid()) {
			reason = edgeproto.FileReasonPermission
			break
		}
		if err := unix.Unlinkat(dfd, base, 0); err != nil {
			if !errors.Is(err, unix.ENOENT) {
				reason = errReason(err)
			}
		} else {
			status.Count = 1
		}
	default:
		reason = edgeproto.FileReasonIO
	}
	if reason == helperCut {
		return 1
	}
	if reason != "" {
		writeHelperStatus(bw, helperStatus{Error: reason})
		return 1
	}
	writeHelperStatus(bw, status)
	return 0
}

// helperCut ends the helper without a final status line.
const helperCut = "-"

func writeHelperStatus(bw *bufio.Writer, st helperStatus) {
	line, _ := json.Marshal(st)
	bw.Write(append(line, '\n'))
	bw.Flush()
}

// errReason maps a system error to a FileReason.
func errReason(err error) string {
	switch {
	case errors.Is(err, unix.ENOENT):
		return edgeproto.FileReasonNotFound
	case errors.Is(err, unix.EACCES), errors.Is(err, unix.EPERM), errors.Is(err, unix.EROFS):
		return edgeproto.FileReasonPermission
	case errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return edgeproto.FileReasonNoSpace
	case errors.Is(err, unix.EEXIST):
		return edgeproto.FileReasonExists
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.ENAMETOOLONG):
		return edgeproto.FileReasonInvalidPath
	}
	return edgeproto.FileReasonIO
}

func kindOf(mode uint32) string {
	switch mode & unix.S_IFMT {
	case unix.S_IFREG:
		return "file"
	case unix.S_IFDIR:
		return "dir"
	case unix.S_IFLNK:
		return "link"
	}
	return "other"
}

// modeString formats mode the way ls -l does, e.g. "-rw-r--r--" or "drwxrwxrwt".
func modeString(mode uint32) string {
	b := []byte("----------")
	switch mode & unix.S_IFMT {
	case unix.S_IFDIR:
		b[0] = 'd'
	case unix.S_IFLNK:
		b[0] = 'l'
	case unix.S_IFCHR:
		b[0] = 'c'
	case unix.S_IFBLK:
		b[0] = 'b'
	case unix.S_IFIFO:
		b[0] = 'p'
	case unix.S_IFSOCK:
		b[0] = 's'
	}
	const rwx = "rwxrwxrwx"
	for i := range 9 {
		if mode&(1<<(8-i)) != 0 {
			b[i+1] = rwx[i]
		}
	}
	special := func(bit uint32, at int, set, unset byte) {
		if mode&bit == 0 {
			return
		}
		if b[at] == 'x' {
			b[at] = set
		} else {
			b[at] = unset
		}
	}
	special(unix.S_ISUID, 3, 's', 'S')
	special(unix.S_ISGID, 6, 's', 'S')
	special(unix.S_ISVTX, 9, 't', 'T')
	return string(b)
}

func helperList(bw *bufio.Writer, dir string) string {
	var st unix.Stat_t
	if err := unix.Stat(dir, &st); err != nil {
		return errReason(err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return edgeproto.FileReasonNotRegular
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, unix.ENOTDIR) {
			return edgeproto.FileReasonNotRegular
		}
		return errReason(err)
	}
	f := os.NewFile(uintptr(fd), dir)
	defer f.Close()
	names, err := f.Readdirnames(edgeproto.FileListMax + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return errReason(err)
	}
	truncated := len(names) > edgeproto.FileListMax
	names = names[:min(len(names), edgeproto.FileListMax)]
	entries := make([]edgeproto.FileEntry, 0, len(names))
	for _, name := range names {
		var st unix.Stat_t
		if unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
			continue // gone meanwhile
		}
		e := edgeproto.FileEntry{Name: edgeproto.DisplayPath(name), Kind: kindOf(st.Mode), Size: st.Size, Mode: modeString(st.Mode), MTime: int64(st.Mtim.Sec)}
		if !utf8.ValidString(name) {
			e.NameRaw = []byte(name)
		}
		if e.Kind == "link" {
			var target unix.Stat_t
			if unix.Fstatat(fd, name, &target, 0) == nil {
				e.LinkKind = kindOf(target.Mode)
			}
		}
		entries = append(entries, e)
	}
	writeHelperStatus(bw, helperStatus{Count: len(entries), Truncated: truncated})
	for _, e := range entries {
		line, _ := json.Marshal(e)
		bw.Write(append(line, '\n'))
	}
	return ""
}

func helperDownload(bw *bufio.Writer, p string) string {
	// Look before opening: opening a device can have effects of its own.
	var st unix.Stat_t
	if err := unix.Stat(p, &st); err != nil {
		return errReason(err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return edgeproto.FileReasonNotRegular
	}
	// O_NONBLOCK: should the name have become a pipe meanwhile, opening it does not wait for a writer.
	fd, err := unix.Open(p, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return errReason(err)
	}
	f := os.NewFile(uintptr(fd), p)
	defer f.Close()
	if err := unix.Fstat(fd, &st); err != nil {
		return errReason(err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return edgeproto.FileReasonNotRegular
	}
	size := st.Size
	writeHelperStatus(bw, helperStatus{Size: size})
	if _, err := io.CopyN(bw, f, size); err != nil {
		return helperCut // short: the Edge sees the stream end early
	}
	if err := unix.Fstat(fd, &st); err != nil || st.Size != size {
		return edgeproto.FileReasonSizeMismatch
	}
	return ""
}

// tempName is the name an upload is written under before it is put in place.
// Its ASCII-only format survives JSON and ledger round trips without loss and can be
// matched strictly during cleanup.
func tempName(base string) string {
	safe := []byte(base[:min(len(base), 64)])
	for i, c := range safe {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			safe[i] = '_'
		}
	}
	var r [8]byte
	_, _ = rand.Read(r[:])
	return "." + string(safe) + "." + hex.EncodeToString(r[:]) + ".picus-part"
}

func helperUpload(br *bufio.Reader, bw *bufio.Writer, p string, size int64, overwrite bool) string {
	parent := os.Getppid()
	dir, base := path.Dir(p), path.Base(p)
	if base == "/" || base == "." || base == ".." || size < 0 {
		return edgeproto.FileReasonInvalidPath
	}
	dfd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return errReason(err)
	}
	defer unix.Close(dfd)
	var st unix.Stat_t
	keepMode := false // replacing a regular file: the new one gets its permission bits
	switch err := unix.Fstatat(dfd, base, &st, unix.AT_SYMLINK_NOFOLLOW); {
	case err == nil:
		if !overwrite {
			return edgeproto.FileReasonExists
		}
		// A symbolic link is replaced itself, never followed.
		t := st.Mode & unix.S_IFMT
		if t != unix.S_IFREG && t != unix.S_IFLNK {
			return edgeproto.FileReasonNotRegular
		}
		keepMode = t == unix.S_IFREG
	case errors.Is(err, unix.ENOENT):
	default:
		return errReason(err)
	}
	tmp := tempName(base)
	// tmpMu guards tmpLive, whether the temporary name still exists. Signals and a changed parent
	// remove it before the helper exits; the parent check works independently of Pdeathsig.
	var tmpMu sync.Mutex
	tmpLive := false
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, unix.SIGTERM, unix.SIGHUP, unix.SIGINT)
	defer signal.Stop(sigs)
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-sigs:
			case <-ticker.C:
				if os.Getppid() == parent {
					continue
				}
			}
			tmpMu.Lock()
			if tmpLive {
				_ = unix.Unlinkat(dfd, tmp, 0)
			}
			os.Exit(1)
		}
	}()
	tmpMu.Lock()
	fd, err := unix.Openat(dfd, tmp, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o644)
	if err == nil {
		tmpLive = true
	}
	tmpMu.Unlock()
	if err != nil {
		return errReason(err)
	}
	f := os.NewFile(uintptr(fd), tmp)
	placed := false
	defer func() {
		if !placed {
			f.Close()
			tmpMu.Lock()
			_ = unix.Unlinkat(dfd, tmp, 0)
			tmpLive = false
			tmpMu.Unlock()
		}
	}()
	// A private file must not become world-readable by being replaced. Ownership is not kept: the
	// new file belongs to the terminal user.
	if keepMode {
		if err := unix.Fchmod(fd, st.Mode&0o7777); err != nil {
			return errReason(err)
		}
	}
	writeHelperStatus(bw, helperStatus{Temp: tmp})

	buf := make([]byte, 64<<10)
	for remaining := size; remaining > 0; {
		n, err := br.Read(buf[:min(int64(len(buf)), remaining)])
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return errReason(werr)
			}
			remaining -= int64(n)
		}
		if err != nil {
			return edgeproto.FileReasonSizeMismatch // stdin closed early: the Edge aborts
		}
	}
	marker := make([]byte, len(helperCommit))
	if _, err := io.ReadFull(br, marker); err != nil || string(marker) != helperCommit {
		return edgeproto.FileReasonSizeMismatch
	}
	if err := f.Sync(); err != nil {
		return errReason(err)
	}
	if err := f.Close(); err != nil {
		f = nil
		return errReason(err)
	}
	tmpMu.Lock()
	defer tmpMu.Unlock()
	tmpLive = false
	placed = true // closed, and below either in place or removed
	if overwrite {
		err = unix.Renameat(dfd, tmp, dfd, base)
	} else {
		// renameat2 came with Linux 3.15; an older kernel (ENOSYS) or a filesystem without
		// RENAME_NOREPLACE (EINVAL) gets a hard link, which fails on an existing name too.
		err = unix.Renameat2(dfd, tmp, dfd, base, unix.RENAME_NOREPLACE)
		if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
			if err = unix.Linkat(dfd, tmp, dfd, base, 0); err == nil {
				_ = unix.Unlinkat(dfd, tmp, 0)
			}
		}
	}
	if err != nil {
		_ = unix.Unlinkat(dfd, tmp, 0)
		return errReason(err)
	}
	return ""
}
