package telemetry

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/sync/errgroup"

	"picus/internal/logpattern"
)

type overviewClass struct {
	pipeline string
	severe   bool
}

// textLevelAliases spells each level the ways senders write it in severity_text.
var textLevelAliases = map[string]string{
	logpattern.LevelFatal: "fatal|critical|crit|emerg|alert|panic",
	logpattern.LevelError: "error|err",
	logpattern.LevelWarn:  "warn|warning",
	logpattern.LevelInfo:  "info|information|notice",
	logpattern.LevelDebug: "debug",
	logpattern.LevelTrace: "trace",
}

// textLevels matches severity_text in any case against the spellings of the given levels.
func textLevels(levels ...string) string {
	spellings := make([]string, 0, len(levels))
	for _, level := range levels {
		spellings = append(spellings, textLevelAliases[level])
	}
	return strconv.Quote("(?i)" + strings.Join(spellings, "|"))
}

// overviewClasses splits lines by level. A line Loki gave no known level is classed by the
// severity_text it was sent with, and only without one of those by its text.
func overviewClasses() []overviewClass {
	unresolved := " | " + levelLabel + "!~" + strconv.Quote(severeLevels+"|"+lowLevels)
	severeText := textLevels(logpattern.LevelFatal, logpattern.LevelError, logpattern.LevelWarn)
	lowText := textLevels(logpattern.LevelInfo, logpattern.LevelDebug, logpattern.LevelTrace)
	noText := unresolved + " | " + textLevelLabel + "!~" + textLevels(logpattern.LevelFatal, logpattern.LevelError, logpattern.LevelWarn, logpattern.LevelInfo, logpattern.LevelDebug, logpattern.LevelTrace)
	return []overviewClass{
		{" | " + levelLabel + "=~" + strconv.Quote(severeLevels), true},
		{" | " + levelLabel + "=~" + strconv.Quote(lowLevels), false},
		{unresolved + " | " + textLevelLabel + "=~" + severeText, true},
		{unresolved + " | " + textLevelLabel + "=~" + lowText, false},
		{" |~ " + strconv.Quote(logpattern.SuspectPattern) + noText, true},
		{" !~ " + strconv.Quote(logpattern.SuspectPattern) + noText, false},
	}
}

type overviewJob struct {
	serviceLabel string
	span         timeRange
	window       int
	class        overviewClass
	query        string
	count        int64
	err          error
}

type overviewFetch struct {
	entries  []logpattern.Entry
	peeled   []overviewPeeled
	complete bool
	sampled  bool
	// rareComplete: the class was sampled, but every line outside its flooding templates was read.
	rareComplete bool
	missing      []timeRange
}

func overviewEntries(lines []lokiLine, job overviewJob, weight float64) []logpattern.Entry {
	entries := make([]logpattern.Entry, 0, len(lines))
	for _, line := range lines {
		entries = append(entries, logpattern.Entry{
			NS: line.ns, Raw: line.line, Level: logLevel(line.labels),
			Service: line.labels[job.serviceLabel], Window: job.window, Weight: weight,
		})
	}
	return entries
}

// Adjacent half-open slices keep a boundary line from being sampled twice.
func overviewSlice(span timeRange, i, n int) timeRange {
	duration := span.end.Sub(span.start)
	return timeRange{
		span.start.Add(duration * time.Duration(i) / time.Duration(n)),
		span.start.Add(duration * time.Duration(i+1) / time.Duration(n)),
	}
}

