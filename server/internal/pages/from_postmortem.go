package pages

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/redact"
	"picus/internal/textutil"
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
	EpisodeNumber, EpisodeCount        int
	IncidentSpanSeconds                *int64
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
	var peak, threshold any
	if p.Peak != nil {
		peak, threshold = p.Peak.Value, p.Peak.Threshold
	}
	var start, end any
	if p.Period != nil {
		start, end = p.Period.Start, p.Period.End
	}
	events := make([]map[string]any, 0, min(len(p.Timeline), 60))
	for _, event := range postmortemTimeline(p.Timeline) {
		kind := event.Phase
		switch event.Phase {
		case "detect":
			kind = "alert"
		case "recover":
			kind = "recovery"
		case "":
			kind = "note"
		}
		events = append(events, map[string]any{"at": event.At, "kind": kind, "phase": event.Phase, "label": event.Text})
	}
	actions := slices.Clone(p.Actions)
	open := 0
	for _, action := range actions {
		if action.Status == "open" {
			open++
		}
	}
	slices.SortStableFunc(actions, func(a, b PostmortemAction) int {
		return cmp.Compare(boolInt(b.Status == "open"), boolInt(a.Status == "open"))
	})
	actionRows := make([]map[string]any, 0, min(len(actions), 50))
	for _, a := range actions[:min(len(actions), 50)] {
		actionRows = append(actionRows, map[string]any{"text": a.Text, "type": a.Type, "owner": a.Owner, "due": a.Due, "status": a.Status})
	}
	disposal := slices.Clone(p.Disposal)
	slices.SortStableFunc(disposal, func(a, b PostmortemDisposal) int {
		at, aOK := timestamp(a.At)
		bt, bOK := timestamp(b.At)
		if aOK != bOK {
			return cmp.Compare(boolInt(bOK), boolInt(aOK))
		}
		return cmp.Compare(at, bt)
	})
	disposalRows := make([]map[string]any, 0, min(len(disposal), 50))
	for _, d := range disposal[:min(len(disposal), 50)] {
		disposalRows = append(disposalRows, map[string]any{
			"at": d.At, "kind": d.Kind, "title": d.Title, "object": d.Object, "status": d.Status, "finished_at": d.FinishedAt,
		})
	}
	main, actionsRef, disposalRef := PostmortemRefs(p.PostmortemID)
	results := []struct {
		ref, kind string
		data      map[string]any
	}{
		{main, "postmortem", map[string]any{
			"status": p.Status, "object": p.Object, "severity": p.Severity,
			"services": strings.Join(p.Services, "、"), "service_count": len(p.Services),
			"duration_seconds": p.DurationSeconds, "detect_seconds": p.DetectSeconds, "recover_seconds": p.RecoverSeconds,
			"episode_number": p.EpisodeNumber, "episode_count": p.EpisodeCount, "incident_span_seconds": p.IncidentSpanSeconds,
			"metric_peak": peak, "metric_threshold": threshold, "action_count": len(actions), "open_action_count": open,
			"started_at": start, "finished_at": end, "events": events,
		}},
		{actionsRef, "postmortem_actions", map[string]any{"rows": actionRows, "total": len(actions)}},
		{disposalRef, "postmortem_disposal", map[string]any{"rows": disposalRows, "total": len(disposal)}},
	}
	sources := make(map[string]Source, len(results))
	for _, result := range results {
		raw, err := json.Marshal(result.data)
		if err != nil {
			return nil, fmt.Errorf("marshal %s: %w", result.ref, err)
		}
		masked, _ := redact.String(string(raw))
		sources[result.ref] = Source{
			Ref: result.ref, Kind: result.kind, SourceType: "postmortem", SourceID: p.PostmortemID,
			MinRole: "viewer", State: "ok", Result: json.RawMessage(masked),
		}
	}
	return sources, nil
}

