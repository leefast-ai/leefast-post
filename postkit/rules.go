package postkit

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// CountUnit describes how a platform measures text length.
type CountUnit string

const (
	UnitWeightedChars CountUnit = "weighted_chars"
	UnitGraphemes     CountUnit = "graphemes"
	UnitRunes         CountUnit = "runes"
)

// PlatformRule defines publishing limits and media constraints for a provider.
type PlatformRule struct {
	Provider            string    `json:"provider"`
	DisplayName         string    `json:"display_name"`
	MaxChars            int       `json:"max_chars"`
	Unit                CountUnit `json:"unit"`
	URLCountWeight      int       `json:"url_count_weight"` // e.g., 23 for X (t.co) and Mastodon; 0 means literal URL length
	SupportsThreads     bool      `json:"supports_threads"`
	SupportsMedia       bool      `json:"supports_media"`
	RequiresMedia       bool      `json:"requires_media"`
	MaxImages           int       `json:"max_images"`
	MaxImageBytes       int64     `json:"max_image_bytes"`
	MaxGIFBytes         int64     `json:"max_gif_bytes"`
	MaxVideoBytes       int64     `json:"max_video_bytes"`
	MaxVideoDurationSec float64   `json:"max_video_duration_sec"`
	MaxHashtagsAdvice   int       `json:"max_hashtags_advice"`
}

// CountResult reports character/grapheme usage against a platform's limit.
type CountResult struct {
	Provider  string    `json:"provider"`
	Count     int       `json:"count"`
	Limit     int       `json:"limit"`
	Remaining int       `json:"remaining"`
	OverBy    int       `json:"over_by"`
	Valid     bool      `json:"valid"`
	Unit      CountUnit `json:"unit"`
	URLCount  int       `json:"url_count"`
	URLs      []string  `json:"urls,omitempty"`
}

// BlueskyFacetType identifies an AT Protocol rich-text facet feature.
type BlueskyFacetType string

const (
	FacetLink    BlueskyFacetType = "link"
	FacetMention BlueskyFacetType = "mention"
	FacetTag     BlueskyFacetType = "tag"
)

// BlueskyFacet represents a UTF-8 byte-offset rich-text annotation for Bluesky.
type BlueskyFacet struct {
	ByteStart int              `json:"byte_start"`
	ByteEnd   int              `json:"byte_end"`
	Type      BlueskyFacetType `json:"type"`
	Value     string           `json:"value"`
}

