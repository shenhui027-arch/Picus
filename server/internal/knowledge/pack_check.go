package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/llm"
)

type packDocumentPlan struct {
	New           int      `json:"new"`
	Update        int      `json:"update"`
	Same          int      `json:"same"`
	Conflict      int      `json:"conflict"`
	ConflictPaths []string `json:"conflict_paths"`
}

type packMirrorPlan struct {
	Count int      `json:"count"`
	Paths []string `json:"paths"`
}

type packVectorPlan struct {
	Decision       string  `json:"decision"`
	Reason         string  `json:"reason"`
	MinCosine      float64 `json:"min_cosine"`
	AdoptableRatio float64 `json:"adoptable_ratio"`
}

type packPlan struct {
	Documents packDocumentPlan `json:"documents"`
	Mirror    packMirrorPlan   `json:"mirror"`
	Vectors   packVectorPlan   `json:"vectors"`
}

// These fields are persisted with the plan, but are not part of the API projection.
type checkedPackPlan struct {
	packPlan
	ManifestHash string   `json:"manifest_sha256"`
	MirrorPaths  []string `json:"mirror_paths"`
}

type packPathState struct {
	id       int64
	origin   string
	imported bool
	doc      packDocument
}

func packPath(ctx context.Context, db knowledgeDB, filePath string) (packPathState, error) {
	var p packPathState
	err := db.QueryRow(ctx, `SELECT id, sha256, imported_from, repo_id IS NULL AND incident_id IS NULL AND doc_type <> 'case',
		doc_type, service, environment, owner, source, to_char(verified_at, 'YYYY-MM-DD')
		FROM knowledge_documents WHERE path = $1`, filePath).Scan(&p.id, &p.doc.SHA256, &p.origin, &p.imported,
		&p.doc.Type, &p.doc.Service, &p.doc.Environment, &p.doc.Owner, &p.doc.Source, &p.doc.VerifiedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	return p, err
}

func packPathDecision(p packPathState, origin string, d packDocument) string {
	old := p.doc
	switch {
	case p.id == 0:
		return "new"
	case !p.imported || p.origin != origin:
		return "conflict"
	case old.SHA256 == d.SHA256 && old.Type == d.Type && old.Service == d.Service &&
		old.Environment == d.Environment && old.Owner == d.Owner && old.Source == d.Source &&
		(old.VerifiedAt == d.VerifiedAt || old.VerifiedAt != nil && d.VerifiedAt != nil && *old.VerifiedAt == *d.VerifiedAt):
		return "same"
	default:
		return "update"
	}
}

func (m *Module) validatePackDocument(d packDocument) error {
	filePath, problem, _ := documentPath(d.Path)
	format, err := formatOf(d.Path)
	if problem != "" || filePath != d.Path || err != nil || format != d.Format || d.Type == "case" ||
		d.UpdatedAt.IsZero() || strings.IndexByte(d.Title, 0) >= 0 || utf8.RuneCountInString(d.Title) > maxTitleRunes ||
		!packHex(d.SHA256, sha256.Size) || len(d.Original) == 0 || len(d.Original) > maxFileBytes {
		return packInvalid()
	}
	if kind, err := parseDocType(d.Type); err != nil || kind != d.Type {
		return packInvalid()
	}
	for _, value := range []string{d.Owner, d.Source, d.Service, d.Environment} {
		if text, ok := attrText(value); !ok || text != value {
			return packInvalid()
		}
	}
	if d.VerifiedAt != nil {
		if _, ok := m.attrVerified(*d.VerifiedAt); !ok {
			return packInvalid()
		}
	}
	sum := sha256.Sum256(d.Original)
	if hex.EncodeToString(sum[:]) != d.SHA256 {
		return packInvalid()
	}
	return nil
}

// checkPack reads without changing content. The mirror list is a snapshot, never recomputed at start.
func (m *Module) checkPack(ctx context.Context, input io.Reader, trust packTrust) (checkedPackPlan, packRead, error) {
	plan := checkedPackPlan{packPlan: packPlan{Documents: packDocumentPlan{ConflictPaths: []string{}},
		Mirror: packMirrorPlan{Paths: []string{}}}, MirrorPaths: []string{}}
	paths := map[string]bool{}
	// The manifest is read before visitors run; the origin is supplied by the reader below.
	var docs []packDocument
	read, err := readPack(&packContextReader{ctx: ctx, r: input}, trust, packVisitor{
		document: func(d packDocument) error {
			if err := m.validatePackDocument(d); err != nil {
				return err
			}
			paths[d.Path] = true
			d.Original, d.EmbedKeys = nil, nil
			docs = append(docs, d)
			return ctx.Err()
		},
	})
	if err != nil {
		return plan, read, err
	}
	for _, d := range docs {
		p, err := packPath(ctx, m.store.pool, d.Path)
		if err != nil {
			return plan, read, err
		}
		switch packPathDecision(p, read.manifest.Origin, d) {
		case "new":
			plan.Documents.New++
		case "update":
			plan.Documents.Update++
		case "same":
			plan.Documents.Same++
		case "conflict":
			plan.Documents.Conflict++
			if len(plan.Documents.ConflictPaths) < 20 {
				plan.Documents.ConflictPaths = append(plan.Documents.ConflictPaths, d.Path)
			}
		}
	}
	rows, err := m.store.pool.Query(ctx, `SELECT path FROM knowledge_documents
		WHERE imported_from = $1 AND repo_id IS NULL AND incident_id IS NULL AND doc_type <> 'case' ORDER BY path COLLATE "C"`, read.manifest.Origin)
	if err != nil {
		return plan, read, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return plan, read, err
		}
		if !paths[p] {
			plan.MirrorPaths = append(plan.MirrorPaths, p)
		}
	}
	if err := rows.Err(); err != nil {
		return plan, read, err
	}
	rows.Close()
	plan.Mirror.Count = len(plan.MirrorPaths)
	plan.Mirror.Paths = slices.Clone(plan.MirrorPaths[:min(20, len(plan.MirrorPaths))])
	plan.ManifestHash = read.manifestHash
	plan.Vectors, _, err = packVectors(ctx, m.store.pool, read)
	return plan, read, err
}

