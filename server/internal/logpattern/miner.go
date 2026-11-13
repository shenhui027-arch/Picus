package logpattern

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
	"unicode"
)

type streamKey struct {
	service string
	level   string
}

type bucketKey struct {
	streamKey
	length int
	first  string
}

type lineSignature struct {
	length int
	first  [3]string
}

type pendingLine struct {
	// Keep the per-window Seen and Count with the raw line so baseline evidence survives filing.
	template *Template
	order    int
}

const maxPendingSignatures = 20000

type streamState struct {
	lines       int
	templates   int
	givenUp     bool
	buckets     []bucketKey
	unmerged    Unmerged
	sampleSet   bool
	sampleFault bool
	registered  map[lineSignature]*Template
	pending     map[lineSignature]pendingLine
	excluded    map[lineSignature]bool
	nextPending int
}

type minerState struct {
	ordered []*Template
	buckets map[bucketKey][]*Template
	streams map[streamKey]*streamState
	givenUp []*streamState
}

func newMiner() *Miner {
	return &Miner{state: minerState{
		buckets: make(map[bucketKey][]*Template),
		streams: make(map[streamKey]*streamState),
	}}
}

func (m *Miner) add(e Entry) *Template {
	if m.state.streams == nil {
		m.state.streams = make(map[streamKey]*streamState)
		m.state.buckets = make(map[bucketKey][]*Template)
	}
	weight := e.Weight
	if weight == 0 {
		weight = 1
	}
	level := normalizeLevel(e.Level)
	if level == LevelUnknown {
		level = inferLevel(e.Raw)
	}
	key := streamKey{service: e.Service, level: level}
	stream := m.state.streams[key]
	if stream == nil {
		stream = &streamState{unmerged: Unmerged{Service: e.Service, Level: level}}
		m.state.streams[key] = stream
	}
	stream.lines++
	tokens := parse(e.Raw)
	signature := signatureOf(tokens)
	if e.Window == Baseline && (Severe(level) || level == LevelUnknown) {
		// Preserve original baseline signatures even if merging later masks their words.
		if stream.excluded == nil {
			stream.excluded = make(map[lineSignature]bool)
		}
		stream.excluded[signature] = true
	}
	if stream.givenUp {
		if kept := stream.registered[signature]; kept != nil && len(kept.Tokens) == len(tokens) {
			joinTokens(kept, tokens)
			updateTemplate(kept, e, weight)
			return kept
		}
		line := newTemplate(e, level, tokens)
		updateTemplate(line, e, weight)
		return m.fileSingleton(stream, signature, line)
	}
	bucket := bucketKey{streamKey: key, length: len(tokens)}
	lineContent := 0
	for _, token := range tokens {
		if content(token) {
			if lineContent == 0 {
				bucket.first = token.Text
			}
			lineContent++
		}
	}
	var best *Template
	bestSimilarity := -1.0
	for _, candidate := range m.state.buckets[bucket] {
		equal, templateContent := 0, 0
		codesAgree := true
		for i, token := range candidate.Tokens {
			// A status or short code is evidence, even when a long shared prefix would
			// otherwise meet the similarity threshold without it.
			if (numericConstant(token) || numericConstant(tokens[i])) &&
				(token.Wild != tokens[i].Wild || token.Text != tokens[i].Text) {
				codesAgree = false
				break
			}
			if content(token) {
				templateContent++
				if content(tokens[i]) && token.Text == tokens[i].Text {
					equal++
				}
			}
		}
		if !codesAgree {
			continue
		}
		denominator := max(lineContent, templateContent, 1)
		similarity := float64(equal) / float64(denominator)
		if similarity > bestSimilarity {
			best, bestSimilarity = candidate, similarity
		}
	}
	if best != nil && bestSimilarity >= SimilarityThreshold {
		joinTokens(best, tokens)
	} else {
		best = newTemplate(e, level, tokens)
		if _, exists := m.state.buckets[bucket]; !exists {
			stream.buckets = append(stream.buckets, bucket)
		}
		m.state.buckets[bucket] = append(m.state.buckets[bucket], best)
		m.state.ordered = append(m.state.ordered, best)
		stream.templates++
	}
	updateTemplate(best, e, weight)
	if stream.templates > MaxTemplatesPerStream ||
		stream.lines >= UnmergeableMinLines && float64(stream.templates) > UnmergeableShare*float64(stream.lines) {
		stream.givenUp = true
		stream.registered = make(map[lineSignature]*Template)
		stream.pending = make(map[lineSignature]pendingLine)
		m.state.givenUp = append(m.state.givenUp, stream)
		kept := m.state.ordered[:0]
		var singletons []*Template
		var current *Template
		for _, template := range m.state.ordered {
			if template.Service != key.service || template.Level != key.level {
				kept = append(kept, template)
				continue
			}
			if template.Seen[Baseline]+template.Seen[Fault] >= 2 {
				kept = append(kept, template)
				signature := signatureOf(template.Tokens)
				if stream.registered[signature] == nil {
					stream.registered[signature] = template
				}
				if template == best {
					current = template
				}
			} else {
				singletons = append(singletons, template)
			}
		}
		clear(m.state.ordered[len(kept):])
		m.state.ordered = kept
		for _, singleton := range singletons {
			promoted := m.fileSingleton(stream, signatureOf(singleton.Tokens), singleton)
			if singleton == best {
				current = promoted
			}
		}
		for _, bucket := range stream.buckets {
			delete(m.state.buckets, bucket)
		}
		stream.buckets = nil
		return current
	}
	return best
}

