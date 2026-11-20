package knowledge

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"picus/internal/textutil"
)

const (
	// maxDocumentLinks bounds what one document stores: a generated index page could otherwise put
	// tens of thousands of rows into every save.
	maxDocumentLinks  = 500
	maxLinkLabelRunes = 200
	// maxLinkTargetRunes bounds a target as written; a data: address can run to megabytes.
	maxLinkTargetRunes = 2000
	maxBacklinks       = 100
	// Neighbours come from the first neighbourSeeds hits and are at most maxNeighbours: they are a
	// hint for where to read next, not a second result list.
	neighbourSeeds = 5
	maxNeighbours  = 5
)

// parsedLink is a link as the parse worker finds it in Markdown: its text, its target as written
// and the section it is in (as chunk.section, -1 before the first heading).
type parsedLink struct {
	Label   string `json:"label"`
	Target  string `json:"target"`
	Section int    `json:"section"`
}

// markdownLinks returns the links of a Markdown body in document order, from goldmark's tree so
// that reference links come resolved and code spans, code blocks and images are not mistaken for
// links. A link whose target only names an anchor points into this document and is left out, as
// is a repeat of the same target in the same section.
func markdownLinks(body string) []parsedLink {
	src := []byte(body)
	doc := markdown.Parser().Parse(text.NewReader(src))
	// Headings are numbered in document order, nested ones included, exactly as markdownChunks
	// numbers them, so a link's section is the section of the chunk it is in.
	index := map[ast.Node]int{}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if _, ok := n.(*ast.Heading); ok && entering {
			index[n] = len(index)
		}
		return ast.WalkContinue, nil
	})
	type key struct {
		section int
		target  string
	}
	seen := map[key]bool{}
	var links []parsedLink
	section := -1
	for n := doc.FirstChild(); n != nil && len(links) < maxDocumentLinks; n = n.NextSibling() {
		// Only top-level headings start a section, as in markdownChunks.
		if _, ok := n.(*ast.Heading); ok {
			section = index[n]
		}
		_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
			node, ok := c.(*ast.Link)
			if !entering || !ok {
				return ast.WalkContinue, nil
			}
			if len(links) >= maxDocumentLinks {
				return ast.WalkStop, nil
			}
			target := strings.TrimSpace(string(util.UnescapePunctuations(util.ResolveEntityNames(util.ResolveNumericReferences(node.Destination)))))
			if target == "" || strings.HasPrefix(target, "#") || seen[key{section, target}] {
				return ast.WalkSkipChildren, nil
			}
			seen[key{section, target}] = true
			label := textutil.CutRunes(strings.Join(strings.Fields(inlineText(node, src)), " "), maxLinkLabelRunes)
			links = append(links, parsedLink{Label: label, Target: target, Section: section})
			return ast.WalkSkipChildren, nil
		})
	}
	return links
}

// link is a parsed link with its target classified, ready to be stored.
type link struct {
	section                           int
	label, target, targetPath, anchor string
	external                          bool
}

// documentLinks classifies the links of the document at docPath, dropping those that point into
// the document itself.
func documentLinks(docPath string, parsed []parsedLink) []link {
	var out []link
	for _, p := range parsed {
		targetPath, anchor, external, ok := normalizeLinkTarget(docPath, p.Target)
		// A target longer than a path or an address can be is dropped: no document is stored at
		// such a path, and it would not fit the index on unresolved paths. So is one that is not
		// text.
		if !ok || utf8.RuneCountInString(targetPath) > maxPathRunes || utf8.RuneCountInString(p.Target) > maxLinkTargetRunes ||
			!utf8.ValidString(p.Target) || strings.ContainsFunc(p.Target, unicode.IsControl) {
			continue
		}
		anchor = textutil.CutRunes(anchor, maxLinkLabelRunes)
		out = append(out, link{section: p.Section, label: textutil.CutRunes(p.Label, maxLinkLabelRunes), target: p.Target,
			targetPath: targetPath, anchor: anchor, external: external})
		if len(out) == maxDocumentLinks {
			break
		}
	}
	return out
}