func overviewSampleSlices(ctx context.Context, m *Module, b *lokiBudget, job overviewJob, n, limit int) ([]lokiLine, int, bool, []timeRange) {
	type sliceResult struct {
		lines    []lokiLine
		physical int
		missing  bool
		span     timeRange
	}
	results := make([]sliceResult, n)
	var group errgroup.Group
	group.SetLimit(overviewConcurrency)
	for i := 0; i < n; i++ {
		span := overviewSlice(job.span, i, n)
		if !span.start.Before(span.end) {
			continue
		}
		group.Go(func() error {
			page, allowed, err := b.fetch(ctx, m, job.query, span, limit, i%2 == 0)
			res := sliceResult{span: span, missing: err != nil || allowed != limit}
			if err == nil {
				res.physical = len(page)
				res.lines = mergeLokiLines(page)
			}
			results[i] = res
			return nil
		})
	}
	_ = group.Wait()
	lines := make([]lokiLine, 0)
	physical := 0
	var missing []timeRange
	for _, res := range results {
		if res.missing {
			missing = append(missing, res.span)
		}
		physical += res.physical
		lines = append(lines, res.lines...)
	}
	sort.SliceStable(lines, func(i, j int) bool {
		if lines[i].ns != lines[j].ns {
			return lines[i].ns < lines[j].ns
		}
		if lines[i].labels[job.serviceLabel] != lines[j].labels[job.serviceLabel] {
			return lines[i].labels[job.serviceLabel] < lines[j].labels[job.serviceLabel]
		}
		return lines[i].line < lines[j].line
	})
	return lines, physical, len(missing) == 0, missing
}

// The two edges may overlap when upstream counts and reads race; keep each fetched entry once.
func overviewEdges(ctx context.Context, m *Module, b *lokiBudget, query string, job overviewJob) []logpattern.Entry {
	newest, _, _ := b.all(ctx, m, query, job.span, fullFetchCap/2)
	oldest, _, _ := b.pages(ctx, m, query, job.span, fullFetchCap/2, true)
	seen := make(map[lokiLineKey]bool, len(newest))
	for _, line := range newest {
		seen[lineKey(line)] = true
	}
	for _, line := range oldest {
		if !seen[lineKey(line)] {
			newest = append(newest, line)
		}
	}
	return overviewEntries(newest, job, 1)
}

func overviewFilters(selector, query string, anchors []string, include string) string {
	var filters strings.Builder
	for _, anchor := range anchors {
		filters.WriteString(" != " + strconv.Quote(anchor))
	}
	if include != "" {
		filters.WriteString(" |= " + strconv.Quote(include))
	}
	return selector + filters.String() + strings.TrimPrefix(query, selector)
}

func overviewFirstLine(line string) string {
	if end := strings.IndexAny(line, "\r\n"); end >= 0 {
		return line[:end]
	}
	return line
}

// overviewTailSample keeps the end of a long line, since that is where it differs from the flood.
func overviewTailSample(line lokiLine) overviewSample {
	runes := []rune(line.line)
	if len(runes) <= 2000 {
		return overviewSample{NS: strconv.FormatInt(line.ns, 10), Line: line.line}
	}
	return overviewSample{NS: strconv.FormatInt(line.ns, 10), Line: string(runes[:499]) + "…" + string(runes[len(runes)-1500:])}
}

func overviewPeelShape(owners []*logpattern.Template, indices []int, firstLines []string) (shape *regexp.Regexp, tails *regexp.Regexp) {
	ownerLines := make(map[*logpattern.Template][]string)
	for j, i := range indices {
		if owner := owners[i]; owner != nil && len(owner.Tokens) >= logpattern.MaxTokens {
			ownerLines[owner] = append(ownerLines[owner], firstLines[j])
		}
	}
	seen := make(map[*logpattern.Template]bool)
	var patterns, prefixes []string
	size, prefixSize := 0, 0
	for _, i := range indices {
		owner := owners[i]
		if owner == nil || seen[owner] {
			continue
		}
		seen[owner] = true
		prefix := logpattern.ShapePattern(owner.Tokens)
		if len(owner.Tokens) >= logpattern.MaxTokens {
			// A truncated prefix identifies residual evidence but cannot prove coverage.
			wrapped := "(?:" + prefix + ")"
			if prefixSize+len(wrapped)+len(prefixes) <= maxPeelShapeBytes {
				if _, err := regexp.Compile(prefix); err == nil {
					prefixes = append(prefixes, wrapped)
					prefixSize += len(wrapped)
				}
			}
		}
		if len(patterns) == maxPeelShapes {
			continue
		}
		candidates, examples := []string{prefix}, firstLines
		if lines := ownerLines[owner]; len(lines) > 0 {
			candidates, examples = logpattern.TailShapes(owner.Tokens, lines), lines
		}
		for _, pattern := range candidates {
			wrapped := "(?:" + pattern + ")"
			if pattern == "" || size+len(wrapped)+len(patterns) > maxPeelShapeBytes {
				continue
			}
			// Parsing can remove parts of the raw line, so only trust shapes that match a sample.
			re, err := regexp.Compile(pattern)
			if err != nil || !slices.ContainsFunc(examples, re.MatchString) {
				continue
			}
			patterns = append(patterns, wrapped)
			size += len(wrapped)
			if len(patterns) == maxPeelShapes {
				break
			}
		}
	}
	if len(patterns) > 0 {
		shape = regexp.MustCompile(strings.Join(patterns, "|"))
	}
	if len(prefixes) > 0 {
		tails = regexp.MustCompile(strings.Join(prefixes, "|"))
	}
	return shape, tails
}

