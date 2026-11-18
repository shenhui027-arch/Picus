package knowledge

import (
	"crypto/sha256"
	"strconv"
	"strings"
	"unicode"
)

const (
	// inputVersion is how the text sent to the embedding model for a chunk is put together
	// (embedInput). Changing embedInput means raising it: every space records the version it was
	// filled with, and a space of an older version is replaced by a new one (see reconcileSpaces).
	inputVersion = 1
	// chunkerVersion is the version of the chunking rules. Changing how files are cut into chunks
	// (chunk.go) means raising it: documents cut by older rules are cut again in the background.
	chunkerVersion = 3
	// PDF extraction can change independently of the other formats.
	pdfChunkerVersion = chunkerVersion + 1

	headingSeparator = " › "
)

// headingPaths gives each chunk the chain of headings above it and its own heading, outermost
// first, joined by headingSeparator. A Markdown heading's level decides what it nests under; a
// chunk without a level (text, PDF pages) has its own heading only, and so does a code chunk, whose
// heading is already its symbol path ("Server › Start"; empty when cut by lines). Line numbers are
// left out: they shift with every edit above a chunk, which would make it look new. The document
// title is not part of it (embedInput puts the title, a file's path, first), nor is a level-1
// heading that repeats the title.
func headingPaths(title string, chunks []chunk) []string {
	paths := make([]string, len(chunks))
	var stack []chunk // the open headings, by increasing level
	for i, c := range chunks {
		if c.level == 0 {
			paths[i] = c.heading
			continue
		}
		for len(stack) > 0 && stack[len(stack)-1].level >= c.level {
			stack = stack[:len(stack)-1]
		}
		stack = append(stack, c)
		var parts []string
		for _, h := range stack {
			if h.heading != "" && !(h.level == 1 && h.heading == title) {
				parts = append(parts, h.heading)
			}
		}
		paths[i] = fitHeadingPath(title, strings.Join(parts, headingSeparator))
	}
	return paths
}

func finishChunks(title string, chunks []chunk) []chunk {
	for i, path := range headingPaths(title, chunks) {
		chunks[i].headingPath = path
	}
	out := chunks[:0]
	for i, c := range chunks {
		// The empty parent is needed above to build paths, but contributes no searchable body.
		if c.content == "" && c.section >= 0 && i+1 < len(chunks) && chunks[i+1].level > c.level {
			continue
		}
		out = append(out, c)
	}
	return out
}

// embedInput is the text sent to the embedding model for a chunk: the document title and the
// heading path on the first line, then the chunk's text. A chunk's text alone often names neither
// the system nor the topic (「4.1 DiskPressure」 says nothing of Kubernetes); the line above does.
func embedInput(title, headingPath, content string) string {
	head := title
	if headingPath != "" {
		head += headingSeparator + headingPath
	}
	return head + "\n\n" + content
}

// embedKey addresses a chunk's vector: the sha256 of the input version and the input. A chunk with
// no text of its own (a heading with sub-headings under it) is not embedded: nil.
func embedKey(title, headingPath, content string) []byte {
	if strings.TrimSpace(content) == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(strconv.Itoa(inputVersion) + "\x00" + embedInput(title, headingPath, content)))
	return sum[:]
}

// estimateTokens is a rough token count for multilingual tokenizers: a CJK character is about one
// token, a run of other letters or digits max(1.3, length/4), other punctuation about half. It only
// decides where an input too long for the model is cut and how requests are packed; the service
// counts the real tokens.
func estimateTokens(s string) int {
	n, wordLength := 0.0, 0
	for _, r := range s {
		if !isCJK(r) && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			wordLength++
			continue
		}
		if wordLength > 0 {
			n += max(1.3, float64(wordLength)/4)
			wordLength = 0
		}
		switch {
		case isCJK(r):
			n++
		case !unicode.IsSpace(r):
			n += 0.5
		}
	}
	if wordLength > 0 {
		n += max(1.3, float64(wordLength)/4)
	}
	return int(n + 0.5)
}

// tokenUpperBound keeps dense inputs from silently exceeding a service's input limit. ASCII
// weighs 0.85 (base64 measured about 0.82 tokens/rune, code 0.35, English 0.25), other BMP runes
// weigh 1 (Chinese measured about 0.75), and non-BMP runes weigh 2. Integer hundredths round up.
// The largest ordinary chunk, 1500 Chinese characters or a 2000-ASCII-rune code line (1700) with a
// usual title and heading path, stays under llm.MinEmbeddingInputTokens (1800), the floor a service
// must take at save. Heavier inputs (emoji, very long heading paths) can exceed a service's limit
// and are then refused as too long, visibly, rather than cut.
func tokenUpperBound(s string) int {
	n := 0
	for _, r := range s {
		switch {
		case r < 0x80:
			n += 85
		case r <= 0xffff:
			n += 100
		default:
			n += 200
		}
	}
	return max(estimateTokens(s), (n+99)/100)
}

// fitInput cuts an input to about maxTokens and reports whether it had to.
func fitInput(input string, maxTokens int) (string, bool) {
	if estimateTokens(input) <= maxTokens {
		return input, false
	}
	runes := []rune(input)
	lo, hi := 0, len(runes) // the longest prefix that fits, by bisection
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if estimateTokens(string(runes[:mid])) <= maxTokens {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return string(runes[:lo]), true
}
