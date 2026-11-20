// Package catalog loads and merges file-backed catalogs.
package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"gopkg.in/yaml.v3"
)

// File is one catalog document and its path relative to the source filesystem.
type File[T any] struct {
	Name  string
	Value T
}

// Load decodes one strict YAML document per matching file, in glob order.
func Load[T any](fsys fs.FS, pattern string) ([]File[T], error) {
	names, err := fs.Glob(fsys, pattern)
	if err != nil {
		return nil, fmt.Errorf("%s：%w", pattern, err)
	}
	files := make([]File[T], 0, len(names))
	var issues Errors
	for _, name := range names {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			issues.Add(fmt.Errorf("%s：%w", name, err))
			continue
		}
		value, err := decode[T](data)
		if err != nil {
			issues.Add(FieldError{File: name, Path: "$", Message: err.Error()})
			continue
		}
		files = append(files, File[T]{Name: name, Value: value})
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	return files, nil
}

func decode[T any](data []byte) (T, error) {
	var value T
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&value); err != nil {
		if errors.Is(err, io.EOF) {
			return value, errors.New("第 1 行：缺少 YAML 文档")
		}
		return value, err
	}
	var extra yaml.Node
	err := dec.Decode(&extra)
	if err == nil {
		return value, fmt.Errorf("第 %d 行：只允许一个 YAML 文档", extra.Line)
	}
	if !errors.Is(err, io.EOF) {
		return value, err
	}
	return value, nil
}