var platformRules = map[string]PlatformRule{
	"x_byok": {
		Provider:            "x_byok",
		DisplayName:         "X (BYOK)",
		MaxChars:            280,
		Unit:                UnitWeightedChars,
		URLCountWeight:      23,
		SupportsThreads:     true,
		SupportsMedia:       true,
		MaxImages:           4,
		MaxImageBytes:       5 << 20,
		MaxGIFBytes:         15 << 20,
		MaxVideoBytes:       512 << 20,
		MaxVideoDurationSec: 140,
		MaxHashtagsAdvice:   3,
	},
	"x_managed": {
		Provider:            "x_managed",
		DisplayName:         "X",
		MaxChars:            280,
		Unit:                UnitWeightedChars,
		URLCountWeight:      23,
		SupportsThreads:     true,
		SupportsMedia:       true,
		MaxImages:           4,
		MaxImageBytes:       5 << 20,
		MaxGIFBytes:         15 << 20,
		MaxVideoBytes:       512 << 20,
		MaxVideoDurationSec: 140,
		MaxHashtagsAdvice:   3,
	},
	"bluesky": {
		Provider:            "bluesky",
		DisplayName:         "Bluesky",
		MaxChars:            300,
		Unit:                UnitGraphemes,
		URLCountWeight:      0,
		SupportsThreads:     true,
		SupportsMedia:       true,
		MaxImages:           4,
		MaxImageBytes:       1 << 20,
		MaxGIFBytes:         1 << 20,
		MaxVideoBytes:       50 << 20,
		MaxVideoDurationSec: 60,
		MaxHashtagsAdvice:   5,
	},
	"mastodon": {
		Provider:            "mastodon",
		DisplayName:         "Mastodon",
		MaxChars:            500,
		Unit:                UnitRunes,
		URLCountWeight:      23,
		SupportsThreads:     true,
		SupportsMedia:       true,
		MaxImages:           4,
		MaxImageBytes:       16 << 20,
		MaxGIFBytes:         16 << 20,
		MaxVideoBytes:       99 << 20,
		MaxVideoDurationSec: 300,
		MaxHashtagsAdvice:   5,
	},
	"threads": {
		Provider:            "threads",
		DisplayName:         "Threads",
		MaxChars:            500,
		Unit:                UnitRunes,
		SupportsThreads:     true,
		SupportsMedia:       true,
		MaxImages:           10,
		MaxImageBytes:       8 << 20,
		MaxGIFBytes:         8 << 20,
		MaxVideoBytes:       1 << 30,
		MaxVideoDurationSec: 300,
		MaxHashtagsAdvice:   5,
	},
	"linkedin_personal": {
		Provider:            "linkedin_personal",
		DisplayName:         "LinkedIn",
		MaxChars:            3000,
		Unit:                UnitRunes,
		SupportsThreads:     false,
		SupportsMedia:       true,
		MaxImages:           9,
		MaxImageBytes:       8 << 20,
		MaxGIFBytes:         8 << 20,
		MaxVideoBytes:       200 << 20,
		MaxVideoDurationSec: 600,
		MaxHashtagsAdvice:   5,
	},
	"linkedin_company": {
		Provider:            "linkedin_company",
		DisplayName:         "LinkedIn Company",
		MaxChars:            3000,
		Unit:                UnitRunes,
		SupportsThreads:     false,
		SupportsMedia:       true,
		MaxImages:           9,
		MaxImageBytes:       8 << 20,
		MaxGIFBytes:         8 << 20,
		MaxVideoBytes:       200 << 20,
		MaxVideoDurationSec: 600,
		MaxHashtagsAdvice:   5,
	},
	"tiktok": {
		Provider:            "tiktok",
		DisplayName:         "TikTok",
		MaxChars:            2200,
		Unit:                UnitRunes,
		SupportsThreads:     false,
		SupportsMedia:       true,
		RequiresMedia:       true,
		MaxImages:           35,
		MaxImageBytes:       20 << 20,
		MaxVideoBytes:       512 << 20,
		MaxVideoDurationSec: 600,
		MaxHashtagsAdvice:   10,
	},
	"youtube": {
		Provider:            "youtube",
		DisplayName:         "YouTube",
		MaxChars:            5000,
		Unit:                UnitRunes,
		SupportsThreads:     false,
		SupportsMedia:       true,
		RequiresMedia:       true,
		MaxVideoBytes:       2 << 30,
		MaxVideoDurationSec: 43200,
		MaxHashtagsAdvice:   15,
	},
	"discord": {
		Provider:          "discord",
		DisplayName:       "Discord",
		MaxChars:          2000,
		Unit:              UnitRunes,
		SupportsThreads:   true,
		SupportsMedia:     true,
		MaxImages:         10,
		MaxImageBytes:     25 << 20,
		MaxGIFBytes:       25 << 20,
		MaxVideoBytes:     25 << 20,
		MaxHashtagsAdvice: 10,
	},
	"slack": {
		Provider:          "slack",
		DisplayName:       "Slack",
		MaxChars:          4000,
		Unit:              UnitRunes,
		SupportsThreads:   true,
		SupportsMedia:     true,
		MaxImages:         10,
		MaxImageBytes:     20 << 20,
		MaxHashtagsAdvice: 10,
	},
	"telegram": {
		Provider:            "telegram",
		DisplayName:         "Telegram",
		MaxChars:            4096,
		Unit:                UnitRunes,
		SupportsThreads:     true,
		SupportsMedia:       true,
		MaxImages:           10,
		MaxImageBytes:       10 << 20,
		MaxGIFBytes:         50 << 20,
		MaxVideoBytes:       50 << 20,
		MaxVideoDurationSec: 600,
		MaxHashtagsAdvice:   10,
	},
	"devto": {
		Provider:          "devto",
		DisplayName:       "Dev.to",
		MaxChars:          100000,
		Unit:              UnitRunes,
		SupportsMedia:     true,
		MaxHashtagsAdvice: 4,
	},
	"hashnode": {
		Provider:          "hashnode",
		DisplayName:       "Hashnode",
		MaxChars:          100000,
		Unit:              UnitRunes,
		SupportsMedia:     true,
		MaxHashtagsAdvice: 5,
	},
	"ghost": {
		Provider:          "ghost",
		DisplayName:       "Ghost",
		MaxChars:          200000,
		Unit:              UnitRunes,
		SupportsMedia:     true,
		MaxHashtagsAdvice: 10,
	},
	"wordpress": {
		Provider:          "wordpress",
		DisplayName:       "WordPress",
		MaxChars:          200000,
		Unit:              UnitRunes,
		SupportsMedia:     true,
		MaxHashtagsAdvice: 10,
	},
	"medium_legacy": {
		Provider:          "medium_legacy",
		DisplayName:       "Medium",
		MaxChars:          100000,
		Unit:              UnitRunes,
		SupportsMedia:     true,
		MaxHashtagsAdvice: 5,
	},
	"github": {
		Provider:          "github",
		DisplayName:       "GitHub",
		MaxChars:          65536,
		Unit:              UnitRunes,
		SupportsMedia:     false,
		MaxHashtagsAdvice: 10,
	},
	"webhook": {
		Provider:          "webhook",
		DisplayName:       "Webhook",
		MaxChars:          65536,
		Unit:              UnitRunes,
		SupportsThreads:   true,
		SupportsMedia:     true,
		MaxHashtagsAdvice: 20,
	},
	"sandbox": {
		Provider:          "sandbox",
		DisplayName:       "Sandbox Preview",
		MaxChars:          10000,
		Unit:              UnitRunes,
		SupportsThreads:   true,
		SupportsMedia:     true,
		MaxImages:         10,
		MaxImageBytes:     25 << 20,
		MaxVideoBytes:     512 << 20,
		MaxHashtagsAdvice: 10,
	},
}

