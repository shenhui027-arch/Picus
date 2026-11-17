package edgeproto

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// # File streams
//
// Within a terminal window (terminal.go) its requester may move files to and from the machine and
// browse its directories, when the owner allowed that direction (TerminalScope.Upload / Download;
// listing needs either) and the approval covers it. Every operation is a stream of frames sharing
// the tunnel, like a terminal: it takes no request slot, and its frames are small enough that
// inspections, actions and terminals interleave with it.
//
//	server -> Edge   file.open     FileOpen     list a directory, send a file, or receive one
//	Edge -> server   file.opened   FileOpened   the operation runs (the file is open, the target is free)
//	Edge -> server   file.data     FileData     download: file bytes; list: FileEntry values, one JSON object per line
//	server -> Edge   file.data     FileData     upload: file bytes; the last frame has EOF set
//	receiver->sender file.ack      FileAck      bytes dealt with (written to disk, handed to the browser)
//	either way       file.close    FileClose    the stream is over; nothing follows it
//
// The Edge does the file work as the terminal user, in a process of that user, so the kernel
// decides what can be read and written; it never does it with its own privileges. It treats that
// process as untrusted (the user can tamper with it): sizes, limits and the SHA-256 are counted by
// the Edge itself over the bytes that pass through it.
//
// Rules the Edge enforces whatever the server sends:
//   - the window's deadline and scope, exactly as for term.open (User, Shell, and the direction
//     must be allowed by the owner now);
//   - Path is absolute and clean (no "..", no trailing slash, no NUL); "" in a list means the
//     user's home directory;
//   - only regular files are read or written and only directories listed: devices, pipes and
//     sockets are refused ("not_regular"). Opening never blocks on a pipe;
//   - an upload is written to a new temporary file beside its target and renamed over it when all
//     of Size bytes arrived; nothing is left behind otherwise. Without Overwrite an existing target
//     refuses the upload ("exists") before any data is sent. The last path element is never
//     followed if it is a symbolic link: the link itself is replaced;
//   - one file is at most TerminalScope.MaxFileBytes, a window moves at most MaxWindowBytes in all;
//   - at most FileMaxStreams file streams at once on an Edge.
//
// Flow control. Each side names in its first frame (FileOpen.Chunk, FileOpened.Chunk) the largest
// file.data frame it accepts; a peer that names none is from before 256 KiB frames and takes
// FileLegacyChunk. A sender uses FileFlow of what its peer named: frames of at most that chunk,
// at most that window unacknowledged, and then it waits for a file.ack. The receiver acknowledges
// only what it has dealt with, so a slow disk or a slow browser slows the sender instead of piling
// bytes up in between. A sender that overruns the window breaks the protocol.
//
// Paths are bytes. A path or a name that is not valid UTF-8 cannot travel as a JSON string, so it
// travels in the *Raw field (base64) instead and the string holds a readable rendering
// (DisplayPath); a reader takes the *Raw field whenever it is set.
//
// End. A download or a list ends with the Edge's file.close "done" (Bytes, SHA256 of the file
// bytes sent; Truncated for a list cut at FileListMax). An upload ends with the Edge's file.close
// "done" after the EOF frame, once the file is in place. The server cancels with file.close
// "cancelled"; the Edge then removes what it wrote and answers nothing.
// After EOF, if the Edge never learns the file helper's final status, it ends with "uncertain":
// the file may or may not be in place.
const (
	TypeFileOpen   = "file.open"
	TypeFileOpened = "file.opened"
	TypeFileData   = "file.data"
	TypeFileAck    = "file.ack"
	TypeFileClose  = "file.close"
)

const (
	FileOpList     = "list"
	FileOpDownload = "download"
	FileOpUpload   = "upload"
)

const (
	FileMaxChunk       = 256 << 10 // what this version accepts and names in Chunk
	FileWindow         = 2 << 20   // the window that goes with FileMaxChunk
	FileLegacyChunk    = 32 << 10  // a peer that names no Chunk
	FileLegacyWindow   = 512 << 10
	FileMaxStreams     = 4
	FileListMax        = 5000
	FileEntryMax       = 4096 // maximum bytes of one FileEntry JSON line, excluding the newline
	FileOpenTimeout    = 10 * time.Second
	FileDefaultMaxFile = 100 << 20
	FileDefaultMaxAll  = 1 << 30
	FileMaxPath        = 4096
)