func fetchOverviewClass(ctx context.Context, m *Module, b *lokiBudget, selector string, job overviewJob) overviewFetch {
	serviceLabel := job.serviceLabel
	result := overviewFetch{complete: true}
	if job.err != nil {
		result.complete = false
		result.missing = append(result.missing, job.span)
		return result
	}
	if job.count == 0 {
		return result
	}
	cap := lowFullCap
	if job.class.severe {
		cap = fullFetchCap
	}
	if job.count <= int64(cap) {
		lines, complete, err := b.all(ctx, m, job.query, job.span, cap)
		result.entries = overviewEntries(lines, job, 1)
		result.complete = complete && err == nil
		if !result.complete {
			result.missing = append(result.missing, job.span)
			if !job.class.severe {
				// The legacy scan fields report low-level truncation as a failure.
				b.failure(ctx, job.query, fmt.Errorf("non-severe fetch incomplete"))
			}
		}
		return result
	}
	if !job.class.severe {
		// One slice a minute, within bounds: every slice is a query, and the severe classes need the budget more.
		n := max(4, min(8, int(job.span.end.Sub(job.span.start).Minutes())))
		lines, physical, complete, missing := overviewSampleSlices(ctx, m, b, job, n, sampleBudget/n)
		result.sampled = true
		result.complete, result.missing = complete, missing
		if physical == 0 {
			return result
		}
		if complete {
			if entries, ok := overviewRareRest(ctx, m, b, selector, job, lines, physical); ok {
				result.entries, result.rareComplete = entries, true
				return result
			}
		}
		result.entries = overviewEntries(lines, job, float64(job.count)/float64(physical))
		return result
	}
	n := max(1, min(maxPeelSlices, int(math.Ceil(job.span.end.Sub(job.span.start).Minutes()))))
	sample, _, complete, missing := overviewSampleSlices(ctx, m, b, job, n, peelSliceLines)
	result.complete, result.missing = complete, missing
	anchors, owners := overviewPeelAnchors(sample, job)
	if len(anchors) == 0 {
		result.entries = overviewEdges(ctx, m, b, job.query, job)
		result.complete = false
		result.missing = append(result.missing, job.span)
		return result
	}
	services := overviewAnchorServices(anchors)
	for _, restQuery := range overviewRestQueries(selector, job, anchors) {
		restCount, err := b.count(ctx, m, restQuery, job.span)
		if err != nil {
			result.complete = false
			result.missing = append(result.missing, job.span)
		} else if restCount > 0 && restCount <= fullFetchCap {
			lines, all, err := b.all(ctx, m, restQuery, job.span, fullFetchCap)
			result.entries = append(result.entries, overviewEntries(lines, job, 1)...)
			if !all || err != nil {
				result.complete = false
				result.missing = append(result.missing, job.span)
			}
		} else if restCount > fullFetchCap {
			result.entries = append(result.entries, overviewEdges(ctx, m, b, restQuery, job)...)
			result.complete = false
			result.missing = append(result.missing, job.span)
		}
	}
	window := "baseline"
	if job.window == logpattern.Fault {
		window = "fault"
	}
	assigned := make([]bool, len(sample))
	for _, service := range services {
		narrowed := overviewServiceSelector(selector, serviceLabel, service)
		for i, anchor := range anchors[service] {
			matched := make([]lokiLine, 0)
			var indices []int
			for j, line := range sample {
				if !assigned[j] && line.labels[serviceLabel] == service && strings.Contains(line.line, anchor) {
					matched = append(matched, line)
					indices = append(indices, j)
					assigned[j] = true
				}
			}
			// Earlier anchors of this service are excluded so overlapping floods count once.
			query := overviewFilters(narrowed, narrowed+job.class.pipeline, anchors[service][:i], anchor)
			count, err := b.count(ctx, m, query, job.span)
			if err != nil {
				result.complete = false
				result.missing = append(result.missing, job.span)
				weight := float64(job.count) / float64(len(sample))
				result.entries = append(result.entries, overviewEntries(matched, job, weight)...)
				continue
			}
			peeled := overviewPeeled{Window: window, Service: service, Anchor: anchor, Lines: count, Content: "complete"}
			if count == 0 {
				result.peeled = append(result.peeled, peeled)
				continue
			}
			firstLines := make([]string, len(matched))
			for j, line := range matched {
				firstLines[j] = overviewFirstLine(line.line)
			}
			peeled.Unshaped, peeled.Content, peeled.Query = count, "partial", query
			weighted, weightCount := matched, count
			if shape, tails := overviewPeelShape(owners, indices, firstLines); shape != nil {
				residualQuery := query + " !~ " + strconv.Quote(shape.String())
				peeled.Query = residualQuery
				residual, err := b.count(ctx, m, residualQuery, job.span)
				if err == nil {
					peeled.Unshaped = residual
					var conforming, nonconforming []lokiLine
					for j, line := range matched {
						if shape.MatchString(firstLines[j]) {
							conforming = append(conforming, line)
						} else {
							nonconforming = append(nonconforming, line)
						}
					}
					weighted, weightCount = conforming, count-residual
					var residualLines []lokiLine
					switch {
					case residual == 0:
						peeled.Content = "complete"
					case residual <= peelResidualCap:
						// One line of headroom: a read that stops at its cap cannot prove it reached the end.
						lines, all, err := b.all(ctx, m, residualQuery, job.span, peelResidualCap+1)
						residualLines = lines
						result.entries = append(result.entries, overviewEntries(lines, job, 1)...)
						if all && err == nil {
							peeled.Content = "complete"
						}
					default:
						residualJob := overviewJob{span: job.span, window: job.window, class: job.class, query: residualQuery, serviceLabel: serviceLabel}
						lines, physical, _, _ := overviewSampleSlices(ctx, m, b, residualJob, peelResidualSlices, peelResidualSliceLines)
						if len(lines) == 0 {
							lines, physical = nonconforming, len(nonconforming)
						}
						residualLines = lines
						if physical > 0 {
							weight := float64(residual) / float64(physical)
							result.entries = append(result.entries, overviewEntries(lines, job, weight)...)
						}
					}
					if tails != nil {
						// These lines can still merge into the flood template, so keep their raw evidence.
						var matchedTails int64
						for _, line := range residualLines {
							firstLine := overviewFirstLine(line.line)
							if !tails.MatchString(firstLine) {
								continue
							}
							matchedTails++
							if len(peeled.Tails) < maxPeelTails {
								peeled.Tails = append(peeled.Tails, overviewTailSample(line))
								peeled.tailRaw = append(peeled.tailRaw, firstLine)
							}
						}
						if matchedTails > 0 {
							peeled.TailQuery, peeled.tailBase = residualQuery, query
							peeled.TailLines = matchedTails
							if peeled.Content != "complete" {
								if total, err := b.count(ctx, m, residualQuery+" |~ "+strconv.Quote(tails.String()), job.span); err == nil {
									peeled.TailLines = total
								}
							}
						}
					}
				}
			}
			if peeled.Content == "partial" {
				result.complete = false
				result.missing = append(result.missing, job.span)
			} else {
				peeled.Query = ""
			}
			if weightCount > 0 && len(weighted) > 0 {
				weight := float64(weightCount) / float64(len(weighted))
				result.entries = append(result.entries, overviewEntries(weighted, job, weight)...)
			}
			result.peeled = append(result.peeled, peeled)
		}
	}
	return result
}

