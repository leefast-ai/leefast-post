// Package localmcp implements a stdio JSON-RPC 2.0 Model Context Protocol
// server for leefast-post in both local BYOK mode and cloud-bridge mode.
package localmcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/leefast-ai/leefast-post/internal/daemon"
	"github.com/leefast-ai/leefast-post/postkit"
)

const (
	DefaultCloudMCPEndpoint = "https://post.leefast.com/mcp"
	DefaultProtocolVersion  = "2025-03-26"
)

// Options configures the stdio MCP server.
type Options struct {
	CloudMode           bool
	CloudEndpoint       string
	CloudToken          string
	Version             string
	Store               *daemon.Store
	AllowPrivateForTest bool
	Stdin               io.Reader
	Stdout              io.Writer
	Stderr              io.Writer
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// Serve runs the stdio JSON-RPC 2.0 loop until EOF or ctx cancellation.
// Protocol output goes strictly to opts.Stdout; diagnostics go strictly to opts.Stderr.
func Serve(ctx context.Context, opts Options) error {
	if opts.Stdin == nil || opts.Stdout == nil || opts.Stderr == nil {
		return errors.New("stdin, stdout, and stderr must be provided")
	}
	if opts.Version == "" {
		opts.Version = "dev"
	}
	if opts.CloudEndpoint == "" {
		opts.CloudEndpoint = DefaultCloudMCPEndpoint
	}

	var httpClient *http.Client
	if opts.CloudMode {
		if _, err := postkit.ValidateURL(opts.CloudEndpoint); err != nil {
			return err
		}
		httpClient = postkit.NewSafeHTTPClient(postkit.SSRFOptions{
			Timeout:                     30 * time.Second,
			MaxRedirects:                5,
			BlockSchemeDowngrade:        true,
			AllowPrivateNetworksForTest: opts.AllowPrivateForTest,
		})
	}

	scanner := bufio.NewScanner(opts.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(opts.Stdout)
	enc.SetEscapeHTML(false)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}

		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "parse error: invalid JSON"},
			})
			continue
		}

		if opts.CloudMode {
			respRaw, hasResp, err := forwardToCloud(ctx, httpClient, opts.CloudEndpoint, opts.CloudToken, line)
			if err != nil {
				fmt.Fprintf(opts.Stderr, "cloud mcp bridge error: %v\n", err)
				if hasID(req.ID) {
					_ = enc.Encode(rpcResponse{
						JSONRPC: "2.0",
						ID:      req.ID,
						Error:   &rpcError{Code: -32000, Message: err.Error()},
					})
				}
				continue
			}
			if hasResp {
				_, _ = opts.Stdout.Write(append(bytes.TrimSpace(respRaw), '\n'))
			}
			continue
		}

		resp, send := handleLocal(opts, req)
		if send {
			if err := enc.Encode(resp); err != nil {
				return err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(opts.Stderr, "mcp stdin error: %v\n", err)
		return err
	}
	return nil
}

func hasID(id json.RawMessage) bool {
	s := strings.TrimSpace(string(id))
	return s != "" && s != "null"
}

func forwardToCloud(ctx context.Context, client *http.Client, endpoint, token string, body []byte) ([]byte, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, false, err
	}
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		return nil, false, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 240 {
			msg = msg[:240]
		}
		return nil, false, fmt.Errorf("cloud MCP returned HTTP %d: %s", resp.StatusCode, msg)
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		var lastData []byte
		sc := bufio.NewScanner(bytes.NewReader(raw))
		for sc.Scan() {
			l := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(l, "data:") {
				payload := strings.TrimSpace(strings.TrimPrefix(l, "data:"))
				if payload != "" && payload != "[DONE]" {
					lastData = []byte(payload)
				}
			}
		}
		if len(lastData) == 0 {
			return nil, false, nil
		}
		return lastData, true, nil
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, false, nil
	}
	return raw, true, nil
}