// linkScheme is a URI scheme (RFC 3986): a link that starts with one leaves the knowledge base.
var linkScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

// normalizeLinkTarget classifies a link target written in the document at docPath. An external
// target (with a scheme, or starting with "//") is only recorded. Any other target is a path in
// the knowledge base: the query is dropped, the anchor kept apart, percent-encoding decoded, and
// the path taken from the document's directory (or from the root when it starts with "/"); ".."
// beyond the root stops at the root, as a web server would. ok is false when the target names
// nothing but this document.
func normalizeLinkTarget(docPath, target string) (targetPath, anchor string, external, ok bool) {
	target = strings.TrimSpace(target)
	if linkScheme.MatchString(target) || strings.HasPrefix(target, "//") {
		return "", "", true, true
	}
	p := target
	if i := strings.IndexByte(p, '#'); i >= 0 {
		p, anchor = p[:i], unescapeLinkPart(p[i+1:])
	}
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	p = unescapeLinkPart(p)
	if p == "" {
		return "", "", false, false
	}
	base := path.Dir(docPath)
	if strings.HasPrefix(p, "/") {
		base = "/"
	}
	targetPath = strings.TrimPrefix(path.Join("/", base, p), "/")
	if targetPath == "" { // the root itself is no document
		return "", "", false, false
	}
	return targetPath, anchor, false, true
}

// unescapeLinkPart decodes percent-encoding. What does not decode to text stays as written and
// then simply matches no document: a malformed escape, and escapes that give bytes which are not
// UTF-8 (a file name in another encoding) or a control character. The database refuses both, and
// a refused link would roll back the save of its whole document.
func unescapeLinkPart(s string) string {
	decoded, err := url.PathUnescape(s)
	if err != nil || !utf8.ValidString(decoded) || strings.ContainsFunc(decoded, unicode.IsControl) {
		return s
	}
	return decoded
}

// linkFallback is the second path a target is tried at: without an extension, the Markdown file of
// that name, as links between Markdown pages are often written.
func linkFallback(targetPath string) string {
	if targetPath == "" || path.Ext(targetPath) != "" {
		return ""
	}
	return targetPath + ".md"
}

// replaceLinks stores the document's links in place of its old ones, resolving each target to the
// document stored at its path, and points the unresolved links of other documents that name this
// document's path at it. It runs in the transaction that saves the document.
func (s *store) replaceLinks(ctx context.Context, tx pgx.Tx, docID int64, docPath string, links []link) error {
	if _, err := tx.Exec(ctx, `DELETE FROM knowledge_links WHERE document_id = $1`, docID); err != nil {
		return fmt.Errorf("delete old links: %w", err)
	}
	if len(links) > 0 {
		n := len(links)
		ordinals, sections := make([]int32, n), make([]int32, n)
		labels, targets, paths, anchors, fallbacks := make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
		externals := make([]bool, n)
		for i, l := range links {
			ordinals[i], sections[i] = int32(i), int32(l.section)
			labels[i], targets[i], paths[i], anchors[i] = l.label, l.target, l.targetPath, l.anchor
			fallbacks[i], externals[i] = linkFallback(l.targetPath), l.external
		}
		// The exact path wins over the ".md" fallback.
		if _, err := tx.Exec(ctx, `
			INSERT INTO knowledge_links (document_id, ordinal, section, label, target, target_path, target_anchor, target_id, external)
			SELECT $1, u.ordinal, u.section, u.label, u.target, u.target_path, u.target_anchor,
			       CASE WHEN u.external THEN NULL ELSE coalesce(
			           (SELECT d.id FROM knowledge_documents d WHERE d.path = u.target_path),
			           (SELECT d.id FROM knowledge_documents d WHERE u.fallback <> '' AND d.path = u.fallback)) END,
			       u.external
			  FROM unnest($2::int[], $3::int[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::boolean[])
			    AS u(ordinal, section, label, target, target_path, target_anchor, fallback, external)`,
			docID, ordinals, sections, labels, targets, paths, anchors, fallbacks, externals); err != nil {
			return fmt.Errorf("insert links: %w", err)
		}
	}
	// A target written without its extension reaches "x.md" through the fallback, so a pending
	// "x" resolves to this document too.
	stem := ""
	if strings.HasSuffix(docPath, ".md") && path.Ext(strings.TrimSuffix(docPath, ".md")) == "" {
		stem = strings.TrimSuffix(docPath, ".md")
	}
	if _, err := tx.Exec(ctx, `
		UPDATE knowledge_links SET target_id = $1
		 WHERE target_id IS NULL AND NOT external AND (target_path = $2 OR ($3::text <> '' AND target_path = $3))`,
		docID, docPath, stem); err != nil {
		return fmt.Errorf("resolve pending links: %w", err)
	}
	return nil
}

