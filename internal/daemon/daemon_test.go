package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

type stubPublisher struct {
	mu    sync.Mutex
	calls map[string]int
	fn    func(ch LocalChannel, post LocalPost, target TargetJob) (PublishOutcome, error)
}

func (s *stubPublisher) PublishTarget(ctx context.Context, ch LocalChannel, post LocalPost, target TargetJob) (PublishOutcome, error) {
	s.mu.Lock()
	if s.calls == nil {
		s.calls = make(map[string]int)
	}
	s.calls[ch.ID]++
	s.mu.Unlock()
	return s.fn(ch, post, target)
}

func TestStorePermissionsAndAtomicity(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	_, err = st.UpdateCredentials(func(c *CredentialsFile) error {
		c.Cloud = &CloudAuth{APIURL: DefaultAPIURL, Token: "pst_secret_token_123"}
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateCredentials failed: %v", err)
	}
	_, err = st.UpdateQueue(func(q *QueueFile) error {
		q.Posts = append(q.Posts, LocalPost{ID: "p1", MasterContent: "hello", Status: StatusDraft})
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateQueue failed: %v", err)
	}

	if runtime.GOOS != "windows" {
		for _, name := range []string{"credentials.json", "queue.json"} {
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil {
				t.Fatalf("stat %s: %v", name, err)
			}
			if perm := info.Mode().Perm(); perm != 0o600 {
				t.Fatalf("expected %s mode 0600, got %o", name, perm)
			}
		}
	}
}

func TestComputeJitterPositiveOnly(t *testing.T) {
	if j := ComputeJitter(true, 300*time.Second); j != 0 {
		t.Fatalf("exact mode expected 0 jitter, got %v", j)
	}
	for i := 0; i < 50; i++ {
		j := ComputeJitter(false, 300*time.Second)
		if j < 0 || j > 300*time.Second {
			t.Fatalf("jitter out of range [0, 300s]: %v", j)
		}
	}
}

func TestSchedulerPartialRetryThreadResumeAndCircuitBreaker(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	_, err = st.UpdateCredentials(func(c *CredentialsFile) error {
		c.Channels = []LocalChannel{
			{ID: "ch_ok", Provider: "mastodon", Name: "Mastodon"},
			{ID: "ch_flaky", Provider: "bluesky", Name: "Bluesky"},
		}
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateCredentials: %v", err)
	}

	_, err = st.UpdateQueue(func(q *QueueFile) error {
		q.Posts = []LocalPost{{
			ID:            "post_1",
			MasterContent: "seg1",
			Status:        StatusScheduled,
			ScheduledAt:   &now,
			Targets: []TargetJob{
				{
					ChannelID:               "ch_ok",
					Provider:                "mastodon",
					ThreadSegments:          []string{"ok-1"},
					Status:                  TargetPending,
					LastPublishedSegmentIdx: -1,
				},
				{
					ChannelID:               "ch_flaky",
					Provider:                "bluesky",
					ThreadSegments:          []string{"seg-0", "seg-1"},
					Status:                  TargetPending,
					LastPublishedSegmentIdx: -1,
				},
			},
		}}
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateQueue: %v", err)
	}

	var sentSegs []string
	flakyCalls := 0
	pub := &stubPublisher{
		fn: func(ch LocalChannel, post LocalPost, target TargetJob) (PublishOutcome, error) {
			if ch.ID == "ch_ok" {
				return PublishOutcome{LastPublishedSegmentIdx: 0, LastPublishedRemoteID: "m1"}, nil
			}
			flakyCalls++
			if flakyCalls == 1 {
				// Simulate segment 0 succeeded, segment 1 failed transiently (429)
				sentSegs = append(sentSegs, target.ThreadSegments[0])
				return PublishOutcome{LastPublishedSegmentIdx: 0, LastPublishedRemoteID: "b0", RemoteIDs: []string{"b0"}},
					&PublishError{StatusCode: 429, Permanent: false, Message: "rate limit"}
			}
			// On retry, must resume from segment 1 ONLY!
			for i := target.LastPublishedSegmentIdx + 1; i < len(target.ThreadSegments); i++ {
				sentSegs = append(sentSegs, target.ThreadSegments[i])
			}
			return PublishOutcome{
				LastPublishedSegmentIdx: len(target.ThreadSegments) - 1,
				LastPublishedRemoteID:   "b1",
				RemoteIDs:               append(target.RemoteIDs, "b1"),
			}, nil
		},
	}

	sched := NewScheduler(st, pub)
	sched.ChannelCooldown = 0
	sched.Now = func() time.Time { return now }

	if err := sched.Tick(context.Background()); err != nil {
		t.Fatalf("tick 1 failed: %v", err)
	}
	if pub.calls["ch_ok"] != 1 || pub.calls["ch_flaky"] != 1 {
		t.Fatalf("unexpected call counts after tick 1: %+v", pub.calls)
	}

	// Advance past 30s backoff and run tick 2
	now = now.Add(35 * time.Second)
	if err := sched.Tick(context.Background()); err != nil {
		t.Fatalf("tick 2 failed: %v", err)
	}
	// ch_ok MUST NOT be called again!
	if pub.calls["ch_ok"] != 1 {
		t.Fatalf("expected ch_ok called exactly once (no duplicate post), got %d", pub.calls["ch_ok"])
	}
	if pub.calls["ch_flaky"] != 2 {
		t.Fatalf("expected ch_flaky called twice, got %d", pub.calls["ch_flaky"])
	}
	if len(sentSegs) != 2 || sentSegs[0] != "seg-0" || sentSegs[1] != "seg-1" {
		t.Fatalf("expected thread segments resumed cleanly [seg-0, seg-1], got %v", sentSegs)
	}

	q, err := st.LoadQueue()
	if err != nil {
		t.Fatalf("LoadQueue: %v", err)
	}
	if q.Posts[0].Status != StatusPublished {
		t.Fatalf("expected post published, got %s", q.Posts[0].Status)
	}

	// Now verify 2-strike permanent failure trips circuit breaker & downgrades 3rd job to draft.
	failPub := &stubPublisher{
		fn: func(ch LocalChannel, post LocalPost, target TargetJob) (PublishOutcome, error) {
			return PublishOutcome{LastPublishedSegmentIdx: -1}, &PublishError{StatusCode: 401, Permanent: true, Message: "revoked"}
		},
	}
	sched.Publisher = failPub
	_, _ = st.UpdateQueue(func(q *QueueFile) error {
		q.Posts = append(q.Posts,
			LocalPost{ID: "p2", Status: StatusScheduled, ScheduledAt: &now, Targets: []TargetJob{{ChannelID: "ch_flaky", Provider: "bluesky", ThreadSegments: []string{"x"}, Status: TargetPending, LastPublishedSegmentIdx: -1}}},
			LocalPost{ID: "p3", Status: StatusScheduled, ScheduledAt: &now, Targets: []TargetJob{{ChannelID: "ch_flaky", Provider: "bluesky", ThreadSegments: []string{"y"}, Status: TargetPending, LastPublishedSegmentIdx: -1}}},
			LocalPost{ID: "p4", Status: StatusScheduled, ScheduledAt: &now, Targets: []TargetJob{{ChannelID: "ch_flaky", Provider: "bluesky", ThreadSegments: []string{"z"}, Status: TargetPending, LastPublishedSegmentIdx: -1}}},
		)
		return nil
	})

	if err := sched.Tick(context.Background()); err != nil {
		t.Fatalf("tick 3 failed: %v", err)
	}
	q2, _ := st.LoadQueue()
	if !q2.ChannelStates["ch_flaky"].CircuitOpen {
		t.Fatalf("expected circuit breaker open on ch_flaky")
	}
	if q2.Posts[3].Targets[0].Status != TargetDraft {
		t.Fatalf("expected p4 downgraded to draft by circuit breaker, got %s", q2.Posts[3].Targets[0].Status)
	}
}

func TestHTTPPublisherMastodonAndWebhook(t *testing.T) {
	var gotAuth, gotIdem, gotSig string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/statuses":
			gotAuth = r.Header.Get("Authorization")
			gotIdem = r.Header.Get("Idempotency-Key")
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "st_1", "url": "https://mastodon.example/@u/1"})
		case "/hook":
			gotSig = r.Header.Get("X-Leefast-Signature")
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	pub := NewHTTPPublisher(true)
	out, err := pub.PublishTarget(context.Background(),
		LocalChannel{ID: "m1", Provider: "mastodon", BaseURL: srv.URL, Token: "tok_secret_123"},
		LocalPost{ID: "post1"},
		TargetJob{ChannelID: "m1", ThreadSegments: []string{"hello mastodon"}, LastPublishedSegmentIdx: -1},
	)
	if err != nil {
		t.Fatalf("mastodon publish failed: %v", err)
	}
	if out.LastPublishedRemoteID != "st_1" || gotAuth != "Bearer tok_secret_123" || gotIdem == "" {
		t.Fatalf("unexpected mastodon outcome=%+v auth=%q idem=%q", out, gotAuth, gotIdem)
	}

	_, err = pub.PublishTarget(context.Background(),
		LocalChannel{ID: "w1", Provider: "webhook", BaseURL: srv.URL + "/hook", Secret: "whsec_123"},
		LocalPost{ID: "post2", MasterContent: "hello webhook"},
		TargetJob{ChannelID: "w1", ThreadSegments: []string{"hello webhook"}, LastPublishedSegmentIdx: -1},
	)
	if err != nil {
		t.Fatalf("webhook publish failed: %v", err)
	}
	if gotSig == "" {
		t.Fatalf("expected X-Leefast-Signature header")
	}
}

func TestCloudClientBearerDTOAlignment(t *testing.T) {
	var gotAuth string
	var gotDryRun map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/api/v1/channels":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"channels": []map[string]any{
					{"id": "chn_1", "provider": "sandbox", "display_name": "@sandbox-preview", "status": "active"},
				},
			})
		case "/api/v1/posts/dry-run":
			_ = json.NewDecoder(r.Body).Decode(&gotDryRun)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cc := NewCloudClient(srv.URL, "pst_test_token_123", true)
	channels, err := cc.ListChannels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer pst_test_token_123" {
		t.Fatalf("expected Bearer auth, got %q", gotAuth)
	}
	if len(channels) != 1 || channels[0].DisplayName != "@sandbox-preview" || channels[0].Name != "@sandbox-preview" {
		t.Fatalf("unexpected channel DTO: %+v", channels)
	}
	res, err := cc.DryRun(context.Background(), map[string]any{
		"channel_id":    "chn_1",
		"content":       "hello",
		"first_comment": "reply",
	})
	if err != nil || res["ok"] != true {
		t.Fatalf("dry-run failed: res=%+v err=%v", res, err)
	}
	if gotDryRun["channel_id"] != "chn_1" || gotDryRun["content"] != "hello" || gotDryRun["first_comment"] != "reply" {
		t.Fatalf("unexpected dry-run payload: %+v", gotDryRun)
	}
}