func handleLocal(opts Options, req rpcRequest) (rpcResponse, bool) {
	if req.Method == "notifications/initialized" || !hasID(req.ID) {
		return rpcResponse{}, false
	}

	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		pv := DefaultProtocolVersion
		if p.ProtocolVersion == "2024-11-05" || p.ProtocolVersion == "2025-03-26" {
			pv = p.ProtocolVersion
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": pv,
				"capabilities": map[string]any{
					"tools": map[string]any{"listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    "leefast-post",
					"version": opts.Version,
				},
			},
		}, true

	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, true

	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": localTools()},
		}, true

	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid tools/call params"},
			}, true
		}
		res, isErr := callLocalTool(opts.Store, p.Name, p.Arguments)
		payload, _ := json.MarshalIndent(res, "", "  ")
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{{
					"type": "text",
					"text": string(payload),
				}},
				"isError": isErr,
			},
		}, true

	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: fmt.Sprintf("method %q not found", req.Method)},
		}, true
	}
}

func localTools() []toolDefinition {
	return []toolDefinition{
		{
			Name:        "post_list_channels",
			Description: "List locally configured publishing channels (secrets omitted).",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "post_dry_run_validate",
			Description: "Validate post text, character limits, Bluesky facets, media, shorteners, duplicate similarity, and hosted X link post estimate with zero side effects.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"content":     map[string]any{"type": "string"},
					"providers":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"first_reply": map[string]any{"type": "string"},
					"media_paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required": []string{"content"},
			},
		},
		{
			Name:        "post_check_media_compliance",
			Description: "Inspect local image or MP4 media headers and verify platform compatibility.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"file_path": map[string]any{"type": "string"},
					"providers": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required": []string{"file_path"},
			},
		},
		{
			Name:        "post_create_draft",
			Description: "Save a draft post in the local queue after preflight validation.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"title":       map[string]any{"type": "string"},
					"content":     map[string]any{"type": "string"},
					"channel_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"first_reply": map[string]any{"type": "string"},
					"media_paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required": []string{"content"},
			},
		},
		{
			Name:        "post_schedule_post",
			Description: "Schedule a post in the local daemon queue with positive-only anti-ban jitter (unless exact=true).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"title":             map[string]any{"type": "string"},
					"content":           map[string]any{"type": "string"},
					"channel_ids":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"scheduled_at":      map[string]any{"type": "string", "description": "RFC3339 timestamp"},
					"exact_launch_mode": map[string]any{"type": "boolean"},
					"first_reply":       map[string]any{"type": "string"},
					"media_paths":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required": []string{"content", "scheduled_at"},
			},
		},
		{
			Name:        "post_list_posts",
			Description: "List posts in the local queue, optionally filtered by status.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"status": map[string]any{"type": "string"},
				},
			},
		},
	}
}

