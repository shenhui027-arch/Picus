package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Item is one entry of a site file. A site file holds one entry (a mapping) or several (a sequence).
type Item[T any] struct {
	File  string // path of the file, as given to LoadSite joined with the file name
	Index int    // position in a sequence file; -1 for a file that holds a single mapping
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

// LoadSite reads the site additions under root/dir: every *.yaml and *.yml file, in file-name order,
// so a later file overrides an earlier one when the caller merges them in order. A missing directory
// and a file holding only comments are empty. Parsing is strict like Load: an unknown field is an
// error carrying the file name and line, and every file's problems are reported together.
func LoadSite[T any](root, dir string) ([]Item[T], error) {
	base := filepath.Join(root, dir)
	entries, err := os.ReadDir(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取现场目录 %s：%w", base, err)
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if e.IsDir() || strings.HasPrefix(name, ".") || (ext != ".yaml" && ext != ".yml") {
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)
	var items []Item[T]
	var issues Errors
	for _, name := range names {
		file := filepath.Join(base, name)
		data, err := os.ReadFile(file)
		if err != nil {
			issues.Add(fmt.Errorf("%s：%w", file, err))
			continue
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
			items = append(items, Item[T]{File: file, Index: index, Value: v})
		}
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

// decodeSite decodes one document that is either a mapping (one entry) or a sequence of entries.
func decodeSite[T any](data []byte) (values []T, list bool, err error) {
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
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	switch node.Content[0].Kind {
	case yaml.SequenceNode:
		if err := dec.Decode(&values); err != nil {
			return nil, true, err
		}
		return values, true, nil
	case yaml.MappingNode:
		var value T
		if err := dec.Decode(&value); err != nil {
			return nil, false, err
		}
		return []T{value}, false, nil
	case yaml.ScalarNode:
		if node.Content[0].Tag == "!!null" {
			return nil, false, nil
		}
	}
	return nil, false, fmt.Errorf("第 %d 行：应为一项（映射）或多项（列表）", node.Content[0].Line)
}
