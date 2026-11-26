package pages

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The incident-postmortem page (报告体系重设计 §5.1 事件复盘报告、§7 两份报告一条生命线).
// The postmortem module gathers the facts into a PostmortemPage; this file turns them into the
// page's own sources and document, and splices in the frozen evidence of the investigation page.

const PostmortemTemplateKey = "incident-postmortem"

// Review states of a page people confirm (ResolvedHeader.Review).
const (
	ReviewDraft     = "draft"
	ReviewConfirmed = "confirmed"
)

// PostmortemFooterKey words the footer of every page of an unconfirmed postmortem.
const PostmortemFooterKey = "doc.cover.postmortemDraft"

// RelatedPage links two reports about the same incident in the gallery (§7.1 关系).
type RelatedPage struct {
	Kind   string `json:"kind"` // the other page's kind: investigation | postmortem
	PageID int64  `json:"page_id"`
}

// PostmortemEvent is one timeline entry of the page: the postmortem's own timeline plus the
// investigation, disposal and review moments the platform knows. Times are RFC 3339 UTC.
type PostmortemEvent struct {
	At     string
	Phase  string // onset | detect | diagnose | mitigate | recover | review | ""
	Source string // alert | system | human | ai | investigation | approval | workflow | postmortem | ""
	Text   string // already the reader's words; never a person's name (对事不对人, §7.3)
}

// PostmortemAction is one improvement (§5.1 表 3).
type PostmortemAction struct {
	Text, Type, Owner, Due, Status string // Type prevent|mitigate|detect|process|""; Due YYYY-MM-DD or ""
}

// PostmortemDisposal is one thing that was done: an approval request or a workflow run.
type PostmortemDisposal struct {
	At, FinishedAt string // RFC 3339 UTC; FinishedAt "" while unfinished
	Kind           string // approval | workflow
	Title, Object  string // action id or workflow name; the device or "" — no requester names
	Status         string
}

// PostmortemPeak is the alerting metric's worst value as the investigation page froze it.
type PostmortemPeak struct {
	Metric    string
	Value     float64
	Unit      string
	Threshold *float64
}

// PostmortemPage is everything the page shows, as the postmortem module assembled it. It holds
// saved fields only; nothing here is written by a model at publication time.
type PostmortemPage struct {
	PostmortemID, IncidentID, ReportID int64  // ReportID 0 without an investigation
	Status                             string // draft | confirmed (the postmortem's)
	IncidentTitle, Severity, Object    string
	Summary, RootCause, Lessons        string
	Headline                           string // the investigation's headline, a title fallback
	Services                           []string
	Timeline                           []PostmortemEvent
	Actions                            []PostmortemAction
	Disposal                           []PostmortemDisposal
	Period                             *Period // DurationFrom point → recovered; nil without both
	DurationSeconds                    *int64
	DurationFrom                       string // onset | detected
	DetectSeconds, RecoverSeconds      *int64
	Peak                               *PostmortemPeak
	ConfirmedBy, ConfirmedAt           string // RFC 3339 UTC; only when confirmed
	// Investigation is the current version of the investigation page, frozen; nil without one.
	Investigation       *Snapshot
	InvestigationPageID int64
}

// PostmortemRefs are the page's own source references: the postmortem (scalars and timeline
// events), its improvement items and its disposal records.
func PostmortemRefs(postmortemID int64) (main, actions, disposal string) {
	id := strconv.FormatInt(postmortemID, 10)
	return "postmortem:" + id, "postmortem_actions:" + id, "postmortem_disposal:" + id
}

// PostmortemSources builds the page's own sources from saved facts, masked like native sources.
//
// TODO(codex): return the three sources named by PostmortemRefs, each with SourceType
// "postmortem", SourceID p.PostmortemID, MinRole "viewer", State "ok", and Result the JSON below
// passed through redact.String (as ReadNativeSource does) — never unmasked text:
//
//	postmortem (Kind "postmortem"): {
//	  "status", "object", "severity", "services": the services joined with "、" (", " for en is the
//	  caller's choice: take lang as a parameter if needed), "service_count",
//	  "duration_seconds", "detect_seconds", "recover_seconds" (null when nil),
//	  "metric_peak", "metric_threshold" (from p.Peak; null when absent),
//	  "action_count", "open_action_count", "started_at", "finished_at" (p.Period or null),
//	  "events": [{"at","kind","phase","label"}] from p.Timeline in time order, at most 60 —
//	    keep every entry with a phase first, then fill with context entries nearest the phased ones;
//	    kind maps the phase for the resolver's timeline priority: onset→"onset", detect→"alert",
//	    recover→"recovery", other phases → the phase name, no phase → "note".
//	}
//	postmortem_actions (Kind "postmortem_actions"): {"rows": [{"text","type","owner","due","status"}], "total"}
//	  in saved order, open items first (stable), at most 50.
//	postmortem_disposal (Kind "postmortem_disposal"): {"rows": [{"at","kind","title","object","status","finished_at"}], "total"}
//	  oldest first, at most 50.
//
// Every key above must stay registered in registry.go (scalarPicks["postmortem"], tableColumns,
// blockPicks); add nothing that is not.
func PostmortemSources(p PostmortemPage) (map[string]Source, error) {
	return map[string]Source{}, nil
}

