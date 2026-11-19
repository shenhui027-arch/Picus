package skills

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

// parseSkill splits SKILL.md into its front matter and trimmed body.
func parseSkill(data []byte) (meta Meta, body string, problem string, ok bool) {
	meta, body, _, problem = parseSkillDocument(data)
	return meta, body, problem, problem == ""
}

// parseSkillDocument also locates the trimmed body in the original file for findings.
func parseSkillDocument(data []byte) (Meta, string, int, string) {
	document := strings.ReplaceAll(strings.TrimPrefix(string(data), "\ufeff"), "\r\n", "\n")
	header, ok := strings.CutPrefix(document, "---\n")
	if !ok {
		return Meta{}, "", 0, "the file must start with a line containing only ---"
	}

	remaining := header
	for lineNumber := 2; ; lineNumber++ {
		line, rest, more := strings.Cut(remaining, "\n")
		if line == "---" {
			meta, err := decodeSkillMeta(header[:len(header)-len(remaining)])
			if err != nil {
				return Meta{}, "", 0, err.Error()
			}
			body := strings.TrimLeftFunc(rest, unicode.IsSpace)
			bodyLine := lineNumber + 1 + strings.Count(rest[:len(rest)-len(body)], "\n")
			return meta, strings.TrimRightFunc(body, unicode.IsSpace), bodyLine, ""
		}
		if !more {
			return Meta{}, "", 0, "the closing --- line is missing"
		}
		remaining = rest
	}
}

func decodeSkillMeta(header string) (Meta, error) {
	var doc yaml.Node
	decoder := yaml.NewDecoder(strings.NewReader(header))
	if err := decoder.Decode(&doc); err != nil {
		if err == io.EOF {
			return Meta{}, nil
		}
		return Meta{}, err
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return Meta{}, errors.New("front matter must be a YAML mapping")
	}
	var extraDoc yaml.Node
	if err := decoder.Decode(&extraDoc); err != io.EOF {
		if err != nil {
			return Meta{}, err
		}
		return Meta{}, errors.New("front matter must contain a single YAML document")
	}

	// Decoding into map[string]string alone lets yaml.v3 coerce scalar values to strings.
	var fields struct {
		Metadata any `yaml:"metadata"`
	}
	if err := doc.Decode(&fields); err != nil {
		return Meta{}, err
	}
	if fields.Metadata != nil {
		metadata, ok := fields.Metadata.(map[string]any)
		if !ok {
			return Meta{}, errors.New("metadata must be a mapping from strings to strings")
		}
		for _, key := range slices.Sorted(maps.Keys(metadata)) {
			if _, ok := metadata[key].(string); !ok {
				return Meta{}, fmt.Errorf("metadata key %q must have a string value", key)
			}
		}
	}
	var meta Meta
	if err := doc.Decode(&meta); err != nil {
		return Meta{}, err
	}
	return meta, nil
}

// renderSkill writes the defined fields in order, followed by any extra fields and the body.
func renderSkill(meta Meta, body string) []byte {
	header := yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	header.Content = append(header.Content,
		skillYAMLString("name"), skillYAMLString(meta.Name),
		skillYAMLString("description"), skillYAMLString(meta.Description),
	)
	if meta.License != "" {
		header.Content = append(header.Content, skillYAMLString("license"), skillYAMLString(meta.License))
	}
	if meta.Compatibility != "" {
		header.Content = append(header.Content, skillYAMLString("compatibility"), skillYAMLString(meta.Compatibility))
	}
	if len(meta.Metadata) != 0 {
		metadata := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		for _, key := range slices.Sorted(maps.Keys(meta.Metadata)) {
			metadata.Content = append(metadata.Content, skillYAMLString(key), skillYAMLString(meta.Metadata[key]))
		}
		header.Content = append(header.Content, skillYAMLString("metadata"), metadata)
	}
	if meta.AllowedTools != "" {
		header.Content = append(header.Content, skillYAMLString("allowed-tools"), skillYAMLString(meta.AllowedTools))
	}
	for _, key := range slices.Sorted(maps.Keys(meta.Extra)) {
		var value yaml.Node
		if err := value.Encode(meta.Extra[key]); err != nil {
			return nil
		}
		header.Content = append(header.Content, skillYAMLString(key), &value)
	}

	var result strings.Builder
	result.WriteString("---\n")
	encoder := yaml.NewEncoder(&result)
	encoder.SetIndent(2)
	if err := encoder.Encode(&header); err != nil {
		return nil
	}
	if err := encoder.Close(); err != nil {
		return nil
	}
	result.WriteString("---\n")
	if body != "" {
		result.WriteByte('\n')
		result.WriteString(body)
		if !strings.HasSuffix(body, "\n") {
			result.WriteByte('\n')
		}
	}
	return []byte(result.String())
}

func skillYAMLString(value string) *yaml.Node {
	node := &yaml.Node{}
	node.SetString(value)
	return node
}

// Title returns the localized title, the plain title, or the skill name, in that order.
func (m Meta) Title(lang string) string {
	if lang == "zh-TW" || lang == "en" {
		if title := m.Metadata[metaTitle+"."+lang]; title != "" {
			return title
		}
	}
	if title := m.Metadata[metaTitle]; title != "" {
		return title
	}
	return m.Name
}

// DescriptionIn returns the description in lang when available.
func (m Meta) DescriptionIn(lang string) string {
	if lang == "zh-TW" || lang == "en" {
		if description := m.Metadata["description."+lang]; description != "" {
			return description
		}
	}
	return m.Description
}

func (m Meta) Category() string {
	return m.Metadata[metaCategory]
}

// Tools returns the suggested platform tools as a non-nil slice.
func (m Meta) Tools() []string {
	tools := strings.Fields(m.Metadata[metaTools])
	if tools == nil {
		return []string{}
	}
	return tools
}

// titles returns the explicitly stored titles for lookup in any supported language.
func (m Meta) titles() []string {
	var titles []string
	for _, key := range []string{metaTitle, metaTitle + ".zh-TW", metaTitle + ".en"} {
		if title := m.Metadata[key]; title != "" {
			titles = append(titles, title)
		}
	}
	return titles
}

// apply updates the fields exposed in the console editor.
func (in Input) apply(meta *Meta) {
	meta.Name = in.Name
	meta.Description = in.Description
	// A caller can copy a catalog entry's Meta before editing it.
	metadata := maps.Clone(meta.Metadata)
	for _, entry := range []struct{ key, value string }{
		{metaTitle, in.Title},
		{metaCategory, in.Category},
		{metaTools, strings.Join(in.Tools, " ")},
	} {
		if entry.value == "" {
			delete(metadata, entry.key)
			continue
		}
		if metadata == nil {
			metadata = make(map[string]string)
		}
		metadata[entry.key] = entry.value
	}
	meta.Metadata = metadata
}