// overviewPeelAnchors picks the phrases of the templates that flood a sample, a few per service,
// until they cover most of it. owners maps each sample line to its template.
func overviewPeelAnchors(sample []lokiLine, job overviewJob) (map[string][]string, []*logpattern.Template) {
	serviceLabel := job.serviceLabel
	miner := logpattern.NewMiner()
	owners := make([]*logpattern.Template, len(sample))
	for i, entry := range overviewEntries(sample, job, 1) {
		owners[i] = miner.Add(entry)
	}
	templates := miner.Templates()
	sort.SliceStable(templates, func(i, j int) bool {
		a, c := templates[i], templates[j]
		if a.Seen[job.window] != c.Seen[job.window] {
			return a.Seen[job.window] > c.Seen[job.window]
		}
		return a.ID() < c.ID()
	})
	anchors := make(map[string][]string)
	anchorCount := 0
	covered := make([]bool, len(sample))
	coveredCount := 0
	for _, template := range templates {
		if anchorCount >= maxPeeled || float64(coveredCount) >= peelCoverage*float64(len(sample)) {
			break
		}
		anchor := template.Anchor()
		if template.Service == "" || anchor == "" || float64(template.Seen[job.window]) < 0.05*float64(len(sample)) {
			continue
		}
		newLines := 0
		for i, line := range sample {
			if !covered[i] && line.labels[serviceLabel] == template.Service && strings.Contains(line.line, anchor) {
				newLines++
			}
		}
		if newLines == 0 {
			continue
		}
		anchors[template.Service] = append(anchors[template.Service], anchor)
		anchorCount++
		for i, line := range sample {
			if !covered[i] && line.labels[serviceLabel] == template.Service && strings.Contains(line.line, anchor) {
				covered[i] = true
				coveredCount++
			}
		}
	}
	return anchors, owners
}

