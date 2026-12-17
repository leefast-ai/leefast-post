package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/leefast-ai/leefast-post/postkit"
)

// CloudClient talks to https://post.leefast.com/api/v1/* with Bearer auth.
type CloudClient struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

// NewCloudClient constructs an SSRF-safe Cloud API client.
func NewCloudClient(baseURL, token string, allowPrivateForTest bool) *CloudClient {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultAPIURL
	}
	return &CloudClient{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		HTTPClient: postkit.NewSafeHTTPClient(postkit.SSRFOptions{
			Timeout:                     30 * time.Second,
			MaxRedirects:                5,
			BlockSchemeDowngrade:        true,
			AllowPrivateNetworksForTest: allowPrivateForTest,
		}),
	}
}

// AuthMeResponse mirrors GET /api/v1/auth/me.
type AuthMeResponse struct {
	Authenticated bool `json:"authenticated"`
	User          *struct {
		ID    string `json:"id"`
		Email string `json:"email"`
		Name  string `json:"name"`
	} `json:"user"`
	Workspace *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Plan string `json:"plan"`
	} `json:"workspace"`
}

// CloudChannel represents a channel DTO returned by GET /api/v1/channels.
type CloudChannel struct {
	ID          string `json:"id"`
	Provider    string `json:"provider"`
	DisplayName string `json:"display_name"`
	Name        string `json:"name,omitempty"`
	Handle      string `json:"handle,omitempty"`
	Status      string `json:"status"`
}

// AuthMe verifies the configured token against GET /api/v1/auth/me.
func (c *CloudClient) AuthMe(ctx context.Context) (AuthMeResponse, error) {
	var out AuthMeResponse
	err := c.do(ctx, http.MethodGet, "/api/v1/auth/me", nil, &out)
	return out, err
}

// ListChannels fetches workspace channels from GET /api/v1/channels.
func (c *CloudClient) ListChannels(ctx context.Context) ([]CloudChannel, error) {
	var res struct {
		Channels []CloudChannel `json:"channels"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/channels", nil, &res); err != nil {
		return nil, err
	}
	for i := range res.Channels {
		if res.Channels[i].DisplayName == "" && res.Channels[i].Name != "" {
			res.Channels[i].DisplayName = res.Channels[i].Name
		}
		if res.Channels[i].Name == "" {
			res.Channels[i].Name = res.Channels[i].DisplayName
		}
	}
	return res.Channels, nil
}

// DryRun runs POST /api/v1/posts/dry-run.
func (c *CloudClient) DryRun(ctx context.Context, payload map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodPost, "/api/v1/posts/dry-run", payload, &out)
	return out, err
}

// CreatePost sends POST /api/v1/posts with optional Idempotency-Key.
func (c *CloudClient) CreatePost(ctx context.Context, payload map[string]any, idempotencyKey string) (map[string]any, error) {
	var out map[string]any
	headers := map[string]string{}
	if idempotencyKey != "" {
		headers["Idempotency-Key"] = idempotencyKey
	}
	err := c.doWithHeaders(ctx, http.MethodPost, "/api/v1/posts", headers, payload, &out)
	return out, err
}

// ListPosts lists posts via GET /api/v1/posts.
func (c *CloudClient) ListPosts(ctx context.Context, status string) (map[string]any, error) {
	path := "/api/v1/posts"
	if status != "" {
		path += "?status=" + url.QueryEscape(status)
	}
	var out map[string]any
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// PresignAndUploadMedia inspects a local file, calls /api/v1/media/presign,
// uploads directly via signed PUT URL, and returns the media_id.
func (c *CloudClient) PresignAndUploadMedia(ctx context.Context, path string) (string, error) {
	info, err := postkit.InspectMediaFile(path)
	if err != nil {
		return "", err
	}
	var presign struct {
		MediaID   string `json:"media_id"`
		UploadURL string `json:"upload_url"`
	}
	err = c.do(ctx, http.MethodPost, "/api/v1/media/presign", map[string]any{
		"filename":     filepath.Base(path),
		"content_type": info.MIMEType,
		"size_bytes":   info.SizeBytes,
	}, &presign)
	if err != nil {
		return "", err
	}

	u, err := postkit.ValidateURL(presign.UploadURL)
	if err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), f)
	if err != nil {
		return "", err
	}
	req.ContentLength = info.SizeBytes
	req.Header.Set("Content-Type", info.MIMEType)
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("media upload failed with HTTP %d", resp.StatusCode)
	}
	return presign.MediaID, nil
}

func (c *CloudClient) do(ctx context.Context, method, path string, body any, out any) error {
	return c.doWithHeaders(ctx, method, path, nil, body, out)
}

func (c *CloudClient) doWithHeaders(ctx context.Context, method, path string, headers map[string]string, body any, out any) error {
	rawURL := c.BaseURL + path
	u, err := postkit.ValidateURL(rawURL)
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(respBytes))
		if len(msg) > 240 {
			msg = msg[:240]
		}
		return fmt.Errorf("cloud API %s %s failed (HTTP %d): %s", method, path, resp.StatusCode, msg)
	}
	if out != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return fmt.Errorf("decode cloud API response: %w", err)
		}
	}
	return nil
}
