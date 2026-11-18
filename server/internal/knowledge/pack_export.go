package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

type packExportRequest struct {
	Types      []string `json:"types"`
	PathPrefix string   `json:"path_prefix"`
	Repos      []string `json:"repos"`
	Vectors    bool     `json:"vectors"`
	Passphrase string   `json:"passphrase"`
}

type packExport struct {
	dir      string
	manifest packManifest
}

func (p *packExport) close() { _ = os.RemoveAll(p.dir) }

func (p *packExport) write(w io.Writer) error {
	return writePack(w, p.manifest, func(name string) (io.ReadCloser, error) {
		return os.Open(filepath.Join(p.dir, name))
	})
}

func (m *Module) installationOrigin(ctx context.Context) (string, error) {
	id, err := randomPackID()
	if err != nil {
		return "", err
	}
	var origin string
	err = m.store.pool.QueryRow(ctx, `INSERT INTO knowledge_origin (id) VALUES ($1)
		ON CONFLICT (singleton) DO UPDATE SET id = knowledge_origin.id RETURNING id`, id).Scan(&origin)
	return origin, err
}

// stageExport reads one database snapshot and hashes each generated file before any response bytes.
func (m *Module) stageExport(ctx context.Context, req packExportRequest) (_ *packExport, resultErr error) {
	for i, value := range req.Types {
		kind, err := parseDocType(value)
		if err != nil {
			return nil, err
		}
		if kind == "case" {
			return nil, userErrorCode("knowledge.invalid_type", "知识库包不能导出历史案例")
		}
		req.Types[i] = kind
	}
	if len(req.Repos) > maxRepos || hasControl(req.PathPrefix) {
		return nil, packInvalid()
	}
	if req.Types == nil {
		req.Types = []string{}
	}
	if req.Repos == nil {
		req.Repos = []string{}
	}
	if m.dataDir == "" {
		return nil, userErrorCode("knowledge.pack_storage", "知识库包存储目录不可用")
	}
	origin, err := m.installationOrigin(ctx)
	if err != nil {
		return nil, err
	}
	id, err := randomPackID()
	if err != nil {
		return nil, err
	}
	root := filepath.Join(m.dataDir, "kb-export")
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(root, "pack-*")
	if err != nil {
		return nil, err
	}
	p := &packExport{dir: dir, manifest: packManifest{Format: 1, PackID: id, Origin: origin,
		ExportedAt: m.now().UTC(), PicusVersion: m.version, ChunkerVersion: chunkerVersion,
		RepoChunkerVersion: repoChunkerVersion, InputVersion: inputVersion}}
	defer func() {
		if resultErr != nil {
			p.close()
		}
	}()
	tx, err := m.store.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var importingRepo string
	switch err := tx.QueryRow(ctx, `SELECT name FROM knowledge_repos
		WHERE name = ANY($1::text[]) AND offline AND error_code = 'importing' ORDER BY name LIMIT 1`, req.Repos).Scan(&importingRepo); err {
	case nil:
		return nil, userErrorCode("knowledge.repo_importing", "离线仓库「%s」导入未完成，不能导出", importingRepo)
	case pgx.ErrNoRows:
	default:
		return nil, err
	}
	stage := func(name string, write func(io.Writer) (int64, error)) error {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		hash := sha256.New()
		count, writeErr := write(io.MultiWriter(f, hash))
		info, statErr := f.Stat()
		closeErr := f.Close()
		if writeErr != nil {
			return writeErr
		}
		if statErr != nil {
			return statErr
		}
		if closeErr != nil {
			return closeErr
		}
		p.manifest.Files = append(p.manifest.Files, packFile{Name: name, SHA256: hex.EncodeToString(hash.Sum(nil)), Bytes: info.Size(), Count: count})
		return nil
	}
	jsonRows := func(name, query string, args []any, scan func(pgx.Rows) (any, error)) error {
		return stage(name, func(w io.Writer) (int64, error) {
			rows, err := tx.Query(ctx, query, args...)
			if err != nil {
				return 0, err
			}
			defer rows.Close()
			encoder := json.NewEncoder(w)
			var count int64
			for rows.Next() {
				if err := ctx.Err(); err != nil {
					return count, err
				}
				value, err := scan(rows)
				if err != nil {
					return count, err
				}
				if err := encoder.Encode(value); err != nil {
					return count, err
				}
				count++
			}
			return count, rows.Err()
		})
	}
	filter := `d.repo_id IS NULL AND d.incident_id IS NULL AND d.doc_type <> 'case'
		AND (cardinality($1::text[]) = 0 OR d.doc_type = ANY($1::text[])) AND starts_with(d.path, $2)`
	args := []any{req.Types, req.PathPrefix}
	keys := `(SELECT coalesce(array_agg(encode(c.embed_key, 'hex') ORDER BY c.ordinal), '{}'::text[])
		FROM knowledge_chunks c WHERE c.document_id = d.id AND c.embed_key IS NOT NULL)`
	if err := jsonRows("documents.jsonl", `SELECT d.path, d.title, d.doc_type, d.format, d.owner, d.source,
		d.service, d.environment, to_char(d.verified_at, 'YYYY-MM-DD'), d.updated_at, d.sha256, d.original, `+keys+`
		FROM knowledge_documents d WHERE `+filter+` ORDER BY d.id`, args, func(rows pgx.Rows) (any, error) {
		var d packDocument
		err := rows.Scan(&d.Path, &d.Title, &d.Type, &d.Format, &d.Owner, &d.Source, &d.Service, &d.Environment,
			&d.VerifiedAt, &d.UpdatedAt, &d.SHA256, &d.Original, &d.EmbedKeys)
		return d, err
	}); err != nil {
		return nil, err
	}
	if err := jsonRows("links.jsonl", `SELECT d.path, l.ordinal, l.section, l.label, l.target, l.target_path, l.target_anchor, l.external
		FROM knowledge_links l JOIN knowledge_documents d ON d.id = l.document_id WHERE `+filter+` ORDER BY d.id, l.ordinal`, args,
		func(rows pgx.Rows) (any, error) {
			var l packLink
			err := rows.Scan(&l.Path, &l.Ordinal, &l.Section, &l.Label, &l.Target, &l.TargetPath, &l.TargetAnchor, &l.External)
			return l, err
		}); err != nil {
		return nil, err
	}
	rules := map[string]repoRules{}
	// Export the version held by the index, even if a different tag is waiting to be synced.
	if err := jsonRows("repos.jsonl", `SELECT name, url, branch, indexed_version, last_commit, include_paths, exclude_paths, extensions, notes_paths, vector_enabled
		FROM knowledge_repos WHERE name = ANY($1::text[]) ORDER BY name`, []any{req.Repos}, func(rows pgx.Rows) (any, error) {
		var r packRepo
		var notes []string
		var vectorEnabled bool
		if err := rows.Scan(&r.Name, &r.URL, &r.Branch, &r.Version, &r.IndexedCommit,
			&r.IncludePaths, &r.ExcludePaths, &r.Extensions, &notes, &vectorEnabled); err != nil {
			return nil, err
		}
		r.VectorEnabled = &vectorEnabled
		u, err := url.Parse(r.URL)
		if err != nil {
			return nil, err
		}
		u.User = nil
		r.URL = u.String()
		rules[r.Name] = newRepoRules(Repo{Version: r.Version, NotesPaths: notes})
		return r, nil
	}); err != nil {
		return nil, err
	}
	if err := jsonRows("repo_files.jsonl", `SELECT r.name, d.repo_path, d.repo_blob, d.body, `+keys+`
		FROM knowledge_documents d JOIN knowledge_repos r ON r.id = d.repo_id WHERE r.name = ANY($1::text[])
		ORDER BY r.name, d.repo_path COLLATE "C"`, []any{req.Repos}, func(rows pgx.Rows) (any, error) {
		var f packRepoFile
		err := rows.Scan(&f.Repo, &f.Path, &f.Blob, &f.Content, &f.EmbedKeys)
		f.Notes = rules[f.Repo].notes(f.Path)
		return f, err
	}); err != nil {
		return nil, err
	}
	if req.Vectors {
		sp, err := scanSpace(tx.QueryRow(ctx, `SELECT `+spaceColumns+` FROM knowledge_embedding_spaces WHERE state = 'active'`))
		if err != nil && err != pgx.ErrNoRows {
			return nil, err
		}
		if err == nil {
			if err := stage("space.json", func(w io.Writer) (int64, error) {
				return 1, json.NewEncoder(w).Encode(packSpace{Model: sp.Model, Dimensions: sp.Dimensions,
					RequestDimensions: sp.RequestDimensions, MaxInputTokens: sp.MaxInputTokens, QueryPrefix: sp.QueryPrefix,
					DocumentPrefix: sp.DocumentPrefix, InputVersion: sp.InputVersion, Fingerprint: sp.Fingerprint})
			}); err != nil {
				return nil, err
			}
			if err := stage("embeddings.bin", func(w io.Writer) (int64, error) {
				rows, err := tx.Query(ctx, `SELECT e.embed_key, e.embedding FROM knowledge_embeddings e
					WHERE e.space_id = $4 AND EXISTS (SELECT 1 FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
					WHERE c.embed_key = e.embed_key AND ((`+filter+`) OR d.repo_id IN
						(SELECT id FROM knowledge_repos WHERE name = ANY($3::text[])))) ORDER BY e.embed_key`, req.Types, req.PathPrefix, req.Repos, sp.ID)
				if err != nil {
					return 0, err
				}
				defer rows.Close()
				var count int64
				for rows.Next() {
					var key []byte
					var vector []float32
					if err := rows.Scan(&key, &vector); err != nil {
						return count, err
					}
					if len(key) != sha256.Size || len(vector) != sp.Dimensions || !finiteVector(vector) {
						return count, fmt.Errorf("invalid stored knowledge vector")
					}
					if _, err := w.Write(key); err != nil {
						return count, err
					}
					if err := binary.Write(w, binary.LittleEndian, vector); err != nil {
						return count, err
					}
					count++
				}
				return count, rows.Err()
			}); err != nil {
				return nil, err
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	if req.Passphrase != "" {
		if p.manifest.Signature, err = signManifest(p.manifest, req.Passphrase); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (m *Module) auditExport(ctx context.Context, actor string, p *packExport) error {
	counts := map[string]any{"pack_id": p.manifest.PackID, "origin": p.manifest.Origin,
		"vectors": len(p.manifest.Files) == 6, "signature": p.manifest.Signature != ""}
	for _, f := range p.manifest.Files {
		counts[strings.TrimSuffix(strings.TrimSuffix(f.Name, ".jsonl"), ".bin")] = f.Count
	}
	return auth.AuditDetailIn(ctx, m.store.pool, actor, "knowledge.export", p.manifest.PackID, counts)
}