func newTemplate(e Entry, level string, tokens []Token) *Template {
	first := e.Raw
	if i := strings.IndexAny(first, "\r\n"); i >= 0 {
		first = first[:i]
	}
	return &Template{
		Tokens:  append([]Token(nil), tokens...),
		Service: e.Service,
		Level:   level,
		Suspect: level == LevelUnknown && Suspect(first),
	}
}

func signatureOf(tokens []Token) lineSignature {
	signature := lineSignature{length: len(tokens)}
	n := 0
	for _, token := range tokens {
		if content(token) {
			signature.first[n] = token.Text
			n++
			if n == len(signature.first) {
				break
			}
		}
	}
	return signature
}

func joinTokens(template *Template, tokens []Token) {
	for i := range template.Tokens {
		if template.Tokens[i].Text != tokens[i].Text {
			template.Tokens[i].Text = Wildcard
			template.Tokens[i].Wild = true
		}
	}
}

func (m *Miner) fileSingleton(stream *streamState, signature lineSignature, line *Template) *Template {
	if pending, ok := stream.pending[signature]; ok {
		delete(stream.pending, signature)
		// Allocate at promotion so an earlier Add result for a removed singleton stays
		// unchanged while the recurring template gets its own position and storage.
		promoted := new(Template)
		*promoted = *pending.template
		promoted.Tokens = append([]Token(nil), pending.template.Tokens...)
		promoted.Samples = append([]Sample(nil), pending.template.Samples...)
		joinTokens(promoted, line.Tokens)
		// Replaying the singleton preserves the pending line's first-seen classification and
		// the usual fault-window preference for timestamps and samples.
		window := Baseline
		if line.Seen[Fault] > 0 {
			window = Fault
		}
		sample := line.Samples[0]
		updateTemplate(promoted, Entry{NS: sample.NS, Raw: sample.Raw, Window: window}, line.Count[window])
		if stream.registered[signature] == nil {
			stream.registered[signature] = promoted
		}
		m.state.ordered = append(m.state.ordered, promoted)
		return promoted
	}
	if len(stream.pending) < maxPendingSignatures {
		stream.pending[signature] = pendingLine{template: line, order: stream.nextPending}
		stream.nextPending++
		return nil
	}
	for w := range line.Count {
		stream.unmerged.Count[w] += line.Count[w]
	}
	// A freed pending slot must not turn a previously counted signature into a new single.
	if Severe(line.Level) || line.Level == LevelUnknown {
		if stream.excluded == nil {
			stream.excluded = make(map[lineSignature]bool)
		}
		stream.excluded[signature] = true
	}
	stream.keepSample(line.Samples[0], line.Seen[Fault] > 0)
	return nil
}

func updateTemplate(template *Template, e Entry, weight float64) {
	w := e.Window
	if w == Fault || template.Seen[Fault] == 0 {
		first := template.Seen[w] == 0
		if first {
			template.FirstNS, template.LastNS = e.NS, e.NS
			template.Samples = nil
		} else {
			template.FirstNS = min(template.FirstNS, e.NS)
			template.LastNS = max(template.LastNS, e.NS)
		}
		template.Samples = keepSamples(template.Samples, Sample{NS: e.NS, Raw: e.Raw})
	}
	template.Count[w] += weight
	template.Seen[w]++
	if weight != 1 {
		template.Estimated[w] = true
	}
}

