package postkit

import (
	"fmt"
	"net/url"
	"strings"
	"unicode"
)

// LintSeverity distinguishes blocking issues from advisory warnings.
type LintSeverity string

const (
	SeverityError   LintSeverity = "error"
	SeverityWarning LintSeverity = "warning"
)

// LintWarning represents a single anti-ban or validation finding.
type LintWarning struct {
	Code        string       `json:"code"`
	Severity    LintSeverity `json:"severity"`
	Provider    string       `json:"provider,omitempty"`
	Message     string       `json:"message"`
	Remediation string       `json:"remediation,omitempty"`
}

// LintRequest describes a candidate post for zero-side-effect preflight checking.
type LintRequest struct {
	Providers   []string    `json:"providers"`
	Content     string      `json:"content"`
	FirstReply  string      `json:"first_reply,omitempty"`
	Media       []MediaInfo `json:"media,omitempty"`
	RecentPosts []string    `json:"recent_posts,omitempty"`
}

// LintReport summarizes preflight checks across all target providers.
type LintReport struct {
	Valid                 bool                   `json:"valid"`
	Counts                map[string]CountResult `json:"counts"`
	Warnings              []LintWarning          `json:"warnings,omitempty"`
	XLinkCreditsEstimated int                    `json:"x_link_credits_estimated"`
	XLinkCreditReason     string                 `json:"x_link_credit_reason,omitempty"`
	MaxDuplicateScore     float64                `json:"max_duplicate_score,omitempty"`
	BlueskyFacets         []BlueskyFacet         `json:"bluesky_facets,omitempty"`
}

var highRiskShorteners = map[string]struct{}{
	"bit.ly":      {},
	"tinyurl.com": {},
	"t.co":        {},
	"goo.gl":      {},
	"ow.ly":       {},
	"is.gd":       {},
	"buff.ly":     {},
	"rebrand.ly":  {},
	"short.io":    {},
	"rb.gy":       {},
	"cutt.ly":     {},
	"cli.re":      {},
	"shorturl.at": {},
}

var safeShortenerAllowlist = map[string]struct{}{
	"youtu.be":    {},
	"cal.com":     {},
	"dub.sh":      {},
	"leefast.com": {},
}

