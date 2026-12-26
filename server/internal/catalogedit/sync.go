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
	plan, err := s.planScan(ctx, tx, d)
	if err != nil {
		return 0, err
	}
	if err := plan.apply(ctx, tx, d.Dir); err != nil {
		return 0, err
	}
	count := len(plan.versions)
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

type fingerprint struct{ hash, content string }

// Capture changes before replacing UI files, but persist them only with the edit.
type scanPlan struct {
	base     map[string]fingerprint
	files    map[string][]byte
	versions []versionRow
}

func fingerprints(ctx context.Context, tx dbReader, dir string) (map[string]fingerprint, error) {
	saved := map[string]fingerprint{}
	rows, err := tx.Query(ctx, "SELECT path, sha256, content FROM catalog_files WHERE category=$1", dir)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		var fp fingerprint
		if err := rows.Scan(&path, &fp.hash, &fp.content); err != nil {
			return nil, err
		}
		saved[path] = fp
	}
	return saved, rows.Err()
}

func (s *Service) planScan(ctx context.Context, tx pgx.Tx, d catalog.Domain) (*scanPlan, error) {
	saved, err := fingerprints(ctx, tx, d.Dir)
	if err != nil {
		return nil, err
	}
	plan := &scanPlan{base: maps.Clone(saved), files: make(map[string][]byte)}
	files, err := catalog.SiteFiles(s.root, d.Dir)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(s.root, d.Dir, file.Path))
		if err != nil {
			return nil, err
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
		s.scanFile(plan, d, file, before, data)
	}
	for _, path := range slices.Sorted(maps.Keys(saved)) {
		layer := "file"
		if strings.HasPrefix(path, "ui/") {
			layer = "ui"
		}
		s.scanFile(plan, d, catalog.SiteFile{Path: path, Layer: layer}, []byte(saved[path].content), nil)
	}
	return plan, nil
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

func (s *Service) scanFile(plan *scanPlan, d catalog.Domain, file catalog.SiteFile, before, after []byte) {
	old, oldErr := snapshots(d, file, before)
	now, newErr := snapshots(d, file, after)
	if err := errors.Join(oldErr, newErr); err != nil {
		s.log.Warn("catalog file change could not be parsed", "category", d.Dir, "file", file.Path, "error", err)
		return
	}
	keys := make(map[string]entrySnapshot, len(old)+len(now))
	maps.Copy(keys, old)
	maps.Copy(keys, now)
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		a, b := old[key], now[key]
		// The file fingerprint is over the original bytes. Keep a version when that
		// fingerprint changed but masking may have hidden the changed field.
		maskedChange := a.yaml != nil && b.yaml != nil && b.redacted
		if reflect.DeepEqual(a.value, b.value) && !maskedChange {
			continue
		}
		plan.versions = append(plan.versions, versionRow{
			Category: d.Dir, Key: key, Op: "file_change",
			Source: "file", Layer: file.Layer, File: file.Path, Before: a.yaml, After: b.yaml,
		})
	}
	plan.files[file.Path] = after
}

func (p *scanPlan) apply(ctx context.Context, tx pgx.Tx, dir string) error {
	for _, row := range p.versions {
		latest, err := EntryVersion(ctx, tx, dir, row.Key)
		if err != nil {
			return err
		}
		row.Version = latest.Version + 1
		if err := recordVersion(ctx, tx, row); err != nil {
			return err
		}
	}
	for path, data := range p.files {
		if err := recordFile(ctx, tx, dir, path, data); err != nil {
			return err
		}
	}
	return nil
}

type healFile struct {
	id        int64
	key, path string
	op, from  string
	data      []byte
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
	for rows.Next() {
		var v healFile
		var after *string
		if err := rows.Scan(&v.id, &v.key, &v.op, &v.from, &after); err != nil {
			return 0, err
		}
		if after != nil && len(uiFiles(files, v.key)) == 0 {
			v.path, v.data = uiPath(v.key), yamlBytes(after)
			missing = append(missing, v)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	valid, err := s.validateHealing(d, missing)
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
		if err := writeUI(path, v.data, uiFileMode); err != nil {
			return 0, err
		}
		written = append(written, v)
		if v.from != v.path && strings.HasPrefix(v.from, "ui/") {
			if err := recordFile(ctx, tx, dir, v.from, nil); err != nil {
				return 0, err
			}
		}
		if err := recordFile(ctx, tx, dir, v.path, v.data); err != nil {
			return 0, err
		}
		if err := auth.AuditDetailIn(ctx, tx, "system", "catalog.self_heal", target(dir, v.key), map[string]any{"version_id": v.id}); err != nil {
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
		s.log.Warn("界面层文件缺失，已从版本库重建", "category", dir, "file", v.path)
	}
	return len(written), nil
}

func (s *Service) validateHealing(d catalog.Domain, missing []healFile) ([]healFile, error) {
	skip := func(v healFile, reason error) {
		s.log.Warn("目录条目校验失败，已跳过重建", "category", d.Dir, "file", v.path, "operation", v.op, "error", reason)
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
		if _, err := catalog.SiteDocs(d, v.path, "ui", v.data); err != nil {
			skip(v, err)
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
		return candidates, nil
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
				skip(v, reasons[i])
			}
			break
		}
		candidates = rejected
	}
	return valid, nil
}
