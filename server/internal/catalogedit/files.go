package catalogedit

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"

	"picus/internal/catalog"
)

const uiFileMode fs.FileMode = 0o644

func uiPath(key string) string { return "ui/" + catalog.FileName(key) + ".yaml" }

type fileState struct {
	data []byte // nil means absent
	mode fs.FileMode
}

func savedFile(path string) (fileState, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fileState{}, nil
	}
	if err != nil {
		return fileState{}, err
	}
	if !info.Mode().IsRegular() {
		return fileState{}, fmt.Errorf("界面层路径 %s 不是普通文件", path)
	}
	data, err := os.ReadFile(path)
	return fileState{data: data, mode: info.Mode().Perm()}, err
}

// writeUI replaces just one file. Temporary files are hidden from LoadSite.
func writeUI(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	// UI belongs to the installation. Do not resolve a linked category or UI directory for writes.
	for _, parent := range []string{filepath.Dir(dir), dir} {
		if info, err := os.Lstat(parent); err == nil && !info.IsDir() {
			return fmt.Errorf("界面层上级路径 %s 不是目录", parent)
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if data == nil {
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil {
			syncUIParent(dir)
		}
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".catalog-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(data)
	if writeErr == nil {
		writeErr = tmp.Sync()
	}
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	syncUIParent(dir)
	return nil
}

func syncUIParent(dir string) {
	if runtime.GOOS != "linux" {
		return
	}
	f, err := os.Open(dir)
	if err == nil {
		err = errors.Join(f.Sync(), f.Close())
	}
	if err != nil {
		slog.Warn("catalog directory sync failed", "directory", dir, "error", err)
	}
}

// copyCategory builds a private, disposable catalog root, including any
// category on which the proposed value depends.
func copyCategory(root string, dirs ...string) (string, error) {
	tmp, err := os.MkdirTemp("", "picus-catalog-*")
	if err != nil {
		return "", err
	}
	for _, dir := range dirs {
		files, err := catalog.SiteFiles(root, dir)
		if err != nil {
			_ = os.RemoveAll(tmp)
			return "", err
		}
		for _, file := range files {
			from, to := filepath.Join(root, dir, file.Path), filepath.Join(tmp, dir, file.Path)
			data, err := os.ReadFile(from)
			if err == nil {
				err = os.MkdirAll(filepath.Dir(to), 0o750)
			}
			if err == nil {
				err = os.WriteFile(to, data, 0o640)
			}
			if err != nil {
				_ = os.RemoveAll(tmp)
				return "", err
			}
		}
	}
	return tmp, nil
}

func uiFiles(files []catalog.SiteFile, key string) []string {
	var paths []string
	stem := "ui/" + catalog.FileName(key)
	for _, file := range files {
		if file.Layer == "ui" && strings.TrimSuffix(file.Path, filepath.Ext(file.Path)) == stem {
			paths = append(paths, file.Path)
		}
	}
	return paths
}

type uiFile struct {
	path string
	fileState
}

// savedUI returns all UI files for the key in load order, including manually named .yml files.
func savedUI(root, dir, key string) ([]uiFile, error) {
	files, err := catalog.SiteFiles(root, dir)
	if err != nil {
		return nil, err
	}
	var previous []uiFile
	for _, path := range uiFiles(files, key) {
		state, err := savedFile(filepath.Join(root, dir, path))
		if err != nil {
			return nil, err
		}
		if state.data != nil {
			previous = append(previous, uiFile{path, state})
		}
	}
	return previous, nil
}

func lastUI(files []uiFile) uiFile {
	if len(files) == 0 {
		return uiFile{}
	}
	return files[len(files)-1]
}

// replaceUI removes aliases and writes the canonical YAML file. Undo covers each completed
// mutation, including a partial replacement involving a manually named alias.
func replaceUI(root, dir, key string, previous []uiFile, data []byte) (undo func() error, err error) {
	var changed []uiFile
	path := uiPath(key)
	primary := uiFile{path: path}
	undo = func() error {
		var err error
		for i := len(changed) - 1; i >= 0; i-- {
			file := changed[i]
			err = errors.Join(err, writeUI(filepath.Join(root, dir, file.path), file.data, file.mode))
		}
		return err
	}
	for _, file := range previous {
		if file.path == path && data != nil {
			primary = file
			continue
		}
		if err := writeUI(filepath.Join(root, dir, file.path), nil, 0); err != nil {
			return undo, err
		}
		changed = append(changed, file)
	}
	if data != nil {
		abs := filepath.Join(root, dir, path)
		if primary.data == nil {
			state, err := savedFile(abs)
			if err != nil {
				return undo, err
			}
			if state.data != nil {
				return undo, fmt.Errorf("界面层文件 %s 已被占用", path)
			}
		}
		if err := writeUI(abs, data, uiFileMode); err != nil {
			return undo, err
		}
		changed = append(changed, primary)
	}
	return undo, nil
}

func mapping(data []byte) (*yaml.Node, map[string]yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc, extra yaml.Node
	if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
		return nil, nil, errors.New("请提供一个 YAML 映射")
	} else if err != nil {
		return nil, nil, err
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, nil, errors.New("条目必须是单个映射")
	}
	if err := dec.Decode(&extra); err == nil {
		return nil, nil, errors.New("只允许一个 YAML 文档")
	} else if !errors.Is(err, io.EOF) {
		return nil, nil, err
	}
	node := doc.Content[0]
	var fields map[string]yaml.Node
	if err := node.Decode(&fields); err != nil {
		return nil, nil, err
	}
	return node, fields, nil
}

func blockYAML(node *yaml.Node, first string) ([]byte, error) {
	var clearFlow func(*yaml.Node)
	clearFlow = func(n *yaml.Node) {
		n.Style &^= yaml.FlowStyle | yaml.DoubleQuotedStyle | yaml.SingleQuotedStyle
		for _, child := range n.Content {
			clearFlow(child)
		}
	}
	clearFlow(node)
	if first != "" {
		for i := 2; i < len(node.Content); i += 2 {
			if node.Content[i].Value == first {
				k, v := node.Content[i], node.Content[i+1]
				copy(node.Content[2:i+2], node.Content[:i])
				node.Content[0], node.Content[1] = k, v
				break
			}
		}
	}
	return yaml.Marshal(node)
}