// LinkedDocument names a document at the other end of a link.
type LinkedDocument struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Path  string `json:"path"`
}

// DocumentLink is one outgoing link of a document. Document is nil for an external or an
// unresolved link.
type DocumentLink struct {
	Label    string          `json:"label"`
	Target   string          `json:"target"`
	Anchor   string          `json:"anchor"`
	External bool            `json:"external"`
	Document *LinkedDocument `json:"document"`
}

// Backlink is the first link of another document that points at this one.
type Backlink struct {
	Document LinkedDocument `json:"document"`
	Section  int            `json:"section"`
	Heading  string         `json:"heading"`
	Label    string         `json:"label"`
}

// links returns a document's outgoing links in order and the documents linking to it, one entry
// per linking document, by title.
func (s *store) links(ctx context.Context, id int64) ([]DocumentLink, []Backlink, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT l.label, l.target, l.target_anchor, l.external, d.id, d.title, d.path
		  FROM knowledge_links l LEFT JOIN knowledge_documents d ON d.id = l.target_id
		 WHERE l.document_id = $1 ORDER BY l.ordinal`, id)
	if err != nil {
		return nil, nil, fmt.Errorf("load links: %w", err)
	}
	out := []DocumentLink{}
	for rows.Next() {
		var l DocumentLink
		var targetID *int64
		var title, targetPath *string
		if err := rows.Scan(&l.Label, &l.Target, &l.Anchor, &l.External, &targetID, &title, &targetPath); err != nil {
			rows.Close()
			return nil, nil, fmt.Errorf("scan link: %w", err)
		}
		if targetID != nil {
			l.Document = &LinkedDocument{ID: *targetID, Title: *title, Path: *targetPath}
		}
		out = append(out, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	// A document linking to itself is not its own backlink.
	rows, err = s.pool.Query(ctx, `
		SELECT d.id, d.title, d.path, b.section, b.label,
		       coalesce((SELECT c.heading FROM knowledge_chunks c
		                  WHERE c.document_id = b.document_id AND c.section = b.section AND b.section >= 0
		                  ORDER BY c.ordinal LIMIT 1), '')
		  FROM (SELECT DISTINCT ON (l.document_id) l.document_id, l.section, l.label
		          FROM knowledge_links l
		         WHERE l.target_id = $1 AND l.document_id <> $1
		         ORDER BY l.document_id, l.ordinal) b
		  JOIN knowledge_documents d ON d.id = b.document_id
		 ORDER BY d.title, d.id
		 LIMIT $2`, id, maxBacklinks)
	if err != nil {
		return nil, nil, fmt.Errorf("load backlinks: %w", err)
	}
	defer rows.Close()
	back := []Backlink{}
	for rows.Next() {
		var b Backlink
		if err := rows.Scan(&b.Document.ID, &b.Document.Title, &b.Document.Path, &b.Section, &b.Label, &b.Heading); err != nil {
			return nil, nil, fmt.Errorf("scan backlink: %w", err)
		}
		back = append(back, b)
	}
	return out, back, rows.Err()
}

// UnresolvedLink is a link into the knowledge base whose target no document has.
type UnresolvedLink struct {
	Document   LinkedDocument `json:"document"`
	Label      string         `json:"label"`
	Target     string         `json:"target"`
	TargetPath string         `json:"target_path"`
}

// unresolvedLinks returns one page of unresolved links, by the linking document's title.
func (s *store) unresolvedLinks(ctx context.Context, limit, offset int) ([]UnresolvedLink, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM knowledge_links WHERE target_id IS NULL AND NOT external`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count unresolved links: %w", err)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT d.id, d.title, d.path, l.label, l.target, l.target_path
		  FROM knowledge_links l JOIN knowledge_documents d ON d.id = l.document_id
		 WHERE l.target_id IS NULL AND NOT l.external
		 ORDER BY d.title, d.id, l.ordinal
		 LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list unresolved links: %w", err)
	}
	defer rows.Close()
	items := []UnresolvedLink{}
	for rows.Next() {
		var u UnresolvedLink
		if err := rows.Scan(&u.Document.ID, &u.Document.Title, &u.Document.Path, &u.Label, &u.Target, &u.TargetPath); err != nil {
			return nil, 0, fmt.Errorf("scan unresolved link: %w", err)
		}
		items = append(items, u)
	}
	return items, total, rows.Err()
}

