package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/jackc/pgx/v5"
)

// Building a source's graph at the commit its code is read at (the version in use, else the
// branch), during the sync and from the same fetched snapshot. The sync is the only writer of
// code_* (one sync at a time, repoLoop), so building needs no lock beyond its transactions:
//
//  1. for each file the rules take (rules.match or rules.notes, not historySecrets, validRepoPath),
//     in tree order, up to graphFilesMax: language by languageOf; a blob already parsed by this
//     parser version (code_parses) is not read; otherwise read (repoFileMax), not text → binary,
//     no parser → no_parser, parseFacts, and the facts saved (saveParse: one transaction per
//     parse; a concurrent identical parse is impossible, but ON CONFLICT DO NOTHING keeps it safe
//     to redo after a crash);
//  2. publishGraph: in one transaction, the snapshot row, its file list (COPY),
//     knowledge_repos.graph_commit, and every other snapshot of the source deleted (a rebuild of
//     the same commit, by a new parser version, replaces its row and files in place);
//  3. collectParses: parses no snapshot lists any more are deleted.
//
// Until step 2 commits, questions see the previous graph; after it, the new one only.

const graphFilesMax = 20000

// graphStats is what one build read; it is code_snapshots.stats.
type graphStats struct {
	Files    int `json:"files"`  // listed
	Parsed   int `json:"parsed"` // with facts
	Reused   int `json:"reused"` // of which already parsed before
	Failed   int `json:"failed"`
	Large    int `json:"large"`
	Binary   int `json:"binary"`
	LongLine int `json:"long_lines"`
	NoParser int `json:"no_parser"`
	Symbols  int `json:"symbols"`
	Calls    int `json:"calls"`
	Imports  int `json:"imports"`
	// Languages: per language, files and what the graph has for it (see graphCoverage).
	Languages map[string]graphLangStats `json:"languages"`
	// Truncated: more files than graphFilesMax; the first ones in tree order were listed.
	Truncated bool `json:"truncated"`
}

type graphLangStats struct {
	Files   int `json:"files"`
	Parsed  int `json:"parsed"`
	Symbols int `json:"symbols"`
	Calls   int `json:"calls"`
	Imports int `json:"imports"`
}

// snapshotFacts are the commit-wide facts resolution needs: the Go modules (directory → module path,
// from each go.mod the exclude rules allow).
type snapshotFacts struct {
	GoModules map[string]string `json:"go_modules,omitempty"`
}

// graphFile is one listed file.
type graphFile struct {
	Path, Blob, Lang, Status string
	Size                     int64
	ParseID                  *int64
}

