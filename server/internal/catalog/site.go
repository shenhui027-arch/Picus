package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Item is one entry of a site file. A site file holds one entry (a mapping) or several (a sequence).
type Item[T any] struct {
	File  string // path of the file, as given to LoadSite joined with the file name
	Index int    // position in a sequence file; -1 for a file that holds a single mapping
	Layer string // "file" or "ui"
	Value T
}

// Where names the entry for error messages: the file, plus the position when the file holds a list.
func (i Item[T]) Where() string {
	if i.Index < 0 {
		return i.File
	}
	return fmt.Sprintf("%s[%d]", i.File, i.Index)
}

// Error reports a problem with this entry at a field path inside it ("" for the entry itself).
func (i Item[T]) Error(path, format string, args ...any) FieldError {
	p := "$"
	if i.Index >= 0 {
		p = fmt.Sprintf("$[%d]", i.Index)
	}
	if path != "" {
		p += "." + path
	}
	return FieldError{File: i.File, Path: p, Message: fmt.Sprintf(format, args...)}
}

// Values returns the entries' values in order.
func Values[T any](items []Item[T]) []T {
	out := make([]T, 0, len(items))
	for _, item := range items {
		out = append(out, item.Value)
	}
	return out
}

// SiteFile is a YAML file path relative to its category.
type SiteFile struct {
	Path  string
	Layer string
}

// SiteFiles lists site YAML in merge order: top-level files followed by UI files.
func SiteFiles(root, dir string) ([]SiteFile, error) {
	var files []SiteFile
	for _, layer := range []string{"file", "ui"} {
		sub := ""
		if layer == "ui" {
			sub = "ui"
		}
		base := filepath.Join(root, dir, sub)
		info, err := os.Lstat(base)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, FieldError{File: base, Path: "$", Message: fmt.Sprintf("读取现场目录：%v", err)}
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, FieldError{File: base, Path: "$", Message: "现场目录不能是符号链接"}
		}
		entries, err := os.ReadDir(base)
		if err != nil {
			return nil, FieldError{File: base, Path: "$", Message: fmt.Sprintf("读取现场目录：%v", err)}
		}
		for _, e := range entries {
			name := e.Name()
			ext := strings.ToLower(filepath.Ext(name))
			if e.IsDir() || strings.HasPrefix(name, ".") || (ext != ".yaml" && ext != ".yml") {
				continue
			}
			if e.Type()&os.ModeSymlink != 0 {
				return nil, FieldError{File: filepath.Join(base, name), Path: "$", Message: "现场 YAML 文件不能是符号链接"}
			}
			files = append(files, SiteFile{Path: filepath.ToSlash(filepath.Join(sub, name)), Layer: layer})
		}
	}
	return files, nil
}

// LoadSite strictly decodes the site's mappings and lists in merge order.
func LoadSite[T any](root, dir string) ([]Item[T], error) {
	files, err := SiteFiles(root, dir)
	if err != nil {
		return nil, err
	}
	var items []Item[T]
	var issues Errors
	d, _ := Lookup(dir)
	for _, source := range files {
		file := filepath.Join(root, dir, source.Path)
		data, err := os.ReadFile(file)
		if err != nil {
			issues.Add(FieldError{File: file, Path: "$", Message: err.Error()})
			continue
		}
		if source.Layer == "ui" {
			if d.Key == nil {
				issues.Add(FieldError{File: file, Path: "$", Message: "此类别不支持界面层文件"})
				continue
			}
			if _, err := SiteDocs(d, file, source.Layer, data); err != nil {
				issues.Add(err)
				continue
			}
		}
		values, list, err := decodeSite[T](data)
		if err != nil {
			issues.Add(FieldError{File: file, Path: "$", Message: err.Error()})
			continue
		}
		for i, v := range values {
			index := -1
			if list {
				index = i
			}
			items = append(items, Item[T]{File: file, Index: index, Layer: source.Layer, Value: v})
		}
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

// siteNodes reads one mapping or a sequence, allowing empty top-level site files.
func siteNodes(data []byte) (nodes []*yaml.Node, list bool, err error) {
	var node yaml.Node
	probe := yaml.NewDecoder(bytes.NewReader(data))
	if err := probe.Decode(&node); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var extra yaml.Node
	if err := probe.Decode(&extra); err == nil {
		return nil, false, fmt.Errorf("第 %d 行：只允许一个 YAML 文档；多项请写成列表", extra.Line)
	} else if !errors.Is(err, io.EOF) {
		return nil, false, err
	}
	if len(node.Content) == 0 {
		return nil, false, nil
	}
	value := node.Content[0]
	switch value.Kind {
	case yaml.SequenceNode:
		return value.Content, true, nil
	case yaml.MappingNode:
		return []*yaml.Node{value}, false, nil
	case yaml.ScalarNode:
		if value.Tag == "!!null" {
			return nil, false, nil
		}
	}
	return nil, false, fmt.Errorf("第 %d 行：应为一项（映射）或多项（列表）", value.Line)
}

// decodeSite decodes one document that is either a mapping or a sequence of entries.
func decodeSite[T any](data []byte) (values []T, list bool, err error) {
	nodes, list, err := siteNodes(data)
	if err != nil || len(nodes) == 0 {
		return nil, list, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if list {
		err := dec.Decode(&values)
		return values, true, err
	}
	var value T
	if err := dec.Decode(&value); err != nil {
		return nil, false, err
	}
	return []T{value}, false, nil
}
