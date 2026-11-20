package catalogedit

import (
	"os"
	"path/filepath"

	"picus/internal/catalog"
)

type docView struct {
	File string `json:"file"`
	YAML string `json:"yaml"`
}

type fileView struct {
	docView
	Index int `json:"index"`
}

type entryLayers struct {
	Builtin *docView   `json:"builtin"`
	File    []fileView `json:"file"`
	UI      *docView   `json:"ui"`
}

func (l entryLayers) names() []string {
	names := []string{}
	if l.Builtin != nil {
		names = append(names, "builtin")
	}
	if len(l.File) != 0 {
		names = append(names, "file")
	}
	if l.UI != nil {
		names = append(names, "ui")
	}
	return names
}

func (l entryLayers) source() string {
	if l.UI != nil {
		return "ui"
	}
	if len(l.File) != 0 {
		return "file"
	}
	if l.Builtin != nil {
		return "builtin"
	}
	return ""
}

type entryDetail struct {
	Key           string            `json:"key"`
	Source        string            `json:"source"`
	Layers        entryLayers       `json:"layers"`
	Effective     any               `json:"effective"`
	EffectiveYAML string            `json:"effective_yaml"`
	UIValue       any               `json:"ui_value"`
	BelowValue    any               `json:"below_value"`
	Version       int               `json:"version"`
	Apply         catalog.ApplyMode `json:"apply_mode"`
}

func readEntries(root string, d catalog.Domain) (map[string]entryLayers, error) {
	byKey := make(map[string]entryLayers)
	if d.Builtin != nil {
		docs, err := d.Builtin()
		if err != nil {
			return nil, err
		}
		for _, doc := range docs {
			byKey[doc.Key] = entryLayers{Builtin: &docView{doc.File, string(doc.YAML)}, File: []fileView{}}
		}
	}
	if d.Key == nil {
		return byKey, nil
	}
	files, err := catalog.SiteFiles(root, d.Dir)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(root, d.Dir, file.Path))
		if err != nil {
			return nil, err
		}
		items, err := catalog.SiteDocs(d, file.Path, file.Layer, data)
		if err != nil {
			// The last reload records invalid files; keep the other entries visible in the editor.
			continue
		}
		for _, item := range items {
			doc := item.Value
			layer := byKey[doc.Key]
			if layer.File == nil {
				layer.File = []fileView{}
			}
			view := docView{doc.File, string(doc.YAML)}
			if file.Layer == "ui" {
				layer.UI = &view
			} else {
				layer.File = append(layer.File, fileView{view, item.Index})
			}
			byKey[doc.Key] = layer
		}
	}
	return byKey, nil
}

func effectiveYAML(root string, d catalog.Domain, key string) []byte {
	if d.Effective != nil {
		docs, err := d.Effective(root)
		if err == nil {
			for _, doc := range docs {
				if doc.Key == key {
					return doc.YAML
				}
			}
		}
	}
	return nil
}

func detail(root string, d catalog.Domain, key string, layers entryLayers, version int) (entryDetail, error) {
	if layers.File == nil {
		layers.File = []fileView{}
	}
	entry := entryDetail{Key: key, Source: layers.source(), Layers: layers, Version: version, Apply: d.Apply}
	data := effectiveYAML(root, d, key)
	entry.EffectiveYAML = string(data)
	entry.Effective, _ = yamlValue(data)
	entry.BelowValue = entry.Effective
	if layers.UI == nil {
		return entry, nil
	}
	var err error
	if entry.UIValue, err = yamlValue([]byte(layers.UI.YAML)); err != nil {
		return entryDetail{}, err
	}
	if d.Effective == nil {
		return entry, nil
	}
	tmp, err := copyCategory(root, d.Dir)
	if err != nil {
		return entryDetail{}, err
	}
	defer os.RemoveAll(tmp)
	files, err := catalog.SiteFiles(tmp, d.Dir)
	if err != nil {
		return entryDetail{}, err
	}
	for _, path := range uiFiles(files, key) {
		if err := os.Remove(filepath.Join(tmp, d.Dir, path)); err != nil {
			return entryDetail{}, err
		}
	}
	entry.BelowValue, _ = yamlValue(effectiveYAML(tmp, d, key))
	return entry, nil
}
