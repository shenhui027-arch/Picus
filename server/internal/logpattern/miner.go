package logpattern

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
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

type streamState struct {
	lines       int
	templates   int
	givenUp     bool
	buckets     []bucketKey
	unmerged    Unmerged
	sampleSet   bool
	sampleFault bool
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
	if stream.givenUp {
		stream.unmerged.Count[e.Window] += weight
		stream.keepSample(Sample{NS: e.NS, Raw: e.Raw}, e.Window == Fault)
		return nil
	}
	tokens := parse(e.Raw)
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
		for i, token := range candidate.Tokens {
			if content(token) {
				templateContent++
				if content(tokens[i]) && token.Text == tokens[i].Text {
					equal++
				}
			}
		}
		denominator := max(lineContent, templateContent, 1)
		similarity := float64(equal) / float64(denominator)
		if similarity > bestSimilarity {
			best, bestSimilarity = candidate, similarity
		}
	}
	if best != nil && bestSimilarity >= SimilarityThreshold {
		for i := range best.Tokens {
			if best.Tokens[i].Text != tokens[i].Text {
				best.Tokens[i].Text = Wildcard
				best.Tokens[i].Wild = true
			}
		}
	} else {
		best = &Template{
			Tokens:  append([]Token(nil), tokens...),
			Service: e.Service,
			Level:   level,
		}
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
		m.state.givenUp = append(m.state.givenUp, stream)
		kept := m.state.ordered[:0]
		for _, template := range m.state.ordered {
			if template.Service != key.service || template.Level != key.level {
				kept = append(kept, template)
				continue
			}
			for w := range template.Count {
				stream.unmerged.Count[w] += template.Count[w]
			}
			if len(template.Samples) > 0 {
				stream.keepSample(template.Samples[0], template.Seen[Fault] > 0)
			}
		}
		clear(m.state.ordered[len(kept):])
		m.state.ordered = kept
		for _, bucket := range stream.buckets {
			delete(m.state.buckets, bucket)
		}
		stream.buckets = nil
		return nil
	}
	return best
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
		result = append(result, stream.unmerged)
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
			hasContent = hasContent || content(token)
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