func callLocalTool(store *daemon.Store, name string, rawArgs json.RawMessage) (any, bool) {
	if store == nil {
		return map[string]any{"code": "STORE_UNAVAILABLE", "message": "local store not initialized"}, true
	}

	switch name {
	case "post_list_channels":
		creds, err := store.LoadCredentials()
		if err != nil {
			return map[string]any{"code": "STORE_ERROR", "message": err.Error()}, true
		}
		redacted := make([]daemon.RedactedChannel, len(creds.Channels))
		for i, ch := range creds.Channels {
			redacted[i] = ch.Redacted()
		}
		return map[string]any{"channels": redacted}, false

	case "post_dry_run_validate":
		var args struct {
			Content    string   `json:"content"`
			Providers  []string `json:"providers"`
			FirstReply string   `json:"first_reply"`
			MediaPaths []string `json:"media_paths"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return map[string]any{"code": "INVALID_ARGS", "message": err.Error()}, true
		}
		media, err := inspectMediaPaths(args.MediaPaths)
		if err != nil {
			return map[string]any{"code": "MEDIA_INSPECT_ERROR", "message": err.Error()}, true
		}
		recent := loadRecentContents(store)
		report := postkit.LintPost(postkit.LintRequest{
			Providers:   args.Providers,
			Content:     args.Content,
			FirstReply:  args.FirstReply,
			Media:       media,
			RecentPosts: recent,
		})
		return report, false

	case "post_check_media_compliance":
		var args struct {
			FilePath  string   `json:"file_path"`
			Providers []string `json:"providers"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return map[string]any{"code": "INVALID_ARGS", "message": err.Error()}, true
		}
		info, err := postkit.InspectMediaFile(args.FilePath)
		if err != nil {
			return map[string]any{"code": "MEDIA_INSPECT_ERROR", "message": err.Error()}, true
		}
		reports := postkit.CheckMediaCompliance(info, args.Providers)
		return map[string]any{"media": info, "reports": reports}, false

	case "post_create_draft":
		var args struct {
			Title      string   `json:"title"`
			Content    string   `json:"content"`
			ChannelIDs []string `json:"channel_ids"`
			FirstReply string   `json:"first_reply"`
			MediaPaths []string `json:"media_paths"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return map[string]any{"code": "INVALID_ARGS", "message": err.Error()}, true
		}
		post, lintRep, err := buildAndSaveLocalPost(store, "draft", args.Title, args.Content, args.FirstReply, args.ChannelIDs, args.MediaPaths, nil, false)
		if err != nil {
			return map[string]any{"code": "CREATE_DRAFT_ERROR", "message": err.Error(), "lint": lintRep}, true
		}
		return map[string]any{
			"post":              post,
			"is_published":      false,
			"lint":              lintRep,
			"agent_instruction": "Draft saved locally. Do not claim it is published until a user or scheduled daemon publishes it.",
		}, false

	case "post_schedule_post":
		var args struct {
			Title           string   `json:"title"`
			Content         string   `json:"content"`
			ChannelIDs      []string `json:"channel_ids"`
			ScheduledAt     string   `json:"scheduled_at"`
			ExactLaunchMode bool     `json:"exact_launch_mode"`
			FirstReply      string   `json:"first_reply"`
			MediaPaths      []string `json:"media_paths"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return map[string]any{"code": "INVALID_ARGS", "message": err.Error()}, true
		}
		ts, err := time.Parse(time.RFC3339, args.ScheduledAt)
		if err != nil {
			return map[string]any{"code": "INVALID_SCHEDULE_TIME", "message": "scheduled_at must be RFC3339"}, true
		}
		post, lintRep, err := buildAndSaveLocalPost(store, "schedule", args.Title, args.Content, args.FirstReply, args.ChannelIDs, args.MediaPaths, &ts, args.ExactLaunchMode)
		if err != nil {
			return map[string]any{"code": "SCHEDULE_ERROR", "message": err.Error(), "lint": lintRep}, true
		}
		return map[string]any{
			"post":         post,
			"is_published": false,
			"lint":         lintRep,
		}, false

	case "post_list_posts":
		var args struct {
			Status string `json:"status"`
		}
		if len(bytes.TrimSpace(rawArgs)) > 0 {
			_ = json.Unmarshal(rawArgs, &args)
		}
		q, err := store.LoadQueue()
		if err != nil {
			return map[string]any{"code": "STORE_ERROR", "message": err.Error()}, true
		}
		var out []daemon.LocalPost
		for _, p := range q.Posts {
			if args.Status == "" || string(p.Status) == args.Status {
				out = append(out, p)
			}
		}
		return map[string]any{"posts": out}, false

	default:
		return map[string]any{"code": "UNKNOWN_TOOL", "message": fmt.Sprintf("unknown tool %q", name)}, true
	}
}