// NormalizeProvider maps common provider aliases to canonical names.
func NormalizeProvider(provider string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	switch p {
	case "x", "twitter":
		return "x_byok"
	case "linkedin":
		return "linkedin_personal"
	case "medium":
		return "medium_legacy"
	default:
		return p
	}
}

// GetPlatformRule returns the rule for provider (accepting aliases like "x" or "linkedin").
func GetPlatformRule(provider string) (PlatformRule, bool) {
	norm := NormalizeProvider(provider)
	rule, ok := platformRules[norm]
	return rule, ok
}

// ListPlatformRules returns all registered platform rules sorted by provider name.
func ListPlatformRules() []PlatformRule {
	out := make([]PlatformRule, 0, len(platformRules))
	for _, r := range platformRules {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Provider < out[j].Provider })
	return out
}

type textSpan struct {
	start int
	end   int
	value string
}

var (
	urlPattern     = regexp.MustCompile(`https?://[^\s<>"'\x60]+`)
	mentionPattern = regexp.MustCompile(`@[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?)+`)
	hashtagPattern = regexp.MustCompile(`#[\p{L}\p{N}_][\p{L}\p{N}_-]*`)
)

// ExtractURLSpans locates URL spans with balanced trailing punctuation trimmed.
func extractURLSpans(text string) []textSpan {
	locs := urlPattern.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return nil
	}
	spans := make([]textSpan, 0, len(locs))
	for _, loc := range locs {
		s, e := loc[0], loc[1]
		raw := trimTrailingURLPunct(text[s:e])
		if raw == "http://" || raw == "https://" || len(raw) <= len("https://a") {
			continue
		}
		spans = append(spans, textSpan{start: s, end: s + len(raw), value: raw})
	}
	return spans
}

func trimTrailingURLPunct(u string) string {
	for len(u) > 0 {
		last := u[len(u)-1]
		switch last {
		case '.', ',', ';', '!', '?', ':', '"', '\'':
			u = u[:len(u)-1]
		case ')':
			if strings.Count(u, ")") > strings.Count(u, "(") {
				u = u[:len(u)-1]
			} else {
				return u
			}
		case ']':
			if strings.Count(u, "]") > strings.Count(u, "[") {
				u = u[:len(u)-1]
			} else {
				return u
			}
		default:
			return u
		}
	}
	return u
}

// ExtractURLs extracts normalized URL strings found in text.
func ExtractURLs(text string) []string {
	spans := extractURLSpans(text)
	if len(spans) == 0 {
		return nil
	}
	out := make([]string, len(spans))
	for i, sp := range spans {
		out[i] = sp.value
	}
	return out
}

// ExtractHashtags returns all valid hashtag strings (including leading '#') found outside URLs.
func ExtractHashtags(text string) []string {
	urlSpans := extractURLSpans(text)
	locs := hashtagPattern.FindAllStringIndex(text, -1)
	var tags []string
	for _, loc := range locs {
		s, e := loc[0], loc[1]
		if overlapsAny(s, e, urlSpans) {
			continue
		}
		if s > 0 {
			prev, _ := utf8.DecodeLastRuneInString(text[:s])
			if unicode.IsLetter(prev) || unicode.IsDigit(prev) || prev == '_' {
				continue
			}
		}
		raw := strings.TrimRight(text[s:e], ".,;:!?)]}\"'")
		tagBody := strings.TrimPrefix(raw, "#")
		if tagBody == "" || isAllDigits(tagBody) || CountGraphemes(tagBody) > 64 {
			continue
		}
		tags = append(tags, raw)
	}
	return tags
}

