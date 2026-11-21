package knowledge

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestBigintOrNullSQL(t *testing.T) {
	e := newTestEnv(t)
	query := "SELECT " + bigintOrNullSQL("$1::text")
	for _, tt := range []struct {
		name  string
		input any
		want  int64
		valid bool
	}{
		{"null", nil, 0, false},
		{"zero", "0", 0, true},
		{"small", "5", 5, true},
		{"leading zeros", "0005", 5, true},
		{"max", "9223372036854775807", 9223372036854775807, true},
		{"max plus one", "9223372036854775808", 0, false},
		{"max with leading zeros", "00009223372036854775807", 9223372036854775807, true},
		{"20 digits", "99999999999999999999", 0, false},
		{"200 digits", strings.Repeat("9", 200), 0, false},
		{"long leading zeros", strings.Repeat("0", 200) + "5", 5, true},
		{"long zero", strings.Repeat("0", 200), 0, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var got pgtype.Int8
			if err := e.pool.QueryRow(t.Context(), query, tt.input).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got.Valid != tt.valid || got.Int64 != tt.want {
				t.Fatalf("bigintOrNullSQL(%v) = %+v, want value %d (valid: %t)", tt.input, got, tt.want, tt.valid)
			}
		})
	}
}

func TestHybridSearchExcludesOverflowingInvestigationCasePaths(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	const incidentID = 140015
	const keyword = "pg14caseoverflow"
	const overflow = "99999999999999999999"

	var reportID int64
	if err := e.pool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, reviewed_at, root_cause)
		VALUES ($1, 'manual', 'confirmed', now(), 'Connection pool exhausted') RETURNING id`, incidentID).Scan(&reportID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := e.pool.Exec(ctx, `DELETE FROM investigation_reports WHERE id = $1`, reportID); err != nil {
			t.Errorf("delete test report and feedback: %v", err)
		}
	})
	var feedbackID int64
	if err := e.pool.QueryRow(ctx, `INSERT INTO ai_feedback (user_id, report_id, useful, correction)
		SELECT id, $1, false, 'Check the upstream pool' FROM users WHERE username = 'operator' RETURNING id`, reportID).Scan(&feedbackID); err != nil {
		t.Fatal(err)
	}

	reportNumber := strconv.FormatInt(reportID, 10)
	confirmedPath := investigationPath(reportID, false)
	docs := []struct {
		path, source, overflowPath string
	}{
		{confirmedPath, SourceConfirmed, ""},
		{confirmedPathPrefix + "0" + reportNumber + ".md", SourceConfirmed, confirmedPathPrefix + overflow + ".md"},
		{feedbackPath(reportID, feedbackID), SourceRejected, feedbackPathPrefix + reportNumber + "-" + overflow + ".md"},
	}
	var documentIDs []int64
	t.Cleanup(func() {
		if _, err := e.pool.Exec(ctx, `DELETE FROM knowledge_documents WHERE id = ANY($1::bigint[])`, documentIDs); err != nil {
			t.Errorf("delete test documents and chunks: %v", err)
		}
	})
	vector := chunkVector(keyword, "", keyword, "")
	for _, doc := range docs {
		var id int64
		if err := e.pool.QueryRow(ctx, `WITH inserted AS (
			INSERT INTO knowledge_documents (title, doc_type, format, source, path, body, original,
			                                 size_bytes, sha256, updated_at, imported_by, incident_id)
			VALUES ($1, 'case', 'markdown', $2, $3, $1, convert_to($1, 'UTF8'), octet_length($1),
			        encode(sha256(convert_to($1, 'UTF8')), 'hex'), now(), 'operator', $4)
			RETURNING id
		)
		INSERT INTO knowledge_chunks (document_id, ordinal, content, tsv)
		SELECT id, 0, $1, $5::text::tsvector FROM inserted RETURNING document_id`, keyword, doc.source, doc.path, incidentID, vector).Scan(&id); err != nil {
			t.Fatal(err)
		}
		documentIDs = append(documentIDs, id)
	}

	params := q(keyword) + "&source=case&semantic=false"
	before, _ := e.search(params)
	if before.Total != len(docs) || len(before.Items) != len(docs) {
		t.Fatalf("before changing the paths: want all %d cases, got %+v", len(docs), before)
	}
	for i, doc := range docs {
		if doc.overflowPath == "" {
			continue
		}
		if _, err := e.pool.Exec(ctx, `UPDATE knowledge_documents SET path = $1 WHERE id = $2`, doc.overflowPath, documentIDs[i]); err != nil {
			t.Fatal(err)
		}
	}
	after, _ := e.search(params)
	if after.Total != 1 || len(after.Items) != 1 || after.Items[0].Document.Path != confirmedPath {
		t.Fatalf("after changing the paths: want only %q, got %+v", confirmedPath, after)
	}
}
