package localmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/leefast-ai/leefast-post/internal/daemon"
)

func TestLocalMCPLifecycleAndTools(t *testing.T) {
	st, err := daemon.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	_, err = st.UpdateCredentials(func(c *daemon.CredentialsFile) error {
		c.Channels = []daemon.LocalChannel{
			{ID: "ch_bsky", Provider: "bluesky", Name: "Alice Bluesky", Handle: "alice.bsky.social", Password: "secret-app-password"},
		}
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateCredentials: %v", err)
	}

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"post_list_channels","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"post_dry_run_validate","arguments":{"providers":["bluesky","x_byok"],"content":"Hello @alice.bsky.social https://example.com #Go"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"post_create_draft","arguments":{"content":"Draft post for review","channel_ids":["ch_bsky"]}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"post_schedule_post","arguments":{"content":"Scheduled post","channel_ids":["ch_bsky"],"scheduled_at":"2026-12-20T10:00:00Z","exact_launch_mode":true}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"post_list_posts","arguments":{}}}`,
	}, "\n") + "\n"

	var stdout, stderr bytes.Buffer
	err = Serve(context.Background(), Options{
		Version: "0.1.0",
		Store:   st,
		Stdin:   strings.NewReader(input),
		Stdout:  &stdout,
		Stderr:  &stderr,
	})
	if err != nil {
		t.Fatalf("Serve failed: %v", err)
	}

	if strings.Contains(stdout.String(), "secret-app-password") {
		t.Fatalf("stdout leaked channel secret")
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 7 {
		t.Fatalf("expected 7 JSON-RPC responses (notification skipped), got %d:\n%s", len(lines), stdout.String())
	}

	// Check tools/list has all 6 local tools
	var listResp struct {
		Result struct {
			Tools []toolDefinition `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	if len(listResp.Result.Tools) != 6 {
		t.Fatalf("expected 6 local tools, got %d", len(listResp.Result.Tools))
	}

	// Check post_list_posts shows 2 saved posts (1 draft, 1 scheduled)
	var postsRPC struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[6]), &postsRPC); err != nil {
		t.Fatalf("unmarshal post_list_posts: %v", err)
	}
	var postsOut struct {
		Posts []daemon.LocalPost `json:"posts"`
	}
	if err := json.Unmarshal([]byte(postsRPC.Result.Content[0].Text), &postsOut); err != nil {
		t.Fatalf("unmarshal inner posts JSON: %v", err)
	}
	if len(postsOut.Posts) != 2 || postsOut.Posts[0].Status != daemon.StatusDraft || postsOut.Posts[1].Status != daemon.StatusScheduled {
		t.Fatalf("expected 1 draft and 1 scheduled post, got %+v", postsOut.Posts)
	}
}

func TestCloudMCPBridge(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`))
	}))
	defer srv.Close()

	var stdout, stderr bytes.Buffer
	err := Serve(context.Background(), Options{
		CloudMode:           true,
		CloudEndpoint:       srv.URL,
		CloudToken:          "pst_test_123",
		AllowPrivateForTest: true,
		Stdin:               strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"),
		Stdout:              &stdout,
		Stderr:              &stderr,
	})
	if err != nil {
		t.Fatalf("cloud bridge failed: %v", err)
	}
	if gotAuth != "Bearer pst_test_123" {
		t.Fatalf("expected Bearer auth header, got %q", gotAuth)
	}
	if !strings.Contains(stdout.String(), `"ok":true`) {
		t.Fatalf("unexpected stdout: %s", stdout.String())
	}
}