func postmortemTimeline(timeline []PostmortemEvent) []PostmortemEvent {
	type datedEvent struct {
		PostmortemEvent
		at float64
	}
	ordered := make([]datedEvent, 0, len(timeline))
	for _, event := range timeline {
		if at, ok := timestamp(event.At); ok {
			ordered = append(ordered, datedEvent{PostmortemEvent: event, at: at})
		}
	}
	slices.SortStableFunc(ordered, func(a, b datedEvent) int { return cmp.Compare(a.at, b.at) })
	const limit = 60
	if len(ordered) > limit {
		var phaseTimes []float64
		for _, e := range ordered {
			if e.Phase != "" {
				phaseTimes = append(phaseTimes, e.at)
			}
		}
		if len(phaseTimes) > 0 {
			priority := func(e datedEvent) float64 {
				if e.Phase != "" {
					return -1
				}
				i, _ := slices.BinarySearch(phaseTimes, e.at)
				distance := math.Inf(1)
				if i > 0 {
					distance = e.at - phaseTimes[i-1]
				}
				if i < len(phaseTimes) {
					distance = min(distance, phaseTimes[i]-e.at)
				}
				return distance
			}
			slices.SortStableFunc(ordered, func(a, b datedEvent) int { return cmp.Compare(priority(a), priority(b)) })
		}
		ordered = ordered[:limit]
		slices.SortStableFunc(ordered, func(a, b datedEvent) int { return cmp.Compare(a.at, b.at) })
	}
	out := make([]PostmortemEvent, 0, len(ordered))
	for _, event := range ordered {
		out = append(out, event.PostmortemEvent)
	}
	return out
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
	main, actions, disposal := PostmortemRefs(p.PostmortemID)
	refs := []string{main, actions, disposal}
	slices.Sort(refs)
	mainRef := []string{main}
	copyText := func(text string, limit int, refs []string) string {
		if IsProtocolText(text) {
			return ""
		}
		masked, _ := redact.String(text)
		text = strings.TrimSpace(SafeText(masked))
		if limit > 0 && !short(text, limit) {
			text = textutil.ClipRunes(text, limit-1)
		}
		if IsProtocolText(text) || !safeMarkdown(text) {
			return ""
		}
		if _, _, _, err := Interpolate(text, refs, sources); err != nil {
			return ""
		}
		return text
	}
	summary := copyText(p.Summary, headerSummaryLimit, refs)
	rootCause := copyText(p.RootCause, 0, mainRef)
	title := summary
	if !short(title, headerTitleLimit) {
		title = postmortemFirstSentence(p.Summary)
		if !short(title, headerTitleLimit) {
			title = ""
		}
	}
	title = copyText(title, headerTitleLimit, refs)
	if title == "" {
		title = copyText(p.Headline, headerTitleLimit, refs)
	}
	if title == "" {
		incidentTitle := copyText(literalReportTitle(p.IncidentTitle), headerTitleLimit, refs)
		if summary == "" && rootCause == "" {
			uncertain := reportText(lang, "未能确定根因", "未能確定根因", "Root cause undetermined")
			if incidentTitle != "" {
				uncertain += reportText(lang, "：", "：", ": ") + incidentTitle
			}
			title = copyText(uncertain, headerTitleLimit, refs)
		} else {
			title = incidentTitle
		}
	}
	header := Header{Title: title, Summary: summary, Refs: refs}
	if title == "" {
		header.TitleKey = "pages.postmortem.summary"
	}
	if peak := p.Peak; peak != nil && peak.Threshold != nil {
		value := formatSummaryNumber(peak.Value, peak.Unit, lang)
		threshold := formatSummaryNumber(*peak.Threshold, peak.Unit, lang)
		point := fmt.Sprintf(reportText(lang, "峰值 %s，阈值 %s", "峰值 %s，門檻 %s", "Peak %s, threshold %s"), value, threshold)
		if present(peak.Metric) {
			point = peak.Metric + " " + point
		}
		if point = copyText(strings.Join(strings.Fields(point), " "), headerSummaryLimit, refs); point != "" {
			header.Points = append(header.Points, point)
		}
	}
	if cause := copyText(postmortemFirstSentence(rootCause), 80, refs); cause != "" {
		header.Points = append(header.Points, cause)
	}

	var blocks []Block
	if text := copyText(p.Summary, headerSummaryLimit, mainRef); text != "" {
		block := Block{Type: "callout", Key: "summary", Width: "two-thirds", Tone: "info", Refs: mainRef}
		if short(text, 30) {
			block.Title = text
		} else {
			block.TitleKey, block.Points = "pages.postmortem.summary", []string{text}
		}
		blocks = append(blocks, block)
	}
	if p.EpisodeCount > 0 || p.DurationSeconds != nil || p.DetectSeconds != nil || p.RecoverSeconds != nil || p.Peak != nil {
		label := "pages.postmortem.duration"
		if p.DurationFrom == "detected" {
			label = "pages.postmortem.durationFromDetect"
		}
		items := []Item{{LabelKey: label, Ref: main, Pick: "duration_seconds", Unit: "s"}}
		if p.Peak != nil {
			peak := Item{LabelKey: "pages.postmortem.peak", Ref: main, Pick: "metric_peak", Unit: p.Peak.Unit}
			if p.Peak.Threshold != nil {
				peak.Compare = map[string]Field{"threshold": {Ref: main, Pick: "metric_threshold", Unit: p.Peak.Unit}}
			}
			items = append(items, peak)
		}
		detectLabel, recoverLabel := "pages.postmortem.detect", "pages.postmortem.recover"
		if p.EpisodeCount > 0 {
			detectLabel, recoverLabel = "pages.postmortem.episodeDetect", "pages.postmortem.episodeRecover"
		}
		items = append(items,
			Item{LabelKey: detectLabel, Ref: main, Pick: "detect_seconds", Unit: "s"},
			Item{LabelKey: recoverLabel, Ref: main, Pick: "recover_seconds", Unit: "s"},
		)
		blocks = append(blocks, Block{Type: "stats", Key: "metrics", Width: "one-third", Cover: true, Items: items})
	}
	var pairs []Pair
	if present(p.Object) {
		pairs = append(pairs, Pair{LabelKey: "pages.postmortem.object", Ref: main, Pick: "object"})
	}
	if present(p.Severity) {
		pairs = append(pairs, Pair{LabelKey: "pages.postmortem.severity", Ref: main, Pick: "severity"})
	}
	if len(p.Services) > 0 {
		pairs = append(pairs, Pair{LabelKey: "pages.postmortem.services", Ref: main, Pick: "services"},
			Pair{LabelKey: "pages.postmortem.serviceCount", Ref: main, Pick: "service_count"})
	}
	if p.EpisodeCount > 0 {
		if p.EpisodeNumber > 0 {
			pairs = append(pairs, Pair{LabelKey: "pages.postmortem.episodeNumber", Ref: main, Pick: "episode_number"})
		}
		pairs = append(pairs,
			Pair{LabelKey: "pages.postmortem.episodeCount", Ref: main, Pick: "episode_count"},
			Pair{LabelKey: "pages.postmortem.incidentSpan", Ref: main, Pick: "incident_span_seconds"},
		)
	}
	if len(pairs) > 0 {
		blocks = append(blocks, Block{Type: "kv", Key: "impact", Width: "one-third", Pairs: pairs})
	}
	if len(p.Timeline) > 0 {
		blocks = append(blocks, Block{Type: "timeline", Key: "timeline", Width: "full", Cover: true, Sources: mainRef})
	}
	if rootCause != "" {
		blocks = append(blocks, Block{Type: "text", Key: "root_cause", TitleKey: "pages.postmortem.rootCause", Width: "two-thirds", Body: rootCause, Refs: mainRef})
	}
	if len(p.Disposal) > 0 {
		blocks = append(blocks, Block{Type: "table", Key: "disposal", TitleKey: "pages.postmortem.disposal", Width: "full", Ref: disposal, Pick: "rows",
			Columns: []Column{{Key: "at"}, {Key: "kind"}, {Key: "title"}, {Key: "object"}, {Key: "status"}, {Key: "finished_at"}}})
	}
	if len(p.Actions) > 0 {
		blocks = append(blocks, Block{Type: "table", Key: "action_items", TitleKey: "pages.postmortem.actionItems", Width: "full", Cover: true, Ref: actions, Pick: "rows",
			Columns: []Column{{Key: "text"}, {Key: "type"}, {Key: "owner"}, {Key: "due"}, {Key: "status"}}})
	}
	if lessons := copyText(p.Lessons, 0, mainRef); lessons != "" {
		blocks = append(blocks, Block{Type: "text", Key: "lessons", TitleKey: "pages.postmortem.lessons", Width: "full", Body: lessons, Refs: mainRef})
	}
	return Document{Header: header, Blocks: blocks}
}