func inspectMediaPaths(paths []string) ([]postkit.MediaInfo, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	out := make([]postkit.MediaInfo, 0, len(paths))
	for _, p := range paths {
		info, err := postkit.InspectMediaFile(p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out = append(out, info)
	}
	return out, nil
}

func loadRecentContents(store *daemon.Store) []string {
	q, err := store.LoadQueue()
	if err != nil {
		return nil
	}
	var out []string
	start := 0
	if len(q.Posts) > 25 {
		start = len(q.Posts) - 25
	}
	for _, p := range q.Posts[start:] {
		if strings.TrimSpace(p.MasterContent) != "" {
			out = append(out, p.MasterContent)
		}
	}
	return out
}

func buildAndSaveLocalPost(
	store *daemon.Store,
	mode, title, content, firstReply string,
	channelIDs, mediaPaths []string,
	scheduledAt *time.Time,
	exact bool,
) (daemon.LocalPost, postkit.LintReport, error) {
	creds, err := store.LoadCredentials()
	if err != nil {
		return daemon.LocalPost{}, postkit.LintReport{}, err
	}
	selected, err := resolveChannels(creds.Channels, channelIDs)
	if err != nil {
		return daemon.LocalPost{}, postkit.LintReport{}, err
	}

	media, err := inspectMediaPaths(mediaPaths)
	if err != nil {
		return daemon.LocalPost{}, postkit.LintReport{}, err
	}
	providers := make([]string, len(selected))
	for i, ch := range selected {
		providers[i] = ch.Provider
	}
	lintRep := postkit.LintPost(postkit.LintRequest{
		Providers:   providers,
		Content:     content,
		FirstReply:  firstReply,
		Media:       media,
		RecentPosts: loadRecentContents(store),
	})

	now := time.Now().UTC()
	status := daemon.StatusDraft
	tgtStatus := daemon.TargetDraft
	jitterSec := 0
	if mode == "schedule" {
		status = daemon.StatusScheduled
		tgtStatus = daemon.TargetPending
		jitterSec = int(daemon.ComputeJitter(exact, daemon.DefaultMaxJitter) / time.Second)
	}

	targets := make([]daemon.TargetJob, 0, len(selected))
	for _, ch := range selected {
		segs := []string{content}
		rule, ok := postkit.GetPlatformRule(ch.Provider)
		if ok && rule.SupportsThreads {
			cnt := postkit.CountCharacters(ch.Provider, content)
			if !cnt.Valid {
				split := postkit.SplitThread(content, postkit.ThreadOptions{
					Provider:     ch.Provider,
					Numbering:    postkit.NumberingSuffix,
					PreserveURLs: true,
				})
				if len(split.Segments) > 0 {
					segs = split.Segments
				}
			}
		}
		targets = append(targets, daemon.TargetJob{
			ChannelID:               ch.ID,
			Provider:                ch.Provider,
			Content:                 content,
			ThreadSegments:          segs,
			Status:                  tgtStatus,
			LastPublishedSegmentIdx: -1,
		})
	}

	post := daemon.LocalPost{
		ID:              daemon.NewID("post"),
		Title:           title,
		MasterContent:   content,
		FirstReply:      firstReply,
		MediaPaths:      mediaPaths,
		Mode:            mode,
		Status:          status,
		ScheduledAt:     scheduledAt,
		JitterSeconds:   jitterSec,
		ExactLaunchMode: exact,
		Targets:         targets,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	_, err = store.UpdateQueue(func(q *daemon.QueueFile) error {
		q.Posts = append(q.Posts, post)
		return nil
	})
	return post, lintRep, err
}

func resolveChannels(all []daemon.LocalChannel, ids []string) ([]daemon.LocalChannel, error) {
	if len(ids) == 0 {
		if len(all) == 0 {
			return []daemon.LocalChannel{{ID: "sandbox_local", Provider: "sandbox", Name: "Local Sandbox"}}, nil
		}
		return all, nil
	}
	byID := make(map[string]daemon.LocalChannel, len(all))
	for _, ch := range all {
		byID[ch.ID] = ch
	}
	out := make([]daemon.LocalChannel, 0, len(ids))
	for _, id := range ids {
		ch, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("channel %q not found", id)
		}
		out = append(out, ch)
	}
	return out, nil
}
