package postkit

import (
	"testing"
)

func TestCountCharactersX_tcoAndEmoji(t *testing.T) {
	// Long URL counts as 23 chars on X.
	text := "Check out https://example.com/very/long/path/that/exceeds/twenty/three/characters?foo=bar&baz=123"
	res := CountCharacters("x", text)
	// "Check out " = 10, URL = 23 -> 33
	if res.Count != 33 {
		t.Fatalf("expected count 33, got %d", res.Count)
	}
	if !res.Valid || res.URLCount != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}

	// Emoji counts as 2 weighted chars; ASCII counts as 1.
	resEmoji := CountCharacters("x_byok", "Hi 🚀")
	// "Hi " = 3, "🚀" = 2 -> 5
	if resEmoji.Count != 5 {
		t.Fatalf("expected emoji weighted count 5, got %d", resEmoji.Count)
	}
}

func TestCountCharactersBlueskyGraphemes(t *testing.T) {
	// Family ZWJ emoji + combining accent + flag should each count as 1 grapheme.
	text := "e\u0301 👨‍👩‍👧‍👦 🇺🇸"
	// graphemes: "é", " ", "👨‍👩‍👧‍👦", " ", "🇺🇸" -> 5 graphemes
	res := CountCharacters("bluesky", text)
	if res.Count != 5 {
		t.Fatalf("expected 5 graphemes, got %d", res.Count)
	}
	if res.Unit != UnitGraphemes {
		t.Fatalf("expected unit %q, got %q", UnitGraphemes, res.Unit)
	}
}

func TestExtractBlueskyFacetsUTF8Offsets(t *testing.T) {
	// Multi-byte emoji before mention, link, and hashtag to prove byte offsets are UTF-8 bytes, not rune indices.
	text := "🚀 Hello @alice.bsky.social! Check https://example.com/docs?a=1 #GoLang"
	facets := ExtractBlueskyFacets(text)
	if len(facets) != 3 {
		t.Fatalf("expected 3 facets, got %d: %+v", len(facets), facets)
	}

	want := []struct {
		typ   BlueskyFacetType
		value string
		slice string
	}{
		{FacetMention, "alice.bsky.social", "@alice.bsky.social"},
		{FacetLink, "https://example.com/docs?a=1", "https://example.com/docs?a=1"},
		{FacetTag, "GoLang", "#GoLang"},
	}
	for i, w := range want {
		f := facets[i]
		if f.Type != w.typ || f.Value != w.value {
			t.Fatalf("facet %d mismatch: got %+v, want %+v", i, f, w)
		}
		gotSlice := text[f.ByteStart:f.ByteEnd]
		if gotSlice != w.slice {
			t.Fatalf("facet %d byte slice %q != %q", i, gotSlice, w.slice)
		}
	}

	// Emails must NOT be detected as mentions, and URL fragments must NOT be hashtags.
	noMention := ExtractBlueskyFacets("Contact user@example.com or https://example.com/#frag")
	if len(noMention) != 1 || noMention[0].Type != FacetLink {
		t.Fatalf("unexpected facets for email+fragment: %+v", noMention)
	}
}

func TestSplitThreadDeterministicAndPreservesURLs(t *testing.T) {
	longURL := "https://example.com/articles/pure-go-zero-dependency-social-publishing-architecture-guide"
	text := "First paragraph introduces the release and covers why zero dependencies matter for local tools.\n\n" +
		"Second paragraph shares the guide link " + longURL + " and walks through deterministic splitting across platforms. " +
		"Another sentence adds helpful context about thread numbering and boundary checks so nothing exceeds the limit."

	res := SplitThread(text, ThreadOptions{
		Provider:     "x",
		MaxChars:     140,
		Numbering:    NumberingSuffix,
		PreserveURLs: true,
	})
	if res.Total < 2 {
		t.Fatalf("expected >=2 segments, got %d", res.Total)
	}
	urlFoundIntact := false
	for i, seg := range res.Segments {
		if res.Counts[i].Count > 140 {
			t.Fatalf("segment %d exceeds 140 limit: %d (%q)", i, res.Counts[i].Count, seg)
		}
		if containsAll(seg, longURL) {
			urlFoundIntact = true
		}
	}
	if !urlFoundIntact {
		t.Fatalf("expected long URL to remain intact in one segment, got: %v", res.Segments)
	}

	// Determinism check
	res2 := SplitThread(text, ThreadOptions{
		Provider:     "x",
		MaxChars:     140,
		Numbering:    NumberingSuffix,
		PreserveURLs: true,
	})
	if len(res.Segments) != len(res2.Segments) {
		t.Fatalf("non-deterministic segment count")
	}
	for i := range res.Segments {
		if res.Segments[i] != res2.Segments[i] {
			t.Fatalf("non-deterministic segment %d: %q vs %q", i, res.Segments[i], res2.Segments[i])
		}
	}
}

func containsAll(s, sub string) bool {
	return len(sub) > 0 && len(s) >= len(sub) && indexString(s, sub) >= 0
}

func indexString(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