func overviewAnchorServices(anchors map[string][]string) []string {
	services := make([]string, 0, len(anchors))
	for service := range anchors {
		services = append(services, service)
	}
	sort.Strings(services)
	return services
}

// overviewRestQueries select the lines of a class that none of the anchors match: one query per
// anchored service, and one for every other service, which keeps all of its lines.
func overviewRestQueries(selector string, job overviewJob, anchors map[string][]string) []string {
	services := overviewAnchorServices(anchors)
	servicePatterns := make([]string, 0, len(services))
	restQueries := make([]string, 0, len(services)+1)
	for _, service := range services {
		narrowed := overviewServiceSelector(selector, job.serviceLabel, service)
		classQuery := narrowed + job.class.pipeline
		restQueries = append(restQueries, overviewFilters(narrowed, classQuery, anchors[service], ""))
		servicePatterns = append(servicePatterns, regexp.QuoteMeta(service))
	}
	// Other services must keep every phrase, including phrases that flood a peeled service.
	otherSelector := overviewSelectorMatcher(selector, job.serviceLabel+"!~"+strconv.Quote(strings.Join(servicePatterns, "|")))
	return append(restQueries, otherSelector+job.class.pipeline)
}

// overviewRareRest keeps a one-off line of a sampled class: the templates that flood the sample
// stay estimated from it, and every other line of the class is read whole. ok is false when the
// rest is too large to read, or a read fails; the caller then keeps the plain sample.
func overviewRareRest(ctx context.Context, m *Module, b *lokiBudget, selector string, job overviewJob, sample []lokiLine, physical int) ([]logpattern.Entry, bool) {
	anchors, _ := overviewPeelAnchors(sample, job)
	if len(anchors) == 0 {
		return nil, false
	}
	queries := overviewRestQueries(selector, job, anchors)
	counts := make([]int64, len(queries))
	var restTotal int64
	for i, query := range queries {
		count, err := b.count(ctx, m, query, job.span)
		if err != nil {
			return nil, false
		}
		counts[i] = count
		restTotal += count
		if restTotal > lowFullCap {
			return nil, false
		}
	}
	var entries []logpattern.Entry
	for i, query := range queries {
		if counts[i] == 0 {
			continue
		}
		// One line of headroom: a read that stops at its cap cannot prove it reached the end.
		lines, all, err := b.all(ctx, m, query, job.span, lowFullCap+1)
		if err != nil || !all {
			return nil, false
		}
		entries = append(entries, overviewEntries(lines, job, 1)...)
	}
	// The rest was read whole, so only the anchored lines of the sample stand for the others.
	var flood []lokiLine
	for _, line := range sample {
		for _, anchor := range anchors[line.labels[job.serviceLabel]] {
			if strings.Contains(line.line, anchor) {
				flood = append(flood, line)
				break
			}
		}
	}
	if floodTotal := job.count - restTotal; floodTotal > 0 && len(flood) > 0 {
		floodPhysical := float64(len(flood)) * float64(physical) / float64(len(sample))
		entries = append(entries, overviewEntries(flood, job, float64(floodTotal)/floodPhysical)...)
	}
	return entries, true
}

