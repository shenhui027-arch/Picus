package catalogedit

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"

	"picus/internal/auth"
	"picus/internal/catalog"
)

// Scan records changes to files made outside the API. It never activates a catalog.
func (s *Service) Scan(ctx context.Context, dir string) (int, error) {
	d, err := editableDomain(dir)
	if err != nil {
		return 0, err
	}
	unlock := catalog.Lock(dir)
	defer unlock()
	return s.scanLocked(ctx, d, "")
}

func (s *Service) scanLocked(ctx context.Context, d catalog.Domain, actor string) (int, error) {
	tx, err := s.begin(ctx, d.Dir)
	if err != nil {
		return 0, err
	}
	defer rollbackTx(ctx, tx)
	count, err := s.scanIn(ctx, tx, d)
	if err != nil {
		return 0, err
	}
	if actor != "" {
		if err := auth.AuditDetailIn(ctx, tx, actor, "catalog.reload", "catalog:"+d.Dir, map[string]any{"file_changes": count}); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *Service) scanIn(ctx context.Context, tx pgx.Tx, d catalog.Domain) (int, error) {
	type fingerprint struct{ hash, content string }
	saved := map[string]fingerprint{}
	rows, err := tx.Query(ctx, "SELECT path, sha256, content FROM catalog_files WHERE category=$1", d.Dir)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		var fp fingerprint
		if err := rows.Scan(&path, &fp.hash, &fp.content); err != nil {
			return 0, err
		}
		saved[path] = fp
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	files, err := catalog.SiteFiles(s.root, d.Dir)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(s.root, d.Dir, file.Path))
		if err != nil {
			return 0, err
		}
		old, exists := saved[file.Path]
		delete(saved, file.Path)
		if exists && old.hash == sha(data) {
			continue
		}
		var before []byte
		if exists {
			before = []byte(old.content)
		}
		n, err := s.scanFile(ctx, tx, d, file, before, data)
		if err != nil {
			return 0, err
		}
		count += n
	}
	for _, path := range slices.Sorted(maps.Keys(saved)) {
		layer := "file"
		if strings.HasPrefix(path, "ui/") {
			layer = "ui"
		}
		n, err := s.scanFile(ctx, tx, d, catalog.SiteFile{Path: path, Layer: layer}, []byte(saved[path].content), nil)
		if err != nil {
			return 0, err
		}
		count += n
	}
	return count, nil
}

type entrySnapshot struct {
	yaml     *string
	value    any
	redacted bool
}

func snapshots(d catalog.Domain, file catalog.SiteFile, data []byte) (map[string]entrySnapshot, error) {
	if data == nil {
		return nil, nil
	}
	items, err := catalog.SiteDocs(d, file.Path, file.Layer, data)
	if err != nil {
		return nil, err
	}
	out := make(map[string]entrySnapshot, len(items))
	for _, item := range items {
		var value any
		if err := yaml.Unmarshal(item.Value.YAML, &value); err != nil {
			return nil, item.Error("", "%v", err)
		}
		normalized, err := yaml.Marshal(value)
		if err != nil {
			return nil, item.Error("", "%v", err)
		}
		safe := redactYAML(d.Dir, normalized)
		redacted := !bytes.Equal(safe, normalized)
		if redacted {
			value = nil
			if err := yaml.Unmarshal(safe, &value); err != nil {
				return nil, item.Error("", "%v", err)
			}
		}
		out[item.Value.Key] = entrySnapshot{yaml: nullableYAML(safe), value: value, redacted: redacted}
	}
	return out, nil
}

func (s *Service) scanFile(ctx context.Context, tx pgx.Tx, d catalog.Domain, file catalog.SiteFile, before, after []byte) (int, error) {
	old, oldErr := snapshots(d, file, before)
	now, newErr := snapshots(d, file, after)
	if err := errors.Join(oldErr, newErr); err != nil {
		s.log.Warn("catalog file change could not be parsed", "category", d.Dir, "file", file.Path, "error", err)
		return 0, nil
	}
	keys := make(map[string]entrySnapshot, len(old)+len(now))
	maps.Copy(keys, old)
	maps.Copy(keys, now)
	count := 0
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		a, b := old[key], now[key]
		// The file fingerprint is over the original bytes. Keep a version when that
		// fingerprint changed but masking may have hidden the changed field.
		maskedChange := a.yaml != nil && b.yaml != nil && b.redacted
		if reflect.DeepEqual(a.value, b.value) && !maskedChange {
			continue
		}
		latest, err := entryVersion(ctx, tx, d.Dir, key)
		if err != nil {
			return 0, err
		}
		if err := recordVersion(ctx, tx, versionRow{
			Category: d.Dir, Key: key, Version: latest.Version + 1, Op: "file_change",
			Source: "file", Layer: file.Layer, File: file.Path, Before: a.yaml, After: b.yaml,
		}); err != nil {
			return 0, err
		}
		count++
	}
	return count, recordFile(ctx, tx, d.Dir, file.Path, after)
}

