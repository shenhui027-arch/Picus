package skills

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"
)

//go:embed builtin/*.md
var builtinFiles embed.FS

func embeddedBuiltins() fs.FS {
	sub, err := fs.Sub(builtinFiles, "builtin")
	if err != nil {
		panic(err) // the directory is part of the binary; this cannot happen
	}
	return sub
}

type frontMatter struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	Category    string   `yaml:"category"`
	Tools       []string `yaml:"tools"`
	I18n        map[string]struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	} `yaml:"i18n"`
}

// parseSkillFile reads a Markdown file that starts with a YAML front matter block.
func parseSkillFile(data []byte, meta *frontMatter) (Input, error) {
	text := strings.ReplaceAll(string(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))), "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return Input{}, fmt.Errorf("缺少开头的 YAML front matter")
	}
	head, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return Input{}, fmt.Errorf("front matter 没有以 --- 结束")
	}
	decoder := yaml.NewDecoder(strings.NewReader(head))
	decoder.KnownFields(true)
	if err := decoder.Decode(meta); err != nil {
		return Input{}, fmt.Errorf("front matter 解析失败: %w", err)
	}
	in := Input{Name: meta.Name, Description: meta.Description, Category: meta.Category, Instructions: body, Tools: meta.Tools}.normalized()
	if err := in.validate(); err != nil {
		return Input{}, err
	}
	return in, nil
}

// loadBuiltins parses every file of the source, by file name order. One bad file fails the whole
// load: a build that ships a broken skill should not start with half of them.
func loadBuiltins(source fs.FS, metadata ...map[string]frontMatter) ([]Input, error) {
	names, err := fs.Glob(source, "*.md")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	var items []Input
	seen := map[string]string{}
	for _, name := range names {
		data, err := fs.ReadFile(source, name)
		if err != nil {
			return nil, err
		}
		var meta frontMatter
		in, err := parseSkillFile(data, &meta)
		if err != nil {
			return nil, fmt.Errorf("内置技能 %s: %w", name, err)
		}
		if other, dup := seen[in.Name]; dup {
			return nil, fmt.Errorf("内置技能 %s 与 %s 重名: %s", name, other, in.Name)
		}
		seen[in.Name] = name
		items = append(items, in)
		if len(metadata) > 0 {
			metadata[0][in.Name] = meta
		}
	}
	return items, nil
}

// Seed brings the built-in skills in the database up to date with the files shipped with this
// build, matching by name: new ones are added (enabled), existing ones get the latest content with
// their enabled flag and use count kept, and ones whose file is gone are removed. A custom skill
// that has the name of a built-in one is left alone.
func (m *Module) Seed(ctx context.Context) error {
	metadata := make(map[string]frontMatter)
	items, err := loadBuiltins(m.source, metadata)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(items))
	for _, in := range items {
		names = append(names, in.Name)
	}
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		for _, in := range items {
			var id int64
			var builtin bool
			err := tx.QueryRow(ctx, `SELECT id, builtin FROM skills WHERE name = $1`, in.Name).Scan(&id, &builtin)
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				if _, err := tx.Exec(ctx, `
					INSERT INTO skills (name, description, category, instructions, tools, builtin, owner)
					VALUES ($1, $2, $3, $4, $5, true, $6)`,
					in.Name, in.Description, in.Category, in.Instructions, in.Tools, builtinOwner); err != nil {
					return err
				}
			case err != nil:
				return err
			case !builtin:
				m.log.Warn("custom skill has the name of a built-in one; the built-in version was not installed", "name", in.Name)
			default:
				if _, err := tx.Exec(ctx, `
					UPDATE skills SET description = $2, category = $3, instructions = $4, tools = $5, updated_at = now()
					WHERE id = $1 AND (description, category, instructions, tools) IS DISTINCT FROM ($2, $3, $4, $5)`,
					id, in.Description, in.Category, in.Instructions, in.Tools); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM skills WHERE builtin AND NOT (name = ANY($1))`, names)
		return err
	})
	if err == nil {
		m.builtinMetadata = metadata
	}
	return err
}