func isAllDigits(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return s != ""
}

func overlapsAny(s, e int, spans []textSpan) bool {
	for _, sp := range spans {
		if s < sp.end && e > sp.start {
			return true
		}
	}
	return false
}

// ExtractBlueskyFacets extracts AT Protocol rich-text facets (links, mentions,
// hashtags) using exact UTF-8 byte offsets.
func ExtractBlueskyFacets(text string) []BlueskyFacet {
	urlSpans := extractURLSpans(text)
	var facets []BlueskyFacet
	occupied := make([]textSpan, 0, len(urlSpans))

	for _, sp := range urlSpans {
		facets = append(facets, BlueskyFacet{
			ByteStart: sp.start,
			ByteEnd:   sp.end,
			Type:      FacetLink,
			Value:     sp.value,
		})
		occupied = append(occupied, sp)
	}

	for _, loc := range mentionPattern.FindAllStringIndex(text, -1) {
		s, e := loc[0], loc[1]
		if overlapsAny(s, e, occupied) {
			continue
		}
		if s > 0 {
			prev, _ := utf8.DecodeLastRuneInString(text[:s])
			if unicode.IsLetter(prev) || unicode.IsDigit(prev) || prev == '_' || prev == '.' || prev == '@' {
				continue
			}
		}
		handle := strings.TrimPrefix(text[s:e], "@")
		facets = append(facets, BlueskyFacet{
			ByteStart: s,
			ByteEnd:   e,
			Type:      FacetMention,
			Value:     strings.ToLower(handle),
		})
		occupied = append(occupied, textSpan{start: s, end: e})
	}

	for _, loc := range hashtagPattern.FindAllStringIndex(text, -1) {
		s, e := loc[0], loc[1]
		if overlapsAny(s, e, occupied) {
			continue
		}
		if s > 0 {
			prev, _ := utf8.DecodeLastRuneInString(text[:s])
			if unicode.IsLetter(prev) || unicode.IsDigit(prev) || prev == '_' {
				continue
			}
		}
		raw := strings.TrimRight(text[s:e], ".,;:!?)]}\"'")
		end := s + len(raw)
		tagBody := strings.TrimPrefix(raw, "#")
		if tagBody == "" || isAllDigits(tagBody) || CountGraphemes(tagBody) > 64 {
			continue
		}
		facets = append(facets, BlueskyFacet{
			ByteStart: s,
			ByteEnd:   end,
			Type:      FacetTag,
			Value:     tagBody,
		})
	}

	sort.Slice(facets, func(i, j int) bool {
		if facets[i].ByteStart != facets[j].ByteStart {
			return facets[i].ByteStart < facets[j].ByteStart
		}
		return facets[i].ByteEnd < facets[j].ByteEnd
	})
	return facets
}

// CountCharacters measures text length according to provider-specific rules
// (X t.co 23-char URL + weighted CJK/emoji, Bluesky UTF-8 graphemes, Mastodon
// 23-char URL + runes, etc.).
func CountCharacters(provider, text string) CountResult {
	rule, ok := GetPlatformRule(provider)
	if !ok {
		rule = PlatformRule{
			Provider: NormalizeProvider(provider),
			MaxChars: 4000,
			Unit:     UnitRunes,
		}
	}

	urlSpans := extractURLSpans(text)
	urls := make([]string, len(urlSpans))
	for i, sp := range urlSpans {
		urls[i] = sp.value
	}

	var count int
	switch rule.Unit {
	case UnitGraphemes:
		count = CountGraphemes(text)
	case UnitWeightedChars:
		count = countWeightedX(text, urlSpans, rule.URLCountWeight)
	default:
		if rule.URLCountWeight > 0 && len(urlSpans) > 0 {
			count = countRunesWithFixedURLWeight(text, urlSpans, rule.URLCountWeight)
		} else {
			count = utf8.RuneCountInString(text)
		}
	}

	remaining := rule.MaxChars - count
	overBy := 0
	if remaining < 0 {
		overBy = -remaining
		remaining = 0
	}

	return CountResult{
		Provider:  rule.Provider,
		Count:     count,
		Limit:     rule.MaxChars,
		Remaining: remaining,
		OverBy:    overBy,
		Valid:     count <= rule.MaxChars,
		Unit:      rule.Unit,
		URLCount:  len(urls),
		URLs:      urls,
	}
}