func postmortemFirstSentence(text string) string {
	// A period inside a decimal is part of the sentence.
	text = strings.TrimSpace(text)
	for i, r := range text {
		switch r {
		case '.':
			if i > 0 && i+1 < len(text) && text[i-1] >= '0' && text[i-1] <= '9' && text[i+1] >= '0' && text[i+1] <= '9' {
				continue
			}
			return text[:i+1]
		case '。', '！', '？':
			return text[:i+len(string(r))]
		case '!', '?':
			return text[:i+1]
		case '\r', '\n':
			return strings.TrimSpace(text[:i])
		}
	}
	return text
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
	if inv == nil {
		return 0, 0
	}
	available := make(map[string]Source, len(inv.Sources))
	for _, source := range inv.Sources {
		available[source.Ref] = source
	}
	keys := investigationBlockKeys
	sections := [][]string{keys.Impact, keys.RootCause, keys.RuledOut, keys.Appendix}
	copied := make(map[string]ResolvedBlock)
	for _, block := range inv.Blocks {
		if block.State == "hidden" || !slices.ContainsFunc(sections, func(section []string) bool { return slices.Contains(section, block.Key) }) ||
			slices.ContainsFunc(block.Refs, func(ref string) bool { _, ok := available[ref]; return !ok }) {
			continue
		}
		block.Cover = false
		copied[block.Key] = block
	}
	// The same removal order applies first to the block count, then to the storage budget.
	drop := []string{"metric-3", "metric-2", "process", "gaps", "evidence", "metric-1", "topology", "candidates", "verification"}
	for _, key := range drop {
		if len(s.Blocks)+len(copied) <= pageBlockLimit {
			break
		}
		delete(copied, key)
	}
	index := func(key string) int {
		return slices.IndexFunc(s.Blocks, func(block ResolvedBlock) bool { return block.Key == key })
	}
	impact := index("metrics")
	if impact < 0 {
		impact = index("summary")
	}
	root := index("root_cause") + 1
	if root == 0 {
		root = slices.IndexFunc(s.Blocks, func(block ResolvedBlock) bool {
			return oneOf(block.Key, "disposal", "action_items", "lessons")
		})
		if root < 0 {
			root = len(s.Blocks)
		}
	}
	positions := []int{impact + 1, root, root, len(s.Blocks)}
	for len(copied) > 0 {
		merged := *s
		merged.Blocks = slices.Clone(s.Blocks)
		merged.Sources = slices.Clone(s.Sources)
		seen := make(map[string]bool, len(s.Sources))
		for _, source := range s.Sources {
			seen[source.Ref] = true
		}
		// Work backwards so each insertion index still refers to the original blocks.
		for i := len(sections) - 1; i >= 0; i-- {
			var blocks []ResolvedBlock
			for _, key := range sections[i] {
				block, ok := copied[key]
				if !ok {
					continue
				}
				blocks = append(blocks, block)
				for _, ref := range block.Refs {
					if !seen[ref] {
						merged.Sources = append(merged.Sources, available[ref])
						seen[ref] = true
					}
				}
			}
			merged.Blocks = slices.Insert(merged.Blocks, positions[i], blocks...)
		}
		if wire, err := json.Marshal(merged); err == nil && len(wire) <= MaxSnapshotBytes {
			*s = merged
			break
		}
		for _, key := range drop {
			if _, ok := copied[key]; ok {
				delete(copied, key)
				break
			}
		}
	}
	for _, item := range list(record(copied["candidates"].Data)["items"]) {
		if str(record(item)["status"]) == "excluded" {
			excluded++
		}
	}
	for _, item := range list(record(copied["verification"].Data)["items"]) {
		if str(record(item)["result"]) == "pass" {
			checksPassed++
		}
	}
	return excluded, checksPassed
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
	for _, block := range inv.Blocks {
		if block.Key != "metrics" || block.Type != "stats" || block.State == "hidden" {
			continue
		}
		var peak *PostmortemPeak
		var threshold *float64
		for _, raw := range list(record(block.Data)["items"]) {
			item := record(raw)
			value, ok := numberValue(item["value"])
			if !ok {
				continue
			}
			switch str(item["pick"]) {
			case "metric_peak":
				metric := str(record(item["label_params"])["metric"])
				if metric == "" {
					metric = str(item["label"])
					if _, name, ok := strings.Cut(metric, " · "); ok {
						metric = name
					}
				}
				metric = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(metric), "·"))
				peak = &PostmortemPeak{Metric: metric, Value: value, Unit: str(item["unit"])}
			case "metric_threshold":
				threshold = &value
			}
		}
		if peak != nil {
			peak.Threshold = threshold
		}
		return peak
	}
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
	h := &s.Header
	h.Review, h.FooterKey = ReviewDraft, PostmortemFooterKey
	h.ConfirmedBy, h.ConfirmedAt = "", ""
	if p.Status == ReviewConfirmed {
		h.Review, h.FooterKey = ReviewConfirmed, ""
		h.ConfirmedBy, _ = redact.String(p.ConfirmedBy)
		h.ConfirmedAt = p.ConfirmedAt
	}
	h.Period = p.Period
	var impact []string
	if n := len(p.Services); n > 0 {
		english := "%d services"
		if n == 1 {
			english = "%d service"
		}
		impact = append(impact, fmt.Sprintf(reportText(lang, "%d 个服务", "%d 個服務", english), n))
	}
	if p.DurationSeconds != nil {
		duration := reportText(lang, "<1 分钟", "<1 分鐘", "<1 min")
		if *p.DurationSeconds >= 60 {
			duration = fmt.Sprintf(reportText(lang, "%d 分钟", "%d 分鐘", "%d min"), *p.DurationSeconds/60)
		}
		impact = append(impact, duration)
	}
	h.Impact = strings.Join(impact, " · ")
	h.Recommendations = nil
	for _, action := range p.Actions {
		if action.Status != "open" {
			continue
		}
		kind := "follow_up"
		switch action.Type {
		case "prevent":
			kind = "prevent"
		case "mitigate":
			kind = "immediate"
		}
		text, _ := redact.String(action.Text)
		owner, _ := redact.String(action.Owner)
		h.Recommendations = append(h.Recommendations, Recommendation{Text: text, Kind: kind, Owner: owner, Due: action.Due})
		if len(h.Recommendations) == 3 {
			break
		}
	}
	if (excluded > 0 || checksPassed > 0) && len(h.Points) < headerPointsLimit {
		point := reportText(lang, "已排除 %d 个候选，%d 项核验通过", "已排除 %d 個候選，%d 項核驗通過", "%d candidates ruled out, %d checks passed")
		h.Points = append(h.Points, fmt.Sprintf(point, excluded, checksPassed))
	}
	h.Related = nil
	if p.InvestigationPageID > 0 {
		h.Related = []RelatedPage{{Kind: "investigation", PageID: p.InvestigationPageID}}
	}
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