// LintPost performs zero-side-effect anti-ban and platform rule checks.
func LintPost(req LintRequest) LintReport {
	providers := req.Providers
	if len(providers) == 0 {
		providers = []string{"x_byok"}
	}

	report := LintReport{
		Valid:  true,
		Counts: make(map[string]CountResult, len(providers)),
	}

	trimmed := strings.TrimSpace(req.Content)
	if trimmed == "" && len(req.Media) == 0 {
		report.Valid = false
		report.Warnings = append(report.Warnings, LintWarning{
			Code:        "EMPTY_POST",
			Severity:    SeverityError,
			Message:     "Post content and media are both empty",
			Remediation: "Provide text content or at least one media attachment",
		})
	}

	// Check URL shorteners across main post and first reply.
	allURLs := append(ExtractURLs(req.Content), ExtractURLs(req.FirstReply)...)
	seenShorteners := make(map[string]struct{})
	for _, raw := range allURLs {
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		host := strings.ToLower(u.Hostname())
		if _, allowed := safeShortenerAllowlist[host]; allowed {
			continue
		}
		if _, risky := highRiskShorteners[host]; risky {
			if _, dup := seenShorteners[host]; dup {
				continue
			}
			seenShorteners[host] = struct{}{}
			report.Warnings = append(report.Warnings, LintWarning{
				Code:        "HIGH_RISK_SHORTENER",
				Severity:    SeverityWarning,
				Message:     fmt.Sprintf("URL shortener %q often triggers automated spam filters on social platforms", host),
				Remediation: "Use the full canonical URL or an allowlisted link domain (e.g., youtu.be, cal.com, dub.sh)",
			})
		}
	}

	// Duplicate similarity check against recent posts.
	for _, prev := range req.RecentPosts {
		sim := ContentSimilarity(req.Content, prev)
		if sim > report.MaxDuplicateScore {
			report.MaxDuplicateScore = sim
		}
	}
	if report.MaxDuplicateScore >= 0.85 {
		report.Warnings = append(report.Warnings, LintWarning{
			Code:        "DUPLICATE_CONTENT_RISK",
			Severity:    SeverityWarning,
			Message:     fmt.Sprintf("Post is %.0f%% similar to a recent post, which increases duplicate/spam suppression risk", report.MaxDuplicateScore*100),
			Remediation: "Rewrite the hook or vary phrasing before scheduling or publishing",
		})
	}

	hashtags := ExtractHashtags(req.Content)
	hasX := false
	hasBluesky := false

	for _, p := range providers {
		norm := NormalizeProvider(p)
		if norm == "x_byok" || norm == "x_managed" {
			hasX = true
		}
		if norm == "bluesky" {
			hasBluesky = true
		}

		cnt := CountCharacters(norm, req.Content)
		report.Counts[norm] = cnt
		if !cnt.Valid {
			report.Valid = false
			report.Warnings = append(report.Warnings, LintWarning{
				Code:        "CHARACTER_LIMIT_EXCEEDED",
				Severity:    SeverityError,
				Provider:    norm,
				Message:     fmt.Sprintf("%s exceeds character limit (%d/%d %s, over by %d)", norm, cnt.Count, cnt.Limit, cnt.Unit, cnt.OverBy),
				Remediation: "Shorten text or split into a thread with SplitThread",
			})
		}

		rule, ok := GetPlatformRule(norm)
		if ok {
			if rule.MaxHashtagsAdvice > 0 && len(hashtags) > rule.MaxHashtagsAdvice {
				report.Warnings = append(report.Warnings, LintWarning{
					Code:        "EXCESSIVE_HASHTAGS",
					Severity:    SeverityWarning,
					Provider:    norm,
					Message:     fmt.Sprintf("%d hashtags detected; %s recommends <= %d hashtags to avoid reach throttling", len(hashtags), rule.DisplayName, rule.MaxHashtagsAdvice),
					Remediation: fmt.Sprintf("Reduce hashtags to %d or fewer", rule.MaxHashtagsAdvice),
				})
			}
			if rule.RequiresMedia && len(req.Media) == 0 {
				report.Valid = false
				report.Warnings = append(report.Warnings, LintWarning{
					Code:        "MEDIA_REQUIRED",
					Severity:    SeverityError,
					Provider:    norm,
					Message:     fmt.Sprintf("%s requires at least one media attachment", rule.DisplayName),
					Remediation: "Attach a compliant video or image",
				})
			}
			if rule.MaxImages > 0 && countKind(req.Media, MediaKindImage) > rule.MaxImages {
				report.Valid = false
				report.Warnings = append(report.Warnings, LintWarning{
					Code:        "TOO_MANY_IMAGES",
					Severity:    SeverityError,
					Provider:    norm,
					Message:     fmt.Sprintf("%s allows at most %d images per post", rule.DisplayName, rule.MaxImages),
					Remediation: fmt.Sprintf("Keep at most %d images", rule.MaxImages),
				})
			}
		}

		for _, m := range req.Media {
			comp := checkSingleMediaCompliance(m, norm)
			for _, iss := range comp.Issues {
				sev := SeverityWarning
				if iss.Severity == "error" {
					sev = SeverityError
					report.Valid = false
				}
				report.Warnings = append(report.Warnings, LintWarning{
					Code:        iss.Code,
					Severity:    sev,
					Provider:    norm,
					Message:     iss.Message,
					Remediation: iss.Remediation,
				})
			}
		}
	}

	if hasBluesky {
		report.BlueskyFacets = ExtractBlueskyFacets(req.Content)
	}

	if hasX {
		mainHasURL := len(ExtractURLs(req.Content)) > 0
		replyHasURL := len(ExtractURLs(req.FirstReply)) > 0
		switch {
		case mainHasURL && replyHasURL:
			report.XLinkCreditsEstimated = 1
			report.XLinkCreditReason = "Main post and first reply contain URLs (uses 1 hosted X link post)"
		case mainHasURL:
			report.XLinkCreditsEstimated = 1
			report.XLinkCreditReason = "Main post contains a URL (uses 1 hosted X link post)"
		case replyHasURL:
			report.XLinkCreditsEstimated = 1
			report.XLinkCreditReason = "First reply contains a URL (uses 1 hosted X link post)"
		default:
			report.XLinkCreditsEstimated = 0
			report.XLinkCreditReason = "Pure text/media post with no external links (0 hosted X link posts)"
		}
	}

	return report
}

func countKind(media []MediaInfo, kind MediaKind) int {
	n := 0
	for _, m := range media {
		if m.Kind == kind {
			n++
		}
	}
	return n
}

// ContentSimilarity computes a [0, 1] similarity score between two texts using
// normalized character 3-gram Jaccard similarity blended with token Jaccard.
func ContentSimilarity(a, b string) float64 {
	na := normalizeForSimilarity(a)
	nb := normalizeForSimilarity(b)
	if na == "" && nb == "" {
		return 1
	}
	if na == "" || nb == "" {
		return 0
	}
	if na == nb {
		return 1
	}

	trigramSim := jaccardSets(charNGrams(na, 3), charNGrams(nb, 3))
	tokenSim := jaccardSets(wordSet(na), wordSet(nb))
	return 0.6*trigramSim + 0.4*tokenSim
}

func normalizeForSimilarity(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func charNGrams(s string, n int) map[string]struct{} {
	runes := []rune(s)
	out := make(map[string]struct{})
	if len(runes) < n {
		if s != "" {
			out[s] = struct{}{}
		}
		return out
	}
	for i := 0; i <= len(runes)-n; i++ {
		out[string(runes[i:i+n])] = struct{}{}
	}
	return out
}

func wordSet(s string) map[string]struct{} {
	fields := strings.Fields(s)
	out := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		out[f] = struct{}{}
	}
	return out
}

func jaccardSets(a, b map[string]struct{}) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1
	}
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}
