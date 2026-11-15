package knowledge

import "unicode/utf8"

// sectionTokensMax is about how much of a section one hit returns: a section is what a person
// reads to act on a hit, and five of them still fit a tool result.
const sectionTokensMax = 1500

type sectionChunk struct {
	ordinal int
	content string
}

// sectionBody puts a section together around the chunk at ordinal hit: every chunk when they
// fit sectionTokensMax, otherwise the hit and its neighbours, one before and one after in turn.
// The hit chunk is always whole, however long.
func sectionBody(chunks []sectionChunk, hit int) SectionBody {
	at := -1
	for i, c := range chunks {
		if c.ordinal == hit {
			at = i
			break
		}
	}
	if at < 0 {
		return SectionBody{}
	}
	first, last := at, at
	body := SectionBody{Content: chunks[at].content, Chunks: len(chunks)}
	for {
		added := false
		if first > 0 {
			before := chunks[first-1].content
			if content := before + "\n\n" + body.Content; estimateTokens(content) <= sectionTokensMax {
				body.Content = content
				body.HitStart += utf8.RuneCountInString(before) + 2
				first--
				added = true
			}
		}
		if last+1 < len(chunks) {
			if content := body.Content + "\n\n" + chunks[last+1].content; estimateTokens(content) <= sectionTokensMax {
				body.Content = content
				last++
				added = true
			}
		}
		if !added {
			break
		}
	}
	body.HitEnd = body.HitStart + utf8.RuneCountInString(chunks[at].content)
	body.Truncated = first > 0 || last+1 < len(chunks)
	body.FirstOrdinal, body.LastOrdinal = chunks[first].ordinal, chunks[last].ordinal
	return body
}