// buildGraph builds and publishes the graph of snap for row. ref is the full ref snap was read
// from. It returns the stats published.
func (m *Module) buildGraph(ctx context.Context, row repoRow, ref string, snap *repoSnapshot, rules repoRules) (graphStats, error) {
	stats := graphStats{Languages: make(map[string]graphLangStats)}
	facts := snapshotFacts{GoModules: make(map[string]string)}
	var files []graphFile
	blobs := make(map[string]map[string]bool)
	parseLang := func(file graphFile) string {
		if strings.EqualFold(path.Ext(file.Path), ".tsx") {
			return "tsx"
		}
		return file.Lang
	}
	err := snap.walk(func(filePath, blob string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !validRepoPath(filePath) || matchesAny(historySecrets, filePath) {
			return nil
		}
		if path.Base(filePath) == "go.mod" && !matchesAny(rules.exclude, filePath) {
			data, _, err := snap.read(blob, repoFileMax)
			if err != nil {
				return err
			}
			for line := range strings.SplitSeq(string(data), "\n") {
				fields := strings.Fields(line)
				if len(fields) >= 2 && fields[0] == "module" {
					module := fields[1]
					if unquoted, err := strconv.Unquote(module); err == nil {
						module = unquoted
					}
					dir := path.Dir(filePath)
					if dir == "." {
						dir = ""
					}
					facts.GoModules[dir] = module
					break
				}
			}
		}
		if !rules.match(filePath) && !rules.notes(filePath) {
			return nil
		}
		if len(files) == graphFilesMax {
			stats.Truncated = true
			return nil
		}
		size, err := snap.repo.Storer.EncodedObjectSize(plumbing.NewHash(blob))
		if err != nil {
			return err
		}
		file := graphFile{Path: filePath, Blob: blob, Lang: languageOf(filePath), Size: size}
		files = append(files, file)
		if graphLangs[file.Lang] && size <= repoFileMax {
			lang := parseLang(file)
			if blobs[lang] == nil {
				blobs[lang] = make(map[string]bool)
			}
			blobs[lang][blob] = true
		}
		return nil
	})
	if err != nil {
		return stats, err
	}
	cache := make(map[[2]string]int64)
	counts := make(map[int64]struct {
		status string
		graphLangStats
	})
	for lang, group := range blobs {
		var ids []string
		for blob := range group {
			ids = append(ids, blob)
		}
		for batch := range slices.Chunk(ids, 1000) {
			found, err := m.store.parsedBlobs(ctx, lang, batch)
			if err != nil {
				return stats, err
			}
			var parseIDs []int64
			for blob, id := range found {
				cache[[2]string{lang, blob}] = id
				parseIDs = append(parseIDs, id)
			}
			if len(parseIDs) == 0 {
				continue
			}
			rows, err := m.store.pool.Query(ctx, `SELECT p.id, p.status,
				(SELECT count(*) FROM code_parse_symbols WHERE parse_id = p.id),
				(SELECT count(*) FROM code_parse_calls WHERE parse_id = p.id),
				(SELECT count(*) FROM code_parse_imports WHERE parse_id = p.id)
				FROM code_parses p WHERE p.id = ANY($1)`, parseIDs)
			if err != nil {
				return stats, err
			}
			var id int64
			var count struct {
				status string
				graphLangStats
			}
			_, err = pgx.ForEachRow(rows, []any{&id, &count.status, &count.Symbols, &count.Calls, &count.Imports}, func() error {
				counts[id] = count
				return nil
			})
			if err != nil {
				return stats, err
			}
		}
	}
	for i := range files {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		file := &files[i]
		lang := stats.Languages[file.Lang]
		lang.Files++
		stats.Files++
		key := [2]string{parseLang(*file), file.Blob}
		id, reused := cache[key]
		switch {
		case file.Size > repoFileMax:
			file.Status = "large"
		case reused:
			file.ParseID = &id
		default:
			data, _, err := snap.read(file.Blob, repoFileMax)
			if err != nil {
				return stats, err
			}
			content, isText := repoText(data)
			if !isText {
				file.Status = "binary"
			} else if !graphLangs[file.Lang] {
				file.Status = "no_parser"
			} else {
				parsed, err := m.parseFacts(ctx, file.Path, content)
				switch {
				case ctx.Err() != nil:
					return stats, ctx.Err()
				case errors.Is(err, errLongLines):
					file.Status = "long_lines"
				case errors.Is(err, errNoParser):
					file.Status = "no_parser"
				case err != nil && !errors.Is(err, errGraphSyntax):
					file.Status = "failed"
				default:
					count := counts[id]
					count.status = "ok"
					if err != nil {
						count.status = "failed"
					}
					id, err = m.store.saveParse(ctx, file.Blob, key[0], count.status, parsed)
					if err != nil {
						return stats, err
					}
					count.Symbols, count.Calls, count.Imports = len(parsed.Symbols), len(parsed.Calls), len(parsed.Imports)
					counts[id], cache[key], file.ParseID = count, id, &id
				}
			}
		}
		if file.ParseID != nil {
			count := counts[id]
			file.Status = "failed"
			if count.status == "ok" {
				file.Status = "parsed"
				lang.Parsed++
				lang.Symbols += count.Symbols
				lang.Calls += count.Calls
				lang.Imports += count.Imports
				stats.Parsed++
				stats.Symbols += count.Symbols
				stats.Calls += count.Calls
				stats.Imports += count.Imports
				if reused {
					stats.Reused++
				}
			}
		}
		switch file.Status {
		case "large":
			stats.Large++
		case "binary":
			stats.Binary++
		case "no_parser":
			stats.NoParser++
		case "long_lines":
			stats.LongLine++
		case "failed":
			stats.Failed++
		}
		stats.Languages[file.Lang] = lang
	}
	if err := m.store.publishGraph(ctx, row.ID, row.UpdatedAt, snap.commit, ref, files, facts, stats); err != nil {
		return stats, err
	}
	if err := m.store.collectParses(ctx); err != nil {
		m.log.Warn("collect unused code parses", "error", err)
	}
	return stats, nil
}