func keepSamples(samples []Sample, sample Sample) []Sample {
	samples = append(samples, sample)
	sort.SliceStable(samples, func(i, j int) bool { return samples[i].NS < samples[j].NS })
	if len(samples) > MaxSamples {
		// Keep the oldest interior sample so arrival order cannot displace both extremes.
		samples[MaxSamples-1] = samples[len(samples)-1]
		samples = samples[:MaxSamples]
	}
	return samples
}

func (s *streamState) keepSample(sample Sample, fault bool) {
	if !s.sampleSet || fault && !s.sampleFault {
		s.unmerged.Sample = sample
		s.sampleSet = true
		s.sampleFault = fault
	}
}

func (m *Miner) templates() []*Template {
	return append([]*Template(nil), m.state.ordered...)
}

func (m *Miner) unmerged() []Unmerged {
	if len(m.state.givenUp) == 0 {
		return nil
	}
	result := make([]Unmerged, 0, len(m.state.givenUp))
	for _, stream := range m.state.givenUp {
		// Filing order makes floating-point sums and sample selection independent of map order.
		pending := make([]pendingLine, 0, len(stream.pending))
		for _, line := range stream.pending {
			pending = append(pending, line)
		}
		sort.Slice(pending, func(i, j int) bool { return pending[i].order < pending[j].order })
		remaining := *stream
		remaining.unmerged.Singles = nil
		for _, line := range pending {
			for w := range line.template.Count {
				remaining.unmerged.Count[w] += line.template.Count[w]
			}
			remaining.keepSample(line.template.Samples[0], line.template.Seen[Fault] > 0)
		}
		if Severe(stream.unmerged.Level) || stream.unmerged.Level == LevelUnknown {
			type candidate struct {
				sample  Sample
				suspect bool
			}
			var candidates []candidate
			for signature, line := range stream.pending {
				template := line.template
				if template.Seen[Fault] != 1 || template.Count[Fault] != 1 ||
					template.Seen[Baseline] != 0 || template.Count[Baseline] != 0 ||
					stream.excluded[signature] {
					continue
				}
				sample := template.Samples[0]
				suspect := Suspect(sample.Raw)
				if stream.unmerged.Level == LevelUnknown && !suspect {
					continue
				}
				candidates = append(candidates, candidate{sample: sample, suspect: suspect})
			}
			sort.Slice(candidates, func(i, j int) bool {
				a, b := candidates[i], candidates[j]
				if a.suspect != b.suspect {
					return a.suspect
				}
				if a.sample.NS != b.sample.NS {
					return a.sample.NS < b.sample.NS
				}
				return a.sample.Raw < b.sample.Raw
			})
			for _, candidate := range candidates[:min(len(candidates), MaxSingles)] {
				remaining.unmerged.Singles = append(remaining.unmerged.Singles, candidate.sample)
			}
		}
		result = append(result, remaining.unmerged)
	}
	return result
}

func templateID(t *Template) string {
	sum := sha256.Sum256([]byte(t.Service + "\x00" + t.Level + "\x00" + display(t.Tokens)))
	return "T-" + hex.EncodeToString(sum[:3])
}

func templateAnchor(t *Template) string {
	if len(t.Samples) == 0 {
		return ""
	}
	best := ""
	for start, token := range t.Tokens {
		if token.Wild {
			continue
		}
		var run strings.Builder
		hasContent := false
		for end := start; end < len(t.Tokens) && !t.Tokens[end].Wild; end++ {
			token := t.Tokens[end]
			if strings.ContainsAny(token.Text, "\"`\\\r\n") {
				break
			}
			if end > start && !token.Glue {
				run.WriteByte(' ')
			}
			run.WriteString(token.Text)
			hasContent = hasContent || strings.IndexFunc(token.Text, unicode.IsLetter) >= 0
			if run.Len() < 6 || run.Len() <= len(best) || !hasContent {
				continue
			}
			candidate := run.String()
			present := true
			for _, sample := range t.Samples {
				if !strings.Contains(sample.Raw, candidate) {
					present = false
					break
				}
			}
			if present {
				best = candidate
			}
		}
	}
	return best
}