// FromPostmortem lays out the postmortem's own blocks with the stable keys of the
// incident-postmortem template. Blocks from the investigation are not here: MergeInvestigation
// adds them to the resolved snapshot, because they are frozen data, not a document.
//
// TODO(codex): build Document{Header, Blocks} following templates_postmortem.go, in this order,
// leaving out a block whose data is missing (never an empty placeholder):
//
//	header: Title by priority — the whole Summary when it fits headerTitleLimit, else its first
//	  sentence (split at 。！？.!? ), else Headline, else IncidentTitle (literalReportTitle) — each
//	  through the same copy() guard FromReport uses (SafeText, IsProtocolText, safeMarkdown,
//	  Interpolate), clipped to headerTitleLimit. A candidate the guard drops falls through to the
//	  next one. With no Summary and no RootCause the title follows §7.3 ("未能确定根因：<IncidentTitle>"
//	  in the page language) instead of a bare incident title.
//	  Summary = Summary clipped to headerSummaryLimit; Refs = the three PostmortemRefs, sorted.
//	  Do not add "report:<id>": the spliced investigation blocks bring their own refs.
//	  Points (≤3, by rule, no model; §7.2 要点): 现象 = peak against threshold when Peak has both
//	  ("<Metric> 峰值 7.8 s，阈值 2 s" in the page language); 原因 = RootCause's first sentence
//	  (≤80 runes). 排除 is added later by ApplyPostmortemHeader.
//	"summary"  callout (only with a Summary): Title = Summary when ≤30 runes, else TitleKey
//	  "pages.postmortem.summary" with Summary (≤ headerSummaryLimit) as the single point; Tone
//	  "info"; Refs [main].
//	"metrics"  stats, Cover: duration_seconds (LabelKey "pages.postmortem.duration", or
//	  "pages.postmortem.durationFromDetect" when DurationFrom is "detected"); metric_peak
//	  (LabelKey "pages.postmortem.peak", Unit Peak.Unit, Compare {"threshold": metric_threshold}
//	  when Peak.Threshold != nil) only when Peak != nil; detect_seconds ("pages.postmortem.detect");
//	  recover_seconds ("pages.postmortem.recover"). Units "s". A nil timing keeps its item: the
//	  resolver shows the gap, which is the honest answer (§7.3).
//	"impact"   kv with Ref main: object ("pages.postmortem.object"), severity ("pages.postmortem.severity"),
//	  services ("pages.postmortem.services"), service_count ("pages.postmortem.serviceCount");
//	  leave out a pair whose value is empty, the block when all are.
//	"timeline" timeline, Cover, Sources [main].
//	"root_cause" text, Body RootCause (no clipping; postmortemProse allows it), Refs [main],
//	  TitleKey "pages.postmortem.rootCause".
//	"disposal" table, Ref disposal, Pick "rows", Columns at, kind, title, object, status, finished_at,
//	  TitleKey "pages.postmortem.disposal".
//	"action_items" table, Cover, Ref actions, Pick "rows", Columns text, type, owner, due, status,
//	  TitleKey "pages.postmortem.actionItems".
//	"lessons" text, Body Lessons, Refs [main], TitleKey "pages.postmortem.lessons".
//
// Widths follow the template. The result must pass Validate(doc, lang); keep the document under
// MaxDocumentBytes the way investigate.buildReportPage does (keep the full bodies for the snapshot,
// shorten them only in the versioned document).
func FromPostmortem(p PostmortemPage, sources map[string]Source, lang string) Document {
	return Document{}
}

// postmortemProse lets a postmortem's own prose (root cause, lessons) exceed the 200-character
// text limit: people wrote it and the document size bounds it, as with saved investigation prose.
func postmortemProse(b Block) bool {
	return b.Type == "text" && oneOf(b.Key, "root_cause", "lessons") &&
		slices.ContainsFunc(b.Refs, func(ref string) bool { return strings.HasPrefix(ref, "postmortem:") })
}

// investigationBlockKeys are the blocks of the investigation page the postmortem shows, by the
// section they go to (§7.1: 复盘确认后，调查报告成为复盘报告的第 3、4 节与附录的数据来源).
var investigationBlockKeys = struct{ Impact, RootCause, RuledOut, Appendix []string }{
	Impact:    []string{"metric-1", "metric-2", "metric-3"},
	RootCause: []string{"topology", "evidence"},
	RuledOut:  []string{"candidates", "verification"},
	Appendix:  []string{"gaps", "process"},
}