// Reasons in FileClose.Reason. The first group ends a running stream, the rest refuse or fail one.
const (
	FileReasonDone      = "done"
	FileReasonCancelled = "cancelled" // the server asked for it
	FileReasonProtocol  = "protocol"
	FileReasonExpired   = TermReasonWindowExpired
	FileReasonUncertain = "uncertain" // upload: committed, but the helper's final status never came; the file may or may not be in place

	FileReasonDisabled         = TermReasonDisabled  // no terminal on this Edge at all
	FileReasonTransferDisabled = "transfer_disabled" // the owner did not allow this direction
	FileReasonScopeChanged     = TermReasonScopeChanged
	FileReasonUnsupported      = TermReasonUnsupported
	FileReasonTooMany          = "too_many_transfers"
	FileReasonBadRequest       = TermReasonBadRequest
	FileReasonInvalidPath      = "invalid_path"
	FileReasonNotFound         = "not_found"
	FileReasonPermission       = "permission_denied"
	FileReasonNotRegular       = "not_regular"   // not a regular file (or, for a list, not a directory)
	FileReasonExists           = "exists"        // upload without Overwrite onto an existing name
	FileReasonTooLarge         = "too_large"     // over MaxFileBytes
	FileReasonWindowQuota      = "window_quota"  // over MaxWindowBytes for the window
	FileReasonNoSpace          = "no_space"      // the disk or the user's quota is full
	FileReasonSizeMismatch     = "size_mismatch" // an upload's bytes are not Size, or a file changed size while read
	FileReasonIO               = "io_error"
)

type FileOpen struct {
	// Window, RemainingSeconds, User and Shell mean what they mean in TermOpen.
	Window           string `json:"window"`
	RemainingSeconds int    `json:"remaining_seconds"`
	User             string `json:"user"`
	Shell            string `json:"shell"`

	Op      string `json:"op"`
	Path    string `json:"path"`
	PathRaw []byte `json:"path_raw,omitempty"` // the path's bytes when they are not valid UTF-8
	// Upload only: the exact number of bytes that will follow, and whether an existing regular
	// file of that name may be replaced.
	Size      int64 `json:"size,omitempty"`
	Overwrite bool  `json:"overwrite,omitempty"`
	// Chunk is the largest file.data frame the server accepts (0: FileLegacyChunk).
	Chunk int `json:"chunk,omitempty"`
}

type FileOpened struct {
	Path    string `json:"path"`               // the absolute path the Edge works on (the home directory resolved)
	PathRaw []byte `json:"path_raw,omitempty"` // its bytes when they are not valid UTF-8
	Size    int64  `json:"size,omitempty"`     // download: the file's size; exactly that many bytes follow
	// Chunk is the largest file.data frame the Edge accepts (0: FileLegacyChunk).
	Chunk int `json:"chunk,omitempty"`
}

// FileFlow is the frame size and the window a sender uses toward a peer that named chunk.
// A peer's frame declaration below the legacy size is not accepted.
func FileFlow(chunk int) (maxChunk int, window int) {
	switch {
	case chunk < FileLegacyChunk:
		return FileLegacyChunk, FileLegacyWindow
	case chunk >= FileMaxChunk:
		return FileMaxChunk, FileWindow
	}
	return chunk, max(FileLegacyWindow, 8*chunk)
}

// RawPath returns p as a string of bytes: raw when it is set, else p.
func RawPath(p string, raw []byte) string {
	if raw != nil {
		return string(raw)
	}
	return p
}

// WirePath splits a path of bytes into what goes in the JSON fields: the string itself when it is
// valid UTF-8, else its DisplayPath and the bytes.
func WirePath(p string) (string, []byte) {
	if utf8.ValidString(p) {
		return p, nil
	}
	return DisplayPath(p), []byte(p)
}

// DisplayPath renders a path of bytes as valid UTF-8 for people, records and logs: each byte that is
// not part of a UTF-8 character becomes \xNN, and a backslash stays as it is.
func DisplayPath(p string) string {
	if utf8.ValidString(p) {
		return p
	}
	var b strings.Builder
	for i := 0; i < len(p); {
		r, size := utf8.DecodeRuneInString(p[i:])
		if r == utf8.RuneError && size == 1 {
			fmt.Fprintf(&b, `\x%02X`, p[i])
		} else {
			b.WriteString(p[i : i+size])
		}
		i += size
	}
	return b.String()
}

// FileData carries raw bytes (base64 in JSON), at most FileMaxChunk of them.
type FileData struct {
	Data []byte `json:"data,omitempty"`
	EOF  bool   `json:"eof,omitempty"` // upload: this is the last frame
}

type FileAck struct {
	Bytes int `json:"bytes"`
}

type FileClose struct {
	Reason    string `json:"reason"`
	Bytes     int64  `json:"bytes,omitempty"`
	SHA256    string `json:"sha256,omitempty"` // hex, of the file's bytes; empty for a list
	Truncated bool   `json:"truncated,omitempty"`
}

// FileEntry is one name in a listed directory.
type FileEntry struct {
	Name    string `json:"name"`               // DisplayPath of the name
	NameRaw []byte `json:"name_raw,omitempty"` // the name's bytes when they are not valid UTF-8
	Kind    string `json:"kind"`               // "file", "dir", "link" or "other" (device, pipe, socket)
	// LinkKind is what a link points at: "file", "dir", "other", or "" when it is broken.
	LinkKind string `json:"link_kind,omitempty"`
	Size     int64  `json:"size"`
	Mode     string `json:"mode"`  // like "-rw-r--r--"
	MTime    int64  `json:"mtime"` // unix seconds
}