func countRunesWithFixedURLWeight(text string, urlSpans []textSpan, urlWeight int) int {
	total := 0
	pos := 0
	for _, sp := range urlSpans {
		if sp.start > pos {
			total += utf8.RuneCountInString(text[pos:sp.start])
		}
		total += urlWeight
		pos = sp.end
	}
	if pos < len(text) {
		total += utf8.RuneCountInString(text[pos:])
	}
	return total
}

func countWeightedX(text string, urlSpans []textSpan, urlWeight int) int {
	if urlWeight <= 0 {
		urlWeight = 23
	}
	total := 0
	pos := 0
	for _, sp := range urlSpans {
		if sp.start > pos {
			total += xTextWeight(text[pos:sp.start])
		}
		total += urlWeight
		pos = sp.end
	}
	if pos < len(text) {
		total += xTextWeight(text[pos:])
	}
	return total
}

// xTextWeight approximates X's weighted character counting rules:
// Latin/standard ranges count as 1; non-BMP emoji, CJK, and fullwidth characters count as 2;
// ZWJ/variation selectors/combining marks inside emoji sequences do not add extra beyond the cluster.
func xTextWeight(s string) int {
	if s == "" {
		return 0
	}
	weight := 0
	for i := 0; i < len(s); {
		cluster, size := nextGrapheme(s[i:])
		i += size
		r, _ := utf8.DecodeRuneInString(cluster)
		weight += xRuneWeight(r)
	}
	return weight
}

func xRuneWeight(r rune) int {
	// X single-weight ranges (Basic Latin, Latin-1/Extended, general punctuation).
	if (r >= 0x0000 && r <= 0x10FF) ||
		(r >= 0x2000 && r <= 0x200D) ||
		(r >= 0x2010 && r <= 0x201F) ||
		(r >= 0x2032 && r <= 0x2037) {
		return 1
	}
	return 2
}

// CountGraphemes counts Unicode extended grapheme clusters in s.
func CountGraphemes(s string) int {
	count := 0
	for i := 0; i < len(s); {
		_, size := nextGrapheme(s[i:])
		i += size
		count++
	}
	return count
}

// SplitGraphemes splits s into individual grapheme cluster strings.
func SplitGraphemes(s string) []string {
	if s == "" {
		return nil
	}
	out := make([]string, 0, utf8.RuneCountInString(s))
	for i := 0; i < len(s); {
		g, size := nextGrapheme(s[i:])
		out = append(out, g)
		i += size
	}
	return out
}

func nextGrapheme(s string) (string, int) {
	if s == "" {
		return "", 0
	}
	r0, w0 := utf8.DecodeRuneInString(s)
	end := w0

	// CRLF is a single grapheme cluster.
	if r0 == '\r' && end < len(s) && s[end] == '\n' {
		return s[:end+1], end + 1
	}
	// Control / CR / LF do not extend further.
	if r0 == '\n' || r0 == '\r' {
		return s[:end], end
	}

	prevRune := r0
	regionalCount := 0
	if isRegionalIndicator(r0) {
		regionalCount = 1
	}

	for end < len(s) {
		r, w := utf8.DecodeRuneInString(s[end:])
		// Regional indicator pairs (country flags)
		if isRegionalIndicator(r) && regionalCount%2 == 1 {
			end += w
			regionalCount++
			prevRune = r
			continue
		}
		// Zero-width joiner binds the following emoji/rune into the cluster.
		if r == 0x200D {
			end += w
			if end < len(s) {
				nextR, nextW := utf8.DecodeRuneInString(s[end:])
				end += nextW
				prevRune = nextR
				continue
			}
			break
		}
		if prevRune == 0x200D {
			end += w
			prevRune = r
			continue
		}
		if isGraphemeExtender(r) {
			end += w
			prevRune = r
			continue
		}
		break
	}
	return s[:end], end
}

func isRegionalIndicator(r rune) bool {
	return r >= 0x1F1E6 && r <= 0x1F1FF
}

func isGraphemeExtender(r rune) bool {
	if unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me) {
		return true
	}
	// Variation selectors, emoji modifiers, combining enclosing keycap, tag chars.
	return (r >= 0xFE00 && r <= 0xFE0F) ||
		(r >= 0xE0100 && r <= 0xE01EF) ||
		(r >= 0x1F3FB && r <= 0x1F3FF) ||
		(r >= 0xE0020 && r <= 0xE007F) ||
		r == 0x20E3
}