// Neighbor is a document one link away from a search hit, offered beside the results.
type Neighbor struct {
	Document    Document       `json:"document"`
	ViaDocument LinkedDocument `json:"via_document"`
	Direction   string         `json:"direction"` // "out": the hit links to it; "in": it links to the hit
}

// neighbors returns the resolved documents that the seeds (hits, best first) link to or are
// linked from, leaving out those in exclude and those the search's filters would not return.
// They come by the rank of the hit that brought them, then by the link's ordinal, outgoing
// before incoming.
func (s *store) neighbors(ctx context.Context, seeds, exclude []int64, docType string, scope sourceScope) ([]Neighbor, error) {
	rows, err := s.pool.Query(ctx, `
		WITH seeds AS (
			SELECT s.id, s.rank FROM unnest($1::bigint[]) WITH ORDINALITY AS s(id, rank)
		), edges AS (
			SELECT s.rank, l.ordinal, l.target_id AS neighbor, s.id AS via, 'out' AS direction
			  FROM seeds s JOIN knowledge_links l ON l.document_id = s.id
			 WHERE l.target_id IS NOT NULL
			UNION ALL
			SELECT s.rank, l.ordinal, l.document_id, s.id, 'in'
			  FROM seeds s JOIN knowledge_links l ON l.target_id = s.id
		), picked AS (
			SELECT DISTINCT ON (e.neighbor) e.*
			  FROM edges e
			 WHERE e.neighbor <> ALL($2::bigint[])
			 ORDER BY e.neighbor, e.rank, e.ordinal, e.direction DESC
		)
		SELECT `+documentColumns+`, v.id, v.title, v.path, f.direction
		  FROM picked f
		  JOIN knowledge_documents d ON d.id = f.neighbor
		  JOIN knowledge_documents v ON v.id = f.via
		 WHERE `+scope.condition(3)+` AND ($8::text = '' OR d.doc_type = $8)
		 ORDER BY f.rank, f.ordinal, f.direction DESC, f.neighbor
		 LIMIT $9`, append(append([]any{seeds, exclude}, scope.args()...), docType, maxNeighbours)...)
	if err != nil {
		return nil, fmt.Errorf("load neighbours: %w", err)
	}
	defer rows.Close()
	out := []Neighbor{}
	for rows.Next() {
		var n Neighbor
		if err := rows.Scan(append(documentFields(&n.Document), &n.ViaDocument.ID, &n.ViaDocument.Title, &n.ViaDocument.Path, &n.Direction)...); err != nil {
			return nil, fmt.Errorf("scan neighbour: %w", err)
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
