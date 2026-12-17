package postkit

import (
	"fmt"
	"strings"
	"unicode"
)

// NumberingMode controls how thread segments are labeled.
type NumberingMode string

const (
	NumberingNone   NumberingMode = "none"
	NumberingSuffix NumberingMode = "suffix" // e.g., " (1/3)"
	NumberingPrefix NumberingMode = "prefix" // e.g., "1/3 "
)

// ThreadOptions configures deterministic thread splitting.
type ThreadOptions struct {
	Provider     string
	MaxChars     int           // Optional explicit override; 0 uses provider's MaxChars
	Numbering    NumberingMode // none (default), suffix, or prefix
	PreserveURLs bool          // Keep URLs intact across split boundaries (default true when zero-initialized via NewThreadOptions)
}

// ThreadResult contains the ordered thread segments and per-segment counts.
type ThreadResult struct {
	Provider string        `json:"provider"`
	Segments []string      `json:"segments"`
	Counts   []CountResult `json:"counts"`
	Total    int           `json:"total"`
}

// SplitThread deterministically splits text into platform-compliant segments
// along explicit breaks (`---`), paragraph boundaries, sentence boundaries, and
// word boundaries while preserving URLs and applying optional numbering.
func SplitThread(text string, opts ThreadOptions) ThreadResult {
	provider := NormalizeProvider(opts.Provider)
	if provider == "" {
		provider = "x_byok"
	}
	rule, ok := GetPlatformRule(provider)
	limit := opts.MaxChars
	if limit <= 0 {
		if ok {
			limit = rule.MaxChars
		} else {
			limit = 280
		}
	}
	if opts.Numbering == "" {
		opts.Numbering = NumberingNone
	}

	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.TrimSpace(normalized)
	if normalized == "" {
		return ThreadResult{Provider: provider}
	}

	// If single segment fits without numbering, return immediately.
	if opts.Numbering == NumberingNone && measureForThread(provider, limit, normalized) <= limit {
		c := countWithLimit(provider, limit, normalized)
		return ThreadResult{
			Provider: provider,
			Segments: []string{normalized},
			Counts:   []CountResult{c},
			Total:    1,
		}
	}

	// Split by explicit manual separator "\n---\n" first.
	manualChunks := splitManualSeparators(normalized)
	if len(manualChunks) == 1 && measureForThread(provider, limit, manualChunks[0]) <= limit {
		seg := manualChunks[0]
		if opts.Numbering != NumberingNone {
			// Single post does not need 1/1 numbering unless split into >=2.
			c := countWithLimit(provider, limit, seg)
			return ThreadResult{
				Provider: provider,
				Segments: []string{seg},
				Counts:   []CountResult{c},
				Total:    1,
			}
		}
	}

	// Two-pass fixed-point sizing so numbering labels (" (12/12)") never push a segment over limit.
	reserve := 0
	var segments []string
	for pass := 0; pass < 4; pass++ {
		budget := limit - reserve
		if budget < 20 {
			budget = limit / 2
			if budget < 1 {
				budget = 1
			}
		}
		var rawSegs []string
		for _, chunk := range manualChunks {
			parts := splitChunkToBudget(chunk, provider, limit, budget)
			rawSegs = append(rawSegs, parts...)
		}
		if len(rawSegs) <= 1 || opts.Numbering == NumberingNone {
			segments = rawSegs
			break
		}

		maxLabel := maxNumberingOverhead(opts.Numbering, len(rawSegs))
		if maxLabel > reserve {
			reserve = maxLabel
			continue
		}

		numbered := applyNumbering(rawSegs, opts.Numbering)
		allFit := true
		for _, s := range numbered {
			if measureForThread(provider, limit, s) > limit {
				allFit = false
				break
			}
		}
		if allFit {
			segments = numbered
			break
		}
		reserve += 2
	}

	if len(segments) == 0 {
		segments = []string{normalized}
	}

	counts := make([]CountResult, len(segments))
	for i, s := range segments {
		counts[i] = countWithLimit(provider, limit, s)
	}
	return ThreadResult{
		Provider: provider,
		Segments: segments,
		Counts:   counts,
		Total:    len(segments),
	}
}

func maxNumberingOverhead(mode NumberingMode, total int) int {
	switch mode {
	case NumberingSuffix:
		return len(fmt.Sprintf(" (%d/%d)", total, total))
	case NumberingPrefix:
		return len(fmt.Sprintf("%d/%d ", total, total))
	default:
		return 0
	}
}

func applyNumbering(segs []string, mode NumberingMode) []string {
	if len(segs) <= 1 || mode == NumberingNone {
		return segs
	}
	total := len(segs)
	out := make([]string, total)
	for i, s := range segs {
		switch mode {
		case NumberingSuffix:
			out[i] = fmt.Sprintf("%s (%d/%d)", s, i+1, total)
		case NumberingPrefix:
			out[i] = fmt.Sprintf("%d/%d %s", i+1, total, s)
		default:
			out[i] = s
		}
	}
	return out
}

