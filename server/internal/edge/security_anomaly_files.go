package edge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"picus/internal/edgeproto"
	"picus/internal/hostrules"
)

const secAnomalyGiB = 1 << 30

func secAnomalyWalkFiles(ctx context.Context, env *secEnv, roots []string, maxDepth int, visit func(string, fs.FileInfo)) edgeproto.SecurityCheck {
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: strings.Join(roots, ", ")}
	remaining := 50000
	read := false
	recordIssue := func(filename string, err error) {
		if !errors.Is(err, fs.ErrNotExist) {
			secAnomalyDegrade(&out, secAnomalyReadDetail(filename, err), false)
		}
	}

	var walk func(string, fs.FileInfo, int)
	walk = func(dir string, expected fs.FileInfo, depth int) {
		f, err := os.OpenFile(env.path(dir), os.O_RDONLY|secOpenFlags, 0)
		if err != nil {
			recordIssue(dir, err)
			return
		}
		defer f.Close()

		st, err := f.Stat()
		if err != nil {
			recordIssue(dir, err)
			return
		}
		// A replaced directory must not redirect the walk through a symlink.
		if !os.SameFile(expected, st) {
			recordIssue(dir, fs.ErrPermission)
			return
		}

		for ctx.Err() == nil {
			entries, readErr := f.ReadDir(min(remaining+1, 128))
			read = read || len(entries) > 0 || readErr == nil || errors.Is(readErr, io.EOF)
			for _, entry := range entries {
				if ctx.Err() != nil {
					return
				}
				if remaining == 0 {
					secAnomalyDegrade(&out, secDetail("truncated", dir), true)
					return
				}
				remaining--
				if entry.Type()&fs.ModeSymlink != 0 {
					continue
				}
				filename := path.Join(dir, entry.Name())
				info, err := entry.Info()
				if err != nil {
					recordIssue(filename, err)
					continue
				}
				switch {
				case info.Mode().IsRegular():
					visit(filename, info)
				case info.IsDir() && depth+1 < maxDepth:
					walk(filename, info, depth+1)
				case info.IsDir():
					secAnomalyDegrade(&out, secDetail("truncated", filename), true)
				}
			}
			if readErr != nil {
				if !errors.Is(readErr, io.EOF) {
					recordIssue(dir, readErr)
				}
				return
			}
		}
	}

	for _, root := range roots {
		if ctx.Err() != nil {
			break
		}
		if remaining == 0 {
			secAnomalyDegrade(&out, secDetail("truncated", root), true)
			break
		}
		info, err := os.Lstat(env.path(root))
		if err != nil {
			recordIssue(root, err)
			continue
		}
		if info.IsDir() {
			walk(root, info, 0)
		}
	}
	switch {
	case ctx.Err() != nil:
		secAnomalyDegrade(&out, "timeout", false)
		out.Detail = "timeout"
	case !read && out.Detail != "":
		out.State = edgeproto.SecurityFailed
	case !read:
		out.State, out.Detail = edgeproto.SecurityNotApplicable, "not_found"
	}
	return out
}

func secAnomalySizeItem(filename string, size uint64) edgeproto.SecurityItem {
	return edgeproto.SecurityItem{
		Key: filename, Summary: fmt.Sprintf("%s: %d bytes", filename, size),
		Attrs: map[string]string{"size": strconv.FormatUint(size, 10)},
	}
}

func secLogDirLarge(ctx context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const root = "/var/log"
	fileMin := secParam(p, hostrules.LogDirLarge, "file_gib_min") * secAnomalyGiB
	totalMin := secParam(p, hostrules.LogDirLarge, "total_gib_min") * secAnomalyGiB
	var total uint64
	var items []edgeproto.SecurityItem
	out := secAnomalyWalkFiles(ctx, env, []string{root}, 4, func(filename string, info fs.FileInfo) {
		size := uint64(info.Size())
		total += min(size, ^uint64(0)-total)
		if float64(size) >= fileMin {
			items = append(items, secAnomalySizeItem(filename, size))
		}
	})
	if float64(total) >= totalMin {
		items = append(items, secAnomalySizeItem(root, total))
	}
	out.Items = items
	return out
}

func secLargeFileGrowing(ctx context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	now := time.Now()
	if env.now != nil {
		now = env.now()
	}
	sizeMin := secParam(p, hostrules.LargeFileGrowing, "size_gib_min") * secAnomalyGiB
	cutoff := now.Add(-time.Duration(secParam(p, hostrules.LargeFileGrowing, "modified_minutes_max") * float64(time.Minute)))
	var items []edgeproto.SecurityItem
	out := secAnomalyWalkFiles(ctx, env, []string{"/var/log", "/tmp", "/var/tmp", "/home"}, 3, func(filename string, info fs.FileInfo) {
		mtime := info.ModTime()
		if float64(info.Size()) < sizeMin || mtime.Before(cutoff) || mtime.After(now) {
			return
		}
		item := secAnomalySizeItem(filename, uint64(info.Size()))
		item.Attrs["mtime"] = mtime.UTC().Format(time.RFC3339)
		items = append(items, item)
	})
	out.Items = items
	return out
}