// MergeInvestigation splices the investigation page's frozen blocks into a resolved postmortem
// snapshot, with the sources they cite, so access checks and the appendix still work.
//
// TODO(codex):
//   - nil inv: nothing.
//   - Take inv blocks by investigationBlockKeys; insert Impact ones right after "metrics" (else
//     after "summary"), RootCause ones right after "root_cause" (else before "disposal"), RuledOut
//     ones after those, Appendix ones at the end. Keep their keys, data, refs, state, fold.
//   - Skip a block whose state is "hidden" or one that cites a ref missing from inv.Sources.
//   - Copy each cited inv source once (dedupe by Ref; a ref already in s.Sources is kept as is).
//   - Set Cover=false on copied blocks; the postmortem's cover is its own blocks.
//   - Keep len(s.Blocks) ≤ pageBlockLimit by dropping, in order: metric-3, metric-2, process, gaps.
//   - Keep the marshalled snapshot ≤ MaxSnapshotBytes (saveVersion refuses more): if it is over,
//     keep dropping copied blocks — metric-3, metric-2, process, gaps, evidence, metric-1,
//     topology, candidates, verification — and the sources only they cited, until it fits.
//   - Do not touch s.Header except: when a "candidates" block with excluded verdicts or a
//     "verification" block was copied, ApplyPostmortemHeader writes the 排除 point; this function
//     only returns how many verdicts were excluded and checks passed, for that.
func MergeInvestigation(s *Snapshot, inv *Snapshot) (excluded, checksPassed int) {
	return 0, 0
}

// InvestigationPeak reads the alerting metric's peak and threshold from the investigation page's
// frozen "metrics" block (items with picks metric_peak and metric_threshold).
//
// TODO(codex): find the block with Key "metrics" and Type "stats"; Data is decoded JSON
// (map[string]any with "items": []any of maps carrying "pick", "value", "unit", "label"). Return
// nil unless the metric_peak item has a finite numeric value; Threshold from metric_threshold when
// numeric; Metric from the peak item's label_params.metric or label (trim the " · " prefix);
// Unit from the peak item. Never parse text for numbers.
func InvestigationPeak(inv Snapshot) *PostmortemPeak {
	return nil
}

// ApplyPostmortemHeader writes the cover and footer fields of a resolved postmortem snapshot
// (§1.7 第 4 条、§7.1 状态标识、§8.2 封面元信息).
//
// TODO(codex):
//   - Review = ReviewDraft while p.Status is "draft", ReviewConfirmed when "confirmed".
//   - FooterKey = PostmortemFooterKey while draft; "" when confirmed (the cover then shows
//     "已确认 + 确认人与时间").
//   - ConfirmedBy, ConfirmedAt from p only when confirmed; cleared otherwise.
//   - Period = p.Period.
//   - Impact (one line, by rule, in lang): "<n> 个服务 · <duration>" from len(Services) and
//     DurationSeconds (duration in whole minutes, "<1 分钟" below 60 s; en/zh-TW wording via
//     reportText) — omit a part whose value is missing, and the whole line when both are.
//     Plain text is fine here: both numbers are saved facts, not model output.
//   - Recommendations: the first three open Actions as Recommendation{Text, Kind, Owner, Due}
//     with Kind prevent→"prevent", mitigate→"immediate", detect/process/""→"follow_up".
//   - Points: append 排除 "已排除 <excluded> 个候选，<checksPassed> 项核验通过" when either is > 0
//     and there is room (≤3 points).
//   - Related = [{Kind "investigation", PageID p.InvestigationPageID}] when that id is > 0.
//   - Leave ReportNo empty: saveVersion numbers postmortem pages "PM-<page id>".
func ApplyPostmortemHeader(s *Snapshot, p PostmortemPage, lang string, excluded, checksPassed int) {
}

// CurrentSnapshot reads the current frozen snapshot of the page of a source, and the page's id.
// found is false when the source has no live page.
func (s *Service) CurrentSnapshot(ctx context.Context, tx pgx.Tx, sourceType string, sourceID int64) (snapshot Snapshot, pageID int64, found bool, err error) {
	var resolved []byte
	err = tx.QueryRow(ctx, `SELECT p.id, v.resolved FROM pages p
		JOIN page_versions v ON v.page_id = p.id AND v.version = p.current_version
		WHERE p.source_type = $1 AND p.source_id = $2 AND p.deleted_at IS NULL`, sourceType, sourceID).Scan(&pageID, &resolved)
	if errors.Is(err, pgx.ErrNoRows) {
		return Snapshot{}, 0, false, nil
	}
	if err != nil {
		return Snapshot{}, 0, false, err
	}
	if err := json.Unmarshal(resolved, &snapshot); err != nil {
		return Snapshot{}, 0, false, err
	}
	return snapshot, pageID, true, nil
}

// PageOf returns the live page of a source and its current version; found is false without one.
func (s *Service) PageOf(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, sourceType string, sourceID int64) (pageID int64, version int, found bool, err error) {
	err = q.QueryRow(ctx, `SELECT id, current_version FROM pages
		WHERE source_type = $1 AND source_id = $2 AND deleted_at IS NULL`, sourceType, sourceID).Scan(&pageID, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, 0, false, nil
	}
	return pageID, version, err == nil, err
}
