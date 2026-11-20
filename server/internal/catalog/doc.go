package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Doc is one catalog entry, serialized as a YAML mapping.
type Doc struct {
	Key, File string
	YAML      []byte
}

// KeyField reads a required scalar entry key.
func KeyField(field string) func(map[string]yaml.Node) (string, error) {
	return func(entry map[string]yaml.Node) (string, error) {
		node := entry[field]
		var key string
		if node.Kind == 0 || node.Decode(&key) != nil || strings.TrimSpace(key) == "" {
			return "", FieldError{Path: "$." + field, Message: "请输入条目键"}
		}
		return key, nil
	}
}

// FileName encodes a key as a single, non-hidden file name without an extension.
func FileName(key string) string {
	const digits = "0123456789ABCDEF"
	var name strings.Builder
	for i := 0; i < len(key); i++ {
		b := key[i]
		if b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' ||
			b == '_' || b == '-' || b == '.' && i != 0 {
			name.WriteByte(b)
		} else {
			name.WriteByte('%')
			name.WriteByte(digits[b>>4])
			name.WriteByte(digits[b&15])
		}
	}
	encoded := name.String()
	const maxPrefix = 200
	if len(encoded) <= maxPrefix {
		return encoded
	}
	end := maxPrefix
	if i := strings.LastIndexByte(encoded[:end], '%'); i >= 0 && end-i < 3 {
		end = i
	}
	sum := sha256.Sum256([]byte(key))
	return encoded[:end] + "-" + hex.EncodeToString(sum[:6])
}

// KeyPath locates the key in a raw mapping for filename and URL diagnostics.
func (d Domain) KeyPath(entry map[string]yaml.Node) string {
	_, err := d.Key(nil)
	if field, ok := err.(FieldError); ok && field.Path != "" {
		if _, exists := entry[strings.TrimPrefix(strings.TrimPrefix(field.Path, "$"), ".")]; exists {
			return field.Path
		}
		for _, name := range []string{"builtin", "disable"} {
			if _, exists := entry[name]; exists {
				return "$." + name
			}
		}
		return field.Path
	}
	return "$"
}

// SiteDocs splits a site file into its raw entries, retaining source locations.
func SiteDocs(d Domain, file, layer string, data []byte) ([]Item[Doc], error) {
	nodes, list, err := siteNodes(data)
	if err != nil {
		return nil, FieldError{File: file, Path: "$", Message: err.Error()}
	}
	if layer == "ui" && (list || len(nodes) != 1) {
		return nil, FieldError{File: file, Path: "$", Message: "界面层文件必须包含一个映射"}
	}
	items := make([]Item[Doc], 0, len(nodes))
	for i, node := range nodes {
		item := Item[Doc]{File: file, Index: -1, Layer: layer}
		if list {
			item.Index = i
		}
		var fields map[string]yaml.Node
		if node.Kind != yaml.MappingNode {
			return nil, item.Error("", "条目必须是映射")
		}
		if err := node.Decode(&fields); err != nil {
			return nil, item.Error("", "%v", err)
		}
		key, err := d.Key(fields)
		if field, ok := err.(FieldError); ok {
			return nil, item.Error(strings.TrimPrefix(strings.TrimPrefix(field.Path, "$"), "."), "%s", field.Message)
		}
		if err != nil {
			return nil, item.Error("", "%v", err)
		}
		if layer == "ui" && FileName(key) != strings.TrimSuffix(filepath.Base(file), filepath.Ext(file)) {
			return nil, item.Error(strings.TrimPrefix(strings.TrimPrefix(d.KeyPath(fields), "$"), "."), "文件名必须为 %q", FileName(key)+filepath.Ext(file))
		}
		doc := data
		if list {
			// Resolve aliases before separating list members that may share anchors.
			var value any
			if err := node.Decode(&value); err != nil {
				return nil, item.Error("", "%v", err)
			}
			doc, err = yaml.Marshal(value)
			if err != nil {
				return nil, item.Error("", "%v", err)
			}
		}
		item.Value = Doc{Key: key, File: file, YAML: doc}
		items = append(items, item)
	}
	return items, nil
}

// BuiltinDocs reads embedded mappings, splitting a list file into one doc per entry.
func BuiltinDocs(fsys fs.FS, pattern string, key func(map[string]yaml.Node) (string, error)) ([]Doc, error) {
	files, err := fs.Glob(fsys, pattern)
	if err != nil {
		return nil, err
	}
	var docs []Doc
	for _, file := range files {
		data, err := fs.ReadFile(fsys, file)
		if err != nil {
			return nil, err
		}
		items, err := SiteDocs(Domain{Key: key}, file, "builtin", data)
		if err != nil {
			return nil, err
		}
		docs = append(docs, Values(items)...)
	}
	return docs, nil
}

// ValueDocs serializes typed built-in or merged values in the domain's YAML shape.
func ValueDocs[T any](values []T, key func(T) string) ([]Doc, error) {
	docs := make([]Doc, 0, len(values))
	for _, value := range values {
		id := key(value)
		data, err := yaml.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("%s：%w", id, err)
		}
		docs = append(docs, Doc{Key: id, YAML: data})
	}
	return docs, nil
}

// FileDocs serializes typed built-ins whose entries span multiple files or are generated.
func FileDocs[T any](files []File[T], key func(T) string) ([]Doc, error) {
	values := make([]T, 0, len(files))
	for _, file := range files {
		values = append(values, file.Value)
	}
	docs, err := ValueDocs(values, key)
	if err != nil {
		return nil, err
	}
	for i := range docs {
		docs[i].File = files[i].Name
	}
	return docs, nil
}