func overviewLevelFilter(levels map[string]bool) string {
	if len(levels) == 0 {
		return ""
	}
	alternatives := make([]string, 0, len(levels))
	normalized := make([]string, 0, len(levels))
	for level := range levels {
		// An inferred template level cannot select lines whose store label was unknown.
		canonical := logpattern.NormalizeLevel(level)
		if canonical == logpattern.LevelUnknown {
			return ""
		}
		alternatives = append(alternatives, level)
		normalized = append(normalized, canonical)
	}
	sort.Strings(alternatives)
	sort.Strings(normalized)
	return " | " + levelLabel + "=~" + strconv.Quote(strings.Join(alternatives, "|")) +
		" or (" + levelLabel + "!~" + strconv.Quote(severeLevels+"|"+lowLevels) + " and " + textLevelLabel + "=~" + textLevels(slices.Compact(normalized)...) + ")"
}

func overviewSelectorMatcher(selector, matcher string) string {
	inside := strings.TrimSpace(selector[1 : len(selector)-1])
	if inside != "" {
		inside += ", "
	}
	return "{" + inside + matcher + "}"
}

// overviewServiceSelector narrows the selector to one service, unless it already names exactly that service.
func overviewServiceSelector(selector, serviceLabel, service string) string {
	matcher := serviceLabel + "=" + strconv.Quote(service)
	if slices.Contains(overviewMatchers(selector), matcher) {
		return selector
	}
	return overviewSelectorMatcher(selector, matcher)
}

// overviewMatchers splits a selector accepted by overviewSelector into its matchers, without the
// spaces outside quotes.
func overviewMatchers(selector string) []string {
	var matchers []string
	var matcher strings.Builder
	quoted, escaped := false, false
	for _, ch := range selector[1 : len(selector)-1] {
		switch {
		case quoted:
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				quoted = false
			}
		case ch == '"':
			quoted = true
		case ch == ',':
			matchers = append(matchers, matcher.String())
			matcher.Reset()
			continue
		case unicode.IsSpace(ch):
			continue
		}
		matcher.WriteRune(ch)
	}
	return append(matchers, matcher.String())
}

func overviewTemplateQuery(selector, serviceLabel, service, anchor string, levels map[string]bool) string {
	query := selector
	if service != "" {
		query = overviewServiceSelector(selector, serviceLabel, service)
	}
	if anchor != "" {
		query += " |= " + strconv.Quote(anchor)
	}
	query += overviewLevelFilter(levels)
	return query
}

func overviewOutputSample(sample logpattern.Sample) overviewSample {
	return overviewSample{NS: strconv.FormatInt(sample.NS, 10), Line: truncateLogLine(sample.Raw, 2000)}
}