func packVectors(ctx context.Context, db knowledgeDB, read packRead) (packVectorPlan, *embeddingSpace, error) {
	decision := packVectorPlan{Decision: "none"}
	if read.space == nil {
		return decision, nil, nil
	}
	decision.Decision, decision.Reason = "discard", "no_model"
	sp, err := scanSpace(db.QueryRow(ctx, `SELECT `+spaceColumns+` FROM knowledge_embedding_spaces
		WHERE state IN ('active', 'building') ORDER BY (state = 'active') DESC, id DESC LIMIT 1`))
	if errors.Is(err, pgx.ErrNoRows) {
		return decision, nil, nil
	}
	if err != nil {
		return decision, nil, err
	}
	p := read.space
	if p.Model != sp.Model || p.Dimensions != sp.Dimensions ||
		p.RequestDimensions != sp.RequestDimensions || p.QueryPrefix != sp.QueryPrefix ||
		p.DocumentPrefix != sp.DocumentPrefix || p.InputVersion != sp.InputVersion {
		decision.Reason = "model_mismatch"
		return decision, nil, nil
	}
	decision.MinCosine = fingerprintMinCosine(sp, p.Fingerprint, p.Dimensions)
	if decision.MinCosine < llm.SameModelMinCosine || len(sp.Fingerprint) == 0 {
		decision.Reason = "fingerprint"
		return decision, nil, nil
	}
	decision.Decision, decision.Reason = "adopt", ""
	if read.manifest.ChunkerVersion != chunkerVersion || read.manifest.InputVersion != inputVersion {
		decision.Reason = "chunker_changed"
	} else if read.listedKeys > 0 {
		decision.AdoptableRatio = float64(read.vectors) / float64(read.listedKeys)
	}
	return decision, &sp, nil
}

type packContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *packContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