// parsedBlobs returns, of the blobs given, those already parsed by graphParserVersion with lang:
// blob → parse id.
func (s *store) parsedBlobs(ctx context.Context, lang string, blobs []string) (map[string]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT blob, id FROM code_parses
		WHERE lang = $1 AND parser_version = $2 AND blob = ANY($3)`, lang, graphParserVersion, blobs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64)
	var blob string
	var id int64
	_, err = pgx.ForEachRow(rows, []any{&blob, &id}, func() error {
		out[blob] = id
		return nil
	})
	return out, err
}

// saveParse stores one parse with its facts and returns its id (the existing one on conflict).
// status "failed" stores the row alone.
func (s *store) saveParse(ctx context.Context, blob, lang, status string, facts codeFacts) (int64, error) {
	var id int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO code_parses (blob, lang, parser_version, status, package)
			VALUES ($1, $2, $3, $4, $5) ON CONFLICT (blob, lang, parser_version) DO NOTHING RETURNING id`,
			blob, lang, graphParserVersion, status, facts.Package).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return tx.QueryRow(ctx, `SELECT id FROM code_parses
				WHERE blob = $1 AND lang = $2 AND parser_version = $3`, blob, lang, graphParserVersion).Scan(&id)
		}
		if err != nil || status == "failed" {
			return err
		}
		symbols := pgx.CopyFromSlice(len(facts.Symbols), func(i int) ([]any, error) {
			symbol := facts.Symbols[i]
			var parent any
			if symbol.Parent >= 0 {
				parent = symbol.Parent
			}
			return []any{id, symbol.Ord, parent, symbol.Name, symbol.Kind, symbol.Container, symbol.StartLine, symbol.EndLine}, nil
		})
		imports := pgx.CopyFromSlice(len(facts.Imports), func(i int) ([]any, error) {
			imp := facts.Imports[i]
			if imp.Names == nil {
				imp.Names = []string{}
			}
			return []any{id, i, imp.Spec, imp.Alias, imp.Names, imp.Line}, nil
		})
		calls := pgx.CopyFromSlice(len(facts.Calls), func(i int) ([]any, error) {
			call := facts.Calls[i]
			var caller any
			if call.Caller >= 0 {
				caller = call.Caller
			}
			return []any{id, call.Line, call.Col, caller, call.Name, call.Qualifier}, nil
		})
		names := pgx.CopyFromSlice(len(facts.Names), func(i int) ([]any, error) {
			name := facts.Names[i]
			return []any{id, name.Name, name.Lines}, nil
		})
		for _, copy := range []struct {
			table string
			cols  []string
			rows  pgx.CopyFromSource
		}{
			{"code_parse_symbols", []string{"parse_id", "ord", "parent_ord", "name", "kind", "container", "start_line", "end_line"}, symbols},
			{"code_parse_imports", []string{"parse_id", "ord", "spec", "alias", "names", "line"}, imports},
			{"code_parse_calls", []string{"parse_id", "line", "col", "caller_ord", "name", "qualifier"}, calls},
			{"code_parse_names", []string{"parse_id", "name", "lines"}, names},
		} {
			if _, err := tx.CopyFrom(ctx, pgx.Identifier{copy.table}, copy.cols, copy.rows); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

var errGraphStale = errors.New("repository configuration changed during graph build")

// publishGraph publishes the snapshot and all its files together.
func (s *store) publishGraph(ctx context.Context, repoID int64, configAt time.Time, commit, ref string, files []graphFile, facts snapshotFacts, stats graphStats) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Lock the repository before its snapshots, as updateRepo does.
		tag, err := tx.Exec(ctx, `UPDATE knowledge_repos SET graph_commit = $2 WHERE id = $1 AND updated_at = $3`, repoID, commit, configAt)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errGraphStale
		}
		if _, err := tx.Exec(ctx, `INSERT INTO code_snapshots (repo_id, commit, ref, parser_version, facts, stats)
			VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (repo_id, commit) DO UPDATE
			SET ref = excluded.ref, parser_version = excluded.parser_version, facts = excluded.facts,
				stats = excluded.stats, published_at = now()`, repoID, commit, ref, graphParserVersion, facts, stats); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM code_files WHERE repo_id = $1 AND commit = $2`, repoID, commit); err != nil {
			return err
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"code_files"}, []string{"repo_id", "commit", "path", "blob", "lang", "size", "parse_id", "status"},
			pgx.CopyFromSlice(len(files), func(i int) ([]any, error) {
				f := files[i]
				return []any{repoID, commit, f.Path, f.Blob, f.Lang, f.Size, f.ParseID, f.Status}, nil
			})); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM code_snapshots WHERE repo_id = $1 AND commit <> $2`, repoID, commit)
		return err
	})
}

// collectParses deletes parses no file lists.
func (s *store) collectParses(ctx context.Context) error {
	for {
		tag, err := s.pool.Exec(ctx, `DELETE FROM code_parses WHERE id IN (
			SELECT p.id FROM code_parses p
			WHERE NOT EXISTS (SELECT 1 FROM code_files f WHERE f.parse_id = p.id)
			ORDER BY p.id LIMIT 10000)`)
		if err != nil || tag.RowsAffected() < 10000 {
			return err
		}
	}
}

// graphSnapshot is a published snapshot as questions use it.
type graphSnapshot struct {
	RepoID        int64
	Commit        string
	Ref           string
	ParserVersion int
	Facts         snapshotFacts
	Stats         graphStats
	Published     string // RFC 3339
	sourceError   string
	source        func(path string, line int) (text, code string)
}

// publishedSnapshot returns the source's published snapshot; ok false when it has none.
func (s *store) publishedSnapshot(ctx context.Context, repoID int64) (snap graphSnapshot, ok bool, err error) {
	var published time.Time
	var facts, stats []byte
	err = s.pool.QueryRow(ctx, `SELECT g.repo_id, g.commit, g.ref, g.parser_version, g.facts, g.stats, g.published_at
		FROM knowledge_repos r JOIN code_snapshots g ON g.repo_id = r.id AND g.commit = r.graph_commit
		WHERE r.id = $1`, repoID).Scan(&snap.RepoID, &snap.Commit, &snap.Ref, &snap.ParserVersion, &facts, &stats, &published)
	if errors.Is(err, pgx.ErrNoRows) {
		return graphSnapshot{}, false, nil
	}
	if err == nil {
		err = json.Unmarshal(facts, &snap.Facts)
	}
	if err == nil {
		err = json.Unmarshal(stats, &snap.Stats)
	}
	snap.Published = published.UTC().Format(time.RFC3339Nano)
	return snap, err == nil, err
}
