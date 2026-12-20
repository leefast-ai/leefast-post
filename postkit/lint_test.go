package postkit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestLintPostAntiBanAndXLinkCredits(t *testing.T) {
	// Duplicate similarity + risky shortener + excessive hashtags + first-reply URL
	rep := LintPost(LintRequest{
		Providers:   []string{"x_byok", "bluesky"},
		Content:     "Launching our new pure Go CLI today! Check https://bit.ly/abc123 #go #cli #open #tools",
		FirstReply:  "Docs here: https://example.com/docs",
		RecentPosts: []string{"Launching our new pure Go CLI today! Check https://bit.ly/abc123 #go #cli #open #tools"},
	})
	if rep.XLinkCreditsEstimated != 1 {
		t.Fatalf("expected 1 hosted X link post, got %d", rep.XLinkCreditsEstimated)
	}
	if rep.MaxDuplicateScore < 0.85 {
		t.Fatalf("expected high duplicate score, got %.2f", rep.MaxDuplicateScore)
	}
	codes := make(map[string]bool)
	for _, w := range rep.Warnings {
		codes[w.Code] = true
	}
	for _, expected := range []string{"HIGH_RISK_SHORTENER", "DUPLICATE_CONTENT_RISK", "EXCESSIVE_HASHTAGS"} {
		if !codes[expected] {
			t.Fatalf("expected warning %s, got %+v", expected, rep.Warnings)
		}
	}

	// Allowlisted shortener (dub.sh) with no X link when posting pure text
	rep2 := LintPost(LintRequest{
		Providers: []string{"x_byok"},
		Content:   "Pure text announcement on X!",
	})
	if rep2.XLinkCreditsEstimated != 0 {
		t.Fatalf("expected 0 hosted X link posts for pure text, got %d", rep2.XLinkCreditsEstimated)
	}

	rep3 := LintPost(LintRequest{
		Providers: []string{"bluesky"},
		Content:   "Watch demo at https://youtu.be/dQw4w9WgXcQ or book at https://cal.com/team or https://dub.sh/demo",
	})
	for _, w := range rep3.Warnings {
		if w.Code == "HIGH_RISK_SHORTENER" {
			t.Fatalf("allowlisted shorteners should not trigger warning: %+v", w)
		}
	}
}

func TestSSRFIsBlockedIPAndUnmap(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"::1",
		"::ffff:127.0.0.1",
		"::ffff:10.0.0.5",
		"10.20.30.40",
		"100.64.0.1",
		"100.100.100.200",
		"169.254.169.254",
		"192.168.1.1",
		"fc00::1",
		"fe80::1",
		"5f00::1", // non-global 2000::/3
	}
	for _, s := range blocked {
		ip := netip.MustParseAddr(s)
		if !IsBlockedIP(ip) {
			t.Fatalf("expected IP %s to be blocked", s)
		}
	}

	allowed := []string{
		"1.1.1.1",
		"8.8.8.8",
		"2606:4700:4700::1111",
	}
	for _, s := range allowed {
		ip := netip.MustParseAddr(s)
		if IsBlockedIP(ip) {
			t.Fatalf("expected IP %s to be allowed", s)
		}
	}
}

func TestSSRFClientBlocksPrivateDNSAndStripsCrossOriginAuth(t *testing.T) {
	client := NewSafeHTTPClient(SSRFOptions{
		BlockSchemeDowngrade: true,
		LookupNetIP: func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
	})
	_, err := client.Get("https://evil.example.com/webhook")
	if err == nil || !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("expected ErrBlockedAddress, got %v", err)
	}

	// Verify cross-origin redirect strips Authorization and Cookie headers
	var gotAuth, gotCookie string
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotCookie = r.Header.Get("Cookie")
		w.WriteHeader(http.StatusOK)
	}))
	defer dest.Close()

	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dest.URL+"/landing", http.StatusFound)
	}))
	defer src.Close()

	testClient := NewSafeHTTPClient(SSRFOptions{
		AllowPrivateNetworksForTest: true,
		BlockSchemeDowngrade:        true,
	})
	req, _ := http.NewRequest(http.MethodGet, src.URL, nil)
	req.Header.Set("Authorization", "Bearer super-secret")
	req.Header.Set("Cookie", "sid=12345")
	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatalf("redirect request failed: %v", err)
	}
	resp.Body.Close()
	if gotAuth != "" || gotCookie != "" {
		t.Fatalf("expected Authorization and Cookie stripped on cross-origin redirect, got auth=%q cookie=%q", gotAuth, gotCookie)
	}
}