type healFile struct {
	id        int64
	key, path string
	op, from  string
	data      []byte
	unchanged bool
}

// Heal recreates valid missing UI files from their latest UI-layer version.
func (s *Service) Heal(ctx context.Context, dir string) (count int, err error) {
	d, err := editableDomain(dir)
	if err != nil {
		return 0, err
	}
	unlock := catalog.Lock(dir)
	defer unlock()
	return s.healLocked(ctx, d)
}

func (s *Service) healLocked(ctx context.Context, d catalog.Domain) (count int, err error) {
	dir := d.Dir
	tx, err := s.begin(ctx, dir)
	if err != nil {
		return 0, err
	}
	defer rollbackTx(ctx, tx)

	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (entry_key) id, entry_key, op, file, after_yaml
		FROM catalog_versions WHERE category=$1 AND layer='ui' ORDER BY entry_key, version DESC`, dir)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	files, err := catalog.SiteFiles(s.root, dir)
	if err != nil {
		return 0, err
	}
	var missing []healFile
	redactions := make(map[int64][]byte)
	for rows.Next() {
		var v healFile
		var after *string
		if err := rows.Scan(&v.id, &v.key, &v.op, &v.from, &after); err != nil {
			return 0, err
		}
		if v.op == "import" && after != nil {
			data := yamlBytes(after)
			if safe := redactYAML(dir, data); !bytes.Equal(safe, data) {
				redactions[v.id] = safe
			}
		}
		if after != nil && len(uiFiles(files, v.key)) == 0 {
			v.path, v.data = uiPath(v.key), yamlBytes(after)
			missing = append(missing, v)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	valid, err := s.validateHealing(ctx, tx, d, missing)
	if err != nil {
		return 0, err
	}
	var written []healFile
	defer func() {
		if err != nil {
			for _, v := range written {
				if removeErr := writeUI(filepath.Join(s.root, dir, v.path), nil, 0); removeErr != nil {
					err = errors.Join(err, removeErr)
				}
			}
		}
	}()
	for _, v := range valid {
		path := filepath.Join(s.root, dir, v.path)
		existing, err := savedFile(path)
		if err != nil {
			return 0, err
		}
		if existing.data != nil {
			continue
		}
		if v.unchanged {
			if _, err := tx.Exec(ctx, `UPDATE catalog_versions SET after_yaml=NULL, note=$1 WHERE id=$2 AND op='import'`,
				"从 0.1.7 导入：与默认一致，未生效", v.id); err != nil {
				return 0, err
			}
			delete(redactions, v.id)
			if err := auth.AuditDetailIn(ctx, tx, "system", "catalog.import_skipped", target(dir, v.key),
				map[string]any{"reason": "与默认一致", "version_id": v.id}); err != nil {
				return 0, err
			}
			continue
		}
		if err := writeUI(path, v.data, uiFileMode); err != nil {
			return 0, err
		}
		written = append(written, v)
		action := "catalog.self_heal"
		if v.op == "import" {
			action = "catalog.import"
			if _, err := tx.Exec(ctx, "UPDATE catalog_versions SET file=$1, after_yaml=$2 WHERE id=$3 AND op='import'", v.path, string(redactYAML(dir, v.data)), v.id); err != nil {
				return 0, err
			}
			delete(redactions, v.id)
		}
		if v.from != v.path && strings.HasPrefix(v.from, "ui/") {
			if err := recordFile(ctx, tx, dir, v.from, nil); err != nil {
				return 0, err
			}
		}
		if err := recordFile(ctx, tx, dir, v.path, v.data); err != nil {
			return 0, err
		}
		if err := auth.AuditDetailIn(ctx, tx, "system", action, target(dir, v.key), map[string]any{"version_id": v.id}); err != nil {
			return 0, err
		}
	}
	// Imports arrive directly from SQL. Scrub history even when validation skips the
	// import or an existing UI file makes reconstruction unnecessary.
	for id, data := range redactions {
		if _, err := tx.Exec(ctx, "UPDATE catalog_versions SET after_yaml=$1 WHERE id=$2 AND op='import'", string(data), id); err != nil {
			return 0, err
		}
	}
	if len(written) != 0 {
		_, buildErr := d.Build(s.root)
		problems, _ := catalog.SplitIssues(buildErr)
		if err := problems.Err(); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	for _, v := range written {
		if v.op == "import" {
			s.log.Info("已将导入的目录条目写入界面层", "category", dir, "file", v.path)
		} else {
			s.log.Warn("界面层文件缺失，已从版本库重建", "category", dir, "file", v.path)
		}
	}
	return len(written), nil
}

func (s *Service) validateHealing(ctx context.Context, tx pgx.Tx, d catalog.Domain, missing []healFile) ([]healFile, error) {
	skip := func(v healFile, reason error) error {
		s.log.Warn("目录条目校验失败，已跳过重建", "category", d.Dir, "file", v.path, "operation", v.op, "error", reason)
		if v.op == "import" {
			return auth.AuditDetailIn(ctx, tx, "system", "catalog.import_skipped", target(d.Dir, v.key),
				map[string]any{"version_id": v.id, "error": reason.Error()})
		}
		return nil
	}
	var candidates []healFile
	var edits []pendingEdit
	for _, v := range missing {
		existing, err := savedFile(filepath.Join(s.root, d.Dir, v.path))
		if err != nil {
			return nil, err
		}
		if existing.data != nil {
			continue
		}
		if v.op == "import" {
			node, fields, parseErr := mapping(v.data)
			err = parseErr
			if err == nil {
				v.data, err = blockYAML(node, strings.TrimPrefix(d.KeyPath(fields), "$."))
			}
		}
		if err == nil {
			_, err = catalog.SiteDocs(d, v.path, "ui", v.data)
		}
		if err != nil {
			if err := skip(v, err); err != nil {
				return nil, err
			}
			continue
		}
		candidates = append(candidates, v)
		edits = append(edits, pendingEdit{key: v.key, after: v.data})
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	tmp, err := s.stage(d, edits)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	validate := func() error {
		_, err := d.Build(tmp)
		problems, _ := catalog.SplitIssues(err)
		return problems.Err()
	}
	if err := validate(); err == nil {
		return candidates, markUnchangedImports(tmp, d, candidates)
	}

	// A valid set may contain dependencies. Try it together first, then keep only entries
	// that validate with the entries already accepted when an invalid entry spoils the set.
	for _, v := range candidates {
		if err := writeUI(filepath.Join(tmp, d.Dir, v.path), nil, 0); err != nil {
			return nil, err
		}
	}
	valid := make([]healFile, 0, len(candidates))
	for len(candidates) != 0 {
		var rejected []healFile
		var reasons []error
		for _, v := range candidates {
			path := filepath.Join(tmp, d.Dir, v.path)
			if err := writeUI(path, v.data, uiFileMode); err != nil {
				return nil, err
			}
			if err := validate(); err != nil {
				if removeErr := writeUI(path, nil, 0); removeErr != nil {
					return nil, removeErr
				}
				rejected = append(rejected, v)
				reasons = append(reasons, err)
			} else {
				valid = append(valid, v)
			}
		}
		if len(rejected) == len(candidates) {
			for i, v := range rejected {
				if err := skip(v, reasons[i]); err != nil {
					return nil, err
				}
			}
			break
		}
		candidates = rejected
	}
	return valid, markUnchangedImports(tmp, d, valid)
}

func markUnchangedImports(root string, d catalog.Domain, valid []healFile) error {
	if d.Effective == nil || !slices.ContainsFunc(valid, func(v healFile) bool { return v.op == "import" }) {
		return nil
	}
	layers, err := readEntries(root, d)
	if err != nil {
		return err
	}
	var without string
	for i := range valid {
		v := &valid[i]
		below := layers[v.key]
		if v.op != "import" || (below.Builtin == nil && len(below.File) == 0) {
			continue
		}
		if without == "" {
			without, err = copyCategory(root, d.Dir)
			if err != nil {
				return err
			}
			defer os.RemoveAll(without)
		}
		path := filepath.Join(without, d.Dir, v.path)
		if err := os.Remove(path); err != nil {
			return err
		}
		withYAML := effectiveYAML(root, d, v.key)
		withoutYAML := effectiveYAML(without, d, v.key)
		withValue, withErr := YAMLValue(withYAML)
		withoutValue, withoutErr := YAMLValue(withoutYAML)
		if len(withYAML) != 0 && len(withoutYAML) != 0 && withErr == nil && withoutErr == nil && reflect.DeepEqual(withValue, withoutValue) {
			// Keep both roots in sync before considering the next candidate.
			if err := os.Remove(filepath.Join(root, d.Dir, v.path)); err != nil {
				return err
			}
			v.unchanged = true
			continue
		}
		if err := writeUI(path, v.data, uiFileMode); err != nil {
			return err
		}
	}
	return nil
}