func countWithLimit(provider string, limit int, text string) CountResult {
	res := CountCharacters(provider, text)
	if limit > 0 && res.Limit != limit {
		res.Limit = limit
		res.Remaining = limit - res.Count
		res.OverBy = 0
		if res.Remaining < 0 {
			res.OverBy = -res.Remaining
			res.Remaining = 0
		}
		res.Valid = res.Count <= limit
	}
	return res
}

func measureForThread(provider string, limit int, text string) int {
	return countWithLimit(provider, limit, text).Count
}

func splitManualSeparators(text string) []string {
	lines := strings.Split(text, "\n")
	var chunks []string
	var cur []string
	for _, line := range lines {
		if strings.TrimSpace(line) == "---" {
			joined := strings.TrimSpace(strings.Join(cur, "\n"))
			if joined != "" {
				chunks = append(chunks, joined)
			}
			cur = nil
			continue
		}
		cur = append(cur, line)
	}
	if joined := strings.TrimSpace(strings.Join(cur, "\n")); joined != "" {
		chunks = append(chunks, joined)
	}
	if len(chunks) == 0 {
		return []string{text}
	}
	return chunks
}

func splitChunkToBudget(chunk, provider string, limit, budget int) []string {
	if measureForThread(provider, limit, chunk) <= budget {
		return []string{chunk}
	}

	paragraphs := splitParagraphs(chunk)
	var out []string
	var cur strings.Builder

	flush := func() {
		s := strings.TrimSpace(cur.String())
		if s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}

	for _, p := range paragraphs {
		if measureForThread(provider, limit, p) <= budget {
			if cur.Len() == 0 {
				cur.WriteString(p)
				continue
			}
			candidate := cur.String() + "\n\n" + p
			if measureForThread(provider, limit, candidate) <= budget {
				cur.WriteString("\n\n")
				cur.WriteString(p)
			} else {
				flush()
				cur.WriteString(p)
			}
			continue
		}

		// Paragraph exceeds budget: flush current buffer, then split by sentences.
		flush()
		sentences := splitSentences(p)
		for _, sent := range sentences {
			if measureForThread(provider, limit, sent) <= budget {
				if cur.Len() == 0 {
					cur.WriteString(sent)
					continue
				}
				candidate := cur.String() + " " + sent
				if measureForThread(provider, limit, candidate) <= budget {
					cur.WriteByte(' ')
					cur.WriteString(sent)
				} else {
					flush()
					cur.WriteString(sent)
				}
				continue
			}

			// Single sentence exceeds budget: split by words while keeping URLs atomic.
			flush()
			words := splitTokensPreservingURLs(sent)
			for _, tok := range words {
				if measureForThread(provider, limit, tok) <= budget {
					if cur.Len() == 0 {
						cur.WriteString(tok)
						continue
					}
					candidate := cur.String() + " " + tok
					if measureForThread(provider, limit, candidate) <= budget {
						cur.WriteByte(' ')
						cur.WriteString(tok)
					} else {
						flush()
						cur.WriteString(tok)
					}
					continue
				}

				// Single huge token exceeds budget: keep URLs intact if possible; otherwise split graphemes.
				flush()
				if strings.HasPrefix(tok, "http://") || strings.HasPrefix(tok, "https://") {
					// Even if a URL alone > budget (unlikely with 23-char counting, possible on Bluesky 300-char if URL > 300),
					// preserve URL as its own segment unless impossible.
					out = append(out, tok)
				} else {
					parts := hardSplitGraphemes(tok, provider, limit, budget)
					out = append(out, parts...)
				}
			}
			flush()
		}
		flush()
	}
	flush()
	return out
}

func splitParagraphs(s string) []string {
	raw := strings.Split(s, "\n\n")
	var out []string
	for _, p := range raw {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func splitSentences(s string) []string {
	urlSpans := extractURLSpans(s)
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if isInsideSpan(i, urlSpans) {
			continue
		}
		b := s[i]
		if b == '\n' {
			part := strings.TrimSpace(s[start:i])
			if part != "" {
				out = append(out, part)
			}
			start = i + 1
			continue
		}
		if b == '.' || b == '!' || b == '?' {
			if i+1 < len(s) && unicode.IsSpace(rune(s[i+1])) {
				// Avoid splitting common abbreviations/decimals like "v1.2" (checked because i+1 is space) or "e.g. ".
				part := strings.TrimSpace(s[start : i+1])
				if part != "" {
					out = append(out, part)
				}
				start = i + 1
			}
		}
	}
	if tail := strings.TrimSpace(s[start:]); tail != "" {
		out = append(out, tail)
	}
	return out
}

func isInsideSpan(idx int, spans []textSpan) bool {
	for _, sp := range spans {
		if idx >= sp.start && idx < sp.end {
			return true
		}
	}
	return false
}

func splitTokensPreservingURLs(s string) []string {
	return strings.Fields(s)
}

func hardSplitGraphemes(tok, provider string, limit, budget int) []string {
	graphemes := SplitGraphemes(tok)
	var out []string
	var cur strings.Builder
	for _, g := range graphemes {
		if cur.Len() > 0 && measureForThread(provider, limit, cur.String()+g) > budget {
			out = append(out, cur.String())
			cur.Reset()
		}
		cur.WriteString(g)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}
