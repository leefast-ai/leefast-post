package daemon

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/leefast-ai/leefast-post/postkit"
)

// PublishError classifies remote API delivery errors.
type PublishError struct {
	StatusCode int
	Permanent  bool
	RetryAfter time.Duration
	Message    string
}

func (e *PublishError) Error() string {
	return e.Message
}

// PublishOutcome records the result of publishing a target (including partial thread progress).
type PublishOutcome struct {
	LastPublishedSegmentIdx int
	LastPublishedRemoteID   string
	RemoteIDs               []string
	RemoteURL               string
}

// Publisher sends posts to local BYOK channel targets over SSRF-safe HTTP.
type Publisher interface {
	PublishTarget(ctx context.Context, ch LocalChannel, post LocalPost, target TargetJob) (PublishOutcome, error)
}

// HTTPPublisher implements Publisher using postkit.NewSafeHTTPClient.
type HTTPPublisher struct {
	Client *http.Client
}

// NewHTTPPublisher constructs a default SSRF-safe Publisher.
func NewHTTPPublisher(allowPrivateForTest bool) *HTTPPublisher {
	return &HTTPPublisher{
		Client: postkit.NewSafeHTTPClient(postkit.SSRFOptions{
			Timeout:                     20 * time.Second,
			MaxRedirects:                5,
			BlockSchemeDowngrade:        true,
			AllowPrivateNetworksForTest: allowPrivateForTest,
		}),
	}
}

// PublishTarget dispatches target to ch's provider API, resuming threads from
// target.LastPublishedSegmentIdx + 1 so already-sent segments are never duplicated.
func (p *HTTPPublisher) PublishTarget(ctx context.Context, ch LocalChannel, post LocalPost, target TargetJob) (PublishOutcome, error) {
	provider := postkit.NormalizeProvider(ch.Provider)
	segments := targetSegments(post, target)
	if len(segments) == 0 {
		return PublishOutcome{LastPublishedSegmentIdx: target.LastPublishedSegmentIdx}, &PublishError{
			Permanent: true,
			Message:   "empty post content",
		}
	}

	out := PublishOutcome{
		LastPublishedSegmentIdx: target.LastPublishedSegmentIdx,
		LastPublishedRemoteID:   target.LastPublishedRemoteID,
		RemoteIDs:               append([]string(nil), target.RemoteIDs...),
		RemoteURL:               target.RemoteURL,
	}
	if out.LastPublishedSegmentIdx < -1 {
		out.LastPublishedSegmentIdx = -1
	}

	switch provider {
	case "sandbox":
		id := "sandbox_" + post.ID
		out.LastPublishedSegmentIdx = len(segments) - 1
		out.LastPublishedRemoteID = id
		out.RemoteIDs = append(out.RemoteIDs, id)
		out.RemoteURL = "local://sandbox/" + post.ID
		return out, nil

	case "bluesky":
		return p.publishBluesky(ctx, ch, segments, out)
	case "mastodon":
		return p.publishMastodon(ctx, ch, post.ID, segments, out)
	case "x_byok":
		return p.publishX(ctx, ch, segments, out)
	case "discord":
		return p.publishDiscord(ctx, ch, segments, out)
	case "slack":
		return p.publishSlack(ctx, ch, segments, out)
	case "telegram":
		return p.publishTelegram(ctx, ch, segments, out)
	case "devto":
		return p.publishDevTo(ctx, ch, post, segments, out)
	case "hashnode":
		return p.publishHashnode(ctx, ch, post, segments, out)
	case "ghost":
		return p.publishGhost(ctx, ch, post, segments, out)
	case "wordpress":
		return p.publishWordPress(ctx, ch, post, segments, out)
	case "webhook":
		return p.publishWebhook(ctx, ch, post, segments, out)
	default:
		return out, &PublishError{
			Permanent: true,
			Message:   fmt.Sprintf("provider %q is not supported for local BYOK publishing", ch.Provider),
		}
	}
}

func targetSegments(post LocalPost, target TargetJob) []string {
	if len(target.ThreadSegments) > 0 {
		return target.ThreadSegments
	}
	if strings.TrimSpace(target.Content) != "" {
		return []string{target.Content}
	}
	if strings.TrimSpace(post.MasterContent) != "" {
		return []string{post.MasterContent}
	}
	return nil
}

func (p *HTTPPublisher) doJSON(ctx context.Context, ch LocalChannel, method, rawURL string, headers map[string]string, body any, out any) (int, error) {
	u, err := postkit.ValidateURL(rawURL)
	if err != nil {
		return 0, &PublishError{Permanent: true, Message: fmt.Sprintf("invalid endpoint url: %v", err)}
	}
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), payload)
	if err != nil {
		return 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := p.Client.Do(req)
	if err != nil {
		return 0, &PublishError{
			Permanent: errors.Is(err, postkit.ErrBlockedAddress) || errors.Is(err, postkit.ErrInvalidURL),
			Message:   RedactSecrets(err.Error(), ch),
		}
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if out != nil && len(respBytes) > 0 {
			if err := json.Unmarshal(respBytes, out); err != nil {
				return resp.StatusCode, fmt.Errorf("decode response: %w", err)
			}
		}
		return resp.StatusCode, nil
	}

	retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
	permanent := resp.StatusCode == http.StatusUnauthorized ||
		resp.StatusCode == http.StatusForbidden ||
		resp.StatusCode == http.StatusBadRequest ||
		resp.StatusCode == http.StatusNotFound ||
		resp.StatusCode == http.StatusUnprocessableEntity
	if resp.StatusCode == http.StatusTooManyRequests {
		permanent = false
	}

	snippet := strings.TrimSpace(string(respBytes))
	if len(snippet) > 240 {
		snippet = snippet[:240]
	}
	return resp.StatusCode, &PublishError{
		StatusCode: resp.StatusCode,
		Permanent:  permanent,
		RetryAfter: retryAfter,
		Message:    RedactSecrets(fmt.Sprintf("HTTP %d: %s", resp.StatusCode, snippet), ch),
	}
}

func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// --- Bluesky (AT Protocol) ---

func (p *HTTPPublisher) publishBluesky(ctx context.Context, ch LocalChannel, segments []string, out PublishOutcome) (PublishOutcome, error) {
	base := strings.TrimRight(ch.BaseURL, "/")
	if base == "" {
		base = "https://bsky.social"
	}
	identifier := ch.Handle
	if identifier == "" {
		identifier = ch.Username
	}
	password := ch.Password
	if password == "" {
		password = ch.Secret
	}
	if password == "" {
		password = ch.Token
	}

	var session struct {
		DID       string `json:"did"`
		AccessJwt string `json:"accessJwt"`
	}
	_, err := p.doJSON(ctx, ch, http.MethodPost, base+"/xrpc/com.atproto.server.createSession", nil, map[string]string{
		"identifier": identifier,
		"password":   password,
	}, &session)
	if err != nil {
		return out, err
	}

	var rootRef, parentRef map[string]string
	if len(out.RemoteIDs) > 0 {
		// Resume thread reply references if stored as "uri|cid"
		if parts := strings.SplitN(out.RemoteIDs[0], "|", 2); len(parts) == 2 {
			rootRef = map[string]string{"uri": parts[0], "cid": parts[1]}
		}
		if parts := strings.SplitN(out.LastPublishedRemoteID, "|", 2); len(parts) == 2 {
			parentRef = map[string]string{"uri": parts[0], "cid": parts[1]}
		}
	}

	for idx := out.LastPublishedSegmentIdx + 1; idx < len(segments); idx++ {
		seg := segments[idx]
		record := map[string]any{
			"$type":     "app.bsky.feed.post",
			"text":      seg,
			"createdAt": time.Now().UTC().Format(time.RFC3339),
		}
		if facets := toBlueskyAPIFacets(postkit.ExtractBlueskyFacets(seg)); len(facets) > 0 {
			record["facets"] = facets
		}
		if rootRef != nil && parentRef != nil {
			record["reply"] = map[string]any{
				"root":   rootRef,
				"parent": parentRef,
			}
		}

		var created struct {
			URI string `json:"uri"`
			CID string `json:"cid"`
		}
		_, err := p.doJSON(ctx, ch, http.MethodPost, base+"/xrpc/com.atproto.repo.createRecord", map[string]string{
			"Authorization": "Bearer " + session.AccessJwt,
		}, map[string]any{
			"repo":       session.DID,
			"collection": "app.bsky.feed.post",
			"record":     record,
		}, &created)
		if err != nil {
			return out, err
		}

		ref := created.URI + "|" + created.CID
		if rootRef == nil {
			rootRef = map[string]string{"uri": created.URI, "cid": created.CID}
		}
		parentRef = map[string]string{"uri": created.URI, "cid": created.CID}
		out.LastPublishedSegmentIdx = idx
		out.LastPublishedRemoteID = ref
		out.RemoteIDs = append(out.RemoteIDs, ref)
		if out.RemoteURL == "" {
			out.RemoteURL = created.URI
		}
	}
	return out, nil
}

func toBlueskyAPIFacets(facets []postkit.BlueskyFacet) []map[string]any {
	if len(facets) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(facets))
	for _, f := range facets {
		var feature map[string]any
		switch f.Type {
		case postkit.FacetLink:
			feature = map[string]any{"$type": "app.bsky.richtext.facet#link", "uri": f.Value}
		case postkit.FacetTag:
			feature = map[string]any{"$type": "app.bsky.richtext.facet#tag", "tag": f.Value}
		case postkit.FacetMention:
			// Mention facets require DID resolution in production; skip unresolved handle or leave link/tag.
			continue
		default:
			continue
		}
		out = append(out, map[string]any{
			"index": map[string]int{
				"byteStart": f.ByteStart,
				"byteEnd":   f.ByteEnd,
			},
			"features": []map[string]any{feature},
		})
	}
	return out
}

// --- Mastodon ---

func (p *HTTPPublisher) publishMastodon(ctx context.Context, ch LocalChannel, postID string, segments []string, out PublishOutcome) (PublishOutcome, error) {
	base := strings.TrimRight(ch.BaseURL, "/")
	if base == "" {
		return out, &PublishError{Permanent: true, Message: "mastodon channel requires base_url"}
	}
	for idx := out.LastPublishedSegmentIdx + 1; idx < len(segments); idx++ {
		body := map[string]any{"status": segments[idx]}
		if out.LastPublishedRemoteID != "" {
			body["in_reply_to_id"] = out.LastPublishedRemoteID
		}
		var res struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		}
		_, err := p.doJSON(ctx, ch, http.MethodPost, base+"/api/v1/statuses", map[string]string{
			"Authorization":   "Bearer " + ch.Token,
			"Idempotency-Key": fmt.Sprintf("%s-%s-%d", postID, ch.ID, idx),
		}, body, &res)
		if err != nil {
			return out, err
		}
		out.LastPublishedSegmentIdx = idx
		out.LastPublishedRemoteID = res.ID
		out.RemoteIDs = append(out.RemoteIDs, res.ID)
		if out.RemoteURL == "" {
			out.RemoteURL = res.URL
		}
	}
	return out, nil
}

// --- X BYOK ---

func (p *HTTPPublisher) publishX(ctx context.Context, ch LocalChannel, segments []string, out PublishOutcome) (PublishOutcome, error) {
	base := strings.TrimRight(ch.BaseURL, "/")
	if base == "" {
		base = "https://api.twitter.com"
	}
	endpoint := base + "/2/tweets"

	for idx := out.LastPublishedSegmentIdx + 1; idx < len(segments); idx++ {
		body := map[string]any{"text": segments[idx]}
		if out.LastPublishedRemoteID != "" {
			body["reply"] = map[string]string{"in_reply_to_tweet_id": out.LastPublishedRemoteID}
		}

		headers := make(map[string]string)
		if ch.ConsumerKey != "" && ch.ConsumerSecret != "" && ch.AccessToken != "" && ch.AccessSecret != "" {
			authHdr, err := signOAuth1Header(http.MethodPost, endpoint, ch.ConsumerKey, ch.ConsumerSecret, ch.AccessToken, ch.AccessSecret)
			if err != nil {
				return out, err
			}
			headers["Authorization"] = authHdr
		} else if ch.Token != "" {
			headers["Authorization"] = "Bearer " + ch.Token
		} else {
			return out, &PublishError{Permanent: true, Message: "x_byok channel requires OAuth2 token or OAuth1 credentials"}
		}

		var res struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		_, err := p.doJSON(ctx, ch, http.MethodPost, endpoint, headers, body, &res)
		if err != nil {
			return out, err
		}
		out.LastPublishedSegmentIdx = idx
		out.LastPublishedRemoteID = res.Data.ID
		out.RemoteIDs = append(out.RemoteIDs, res.Data.ID)
		if out.RemoteURL == "" && res.Data.ID != "" {
			out.RemoteURL = "https://x.com/i/web/status/" + res.Data.ID
		}
	}
	return out, nil
}

func signOAuth1Header(method, rawURL, consumerKey, consumerSecret, token, tokenSecret string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	var nonceBytes [16]byte
	if _, err := rand.Read(nonceBytes[:]); err != nil {
		return "", err
	}
	nonce := hex.EncodeToString(nonceBytes[:])
	ts := strconv.FormatInt(time.Now().Unix(), 10)

	oauthParams := map[string]string{
		"oauth_consumer_key":     consumerKey,
		"oauth_nonce":            nonce,
		"oauth_signature_method": "HMAC-SHA1",
		"oauth_timestamp":        ts,
		"oauth_token":            token,
		"oauth_version":          "1.0",
	}

	keys := make([]string, 0, len(oauthParams))
	for k := range oauthParams {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var paramPairs []string
	for _, k := range keys {
		paramPairs = append(paramPairs, oauthEncode(k)+"="+oauthEncode(oauthParams[k]))
	}
	baseURL := u.Scheme + "://" + u.Host + u.Path
	baseString := strings.ToUpper(method) + "&" + oauthEncode(baseURL) + "&" + oauthEncode(strings.Join(paramPairs, "&"))
	signingKey := oauthEncode(consumerSecret) + "&" + oauthEncode(tokenSecret)

	mac := hmac.New(sha1.New, []byte(signingKey))
	mac.Write([]byte(baseString))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	oauthParams["oauth_signature"] = sig

	keys = append(keys, "oauth_signature")
	sort.Strings(keys)
	var headerParts []string
	for _, k := range keys {
		headerParts = append(headerParts, fmt.Sprintf(`%s="%s"`, oauthEncode(k), oauthEncode(oauthParams[k])))
	}
	return "OAuth " + strings.Join(headerParts, ", "), nil
}

func oauthEncode(s string) string {
	esc := url.QueryEscape(s)
	esc = strings.ReplaceAll(esc, "+", "%20")
	esc = strings.ReplaceAll(esc, "*", "%2A")
	esc = strings.ReplaceAll(esc, "%7E", "~")
	return esc
}

// --- Discord / Slack / Telegram / Webhook ---

func (p *HTTPPublisher) publishDiscord(ctx context.Context, ch LocalChannel, segments []string, out PublishOutcome) (PublishOutcome, error) {
	if ch.BaseURL == "" {
		return out, &PublishError{Permanent: true, Message: "discord channel requires webhook url"}
	}
	for idx := out.LastPublishedSegmentIdx + 1; idx < len(segments); idx++ {
		_, err := p.doJSON(ctx, ch, http.MethodPost, ch.BaseURL, nil, map[string]string{
			"content": segments[idx],
		}, nil)
		if err != nil {
			return out, err
		}
		out.LastPublishedSegmentIdx = idx
		out.LastPublishedRemoteID = fmt.Sprintf("discord_%d", idx)
		out.RemoteIDs = append(out.RemoteIDs, out.LastPublishedRemoteID)
	}
	return out, nil
}

func (p *HTTPPublisher) publishSlack(ctx context.Context, ch LocalChannel, segments []string, out PublishOutcome) (PublishOutcome, error) {
	endpoint := ch.BaseURL
	headers := map[string]string{}
	if endpoint == "" {
		endpoint = "https://slack.com/api/chat.postMessage"
		headers["Authorization"] = "Bearer " + ch.Token
	}
	for idx := out.LastPublishedSegmentIdx + 1; idx < len(segments); idx++ {
		body := map[string]any{"text": segments[idx]}
		if ch.ChatID != "" {
			body["channel"] = ch.ChatID
		}
		_, err := p.doJSON(ctx, ch, http.MethodPost, endpoint, headers, body, nil)
		if err != nil {
			return out, err
		}
		out.LastPublishedSegmentIdx = idx
		out.LastPublishedRemoteID = fmt.Sprintf("slack_%d", idx)
		out.RemoteIDs = append(out.RemoteIDs, out.LastPublishedRemoteID)
	}
	return out, nil
}

func (p *HTTPPublisher) publishTelegram(ctx context.Context, ch LocalChannel, segments []string, out PublishOutcome) (PublishOutcome, error) {
	if ch.Token == "" || ch.ChatID == "" {
		return out, &PublishError{Permanent: true, Message: "telegram channel requires bot token and chat_id"}
	}
	base := strings.TrimRight(ch.BaseURL, "/")
	if base == "" {
		base = "https://api.telegram.org"
	}
	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", base, ch.Token)
	for idx := out.LastPublishedSegmentIdx + 1; idx < len(segments); idx++ {
		var res struct {
			OK     bool `json:"ok"`
			Result struct {
				MessageID int64 `json:"message_id"`
			} `json:"result"`
		}
		_, err := p.doJSON(ctx, ch, http.MethodPost, endpoint, nil, map[string]any{
			"chat_id": ch.ChatID,
			"text":    segments[idx],
		}, &res)
		if err != nil {
			return out, err
		}
		id := strconv.FormatInt(res.Result.MessageID, 10)
		out.LastPublishedSegmentIdx = idx
		out.LastPublishedRemoteID = id
		out.RemoteIDs = append(out.RemoteIDs, id)
	}
	return out, nil
}

func (p *HTTPPublisher) publishWebhook(ctx context.Context, ch LocalChannel, post LocalPost, segments []string, out PublishOutcome) (PublishOutcome, error) {
	if ch.BaseURL == "" {
		return out, &PublishError{Permanent: true, Message: "webhook channel requires url"}
	}
	payloadObj := map[string]any{
		"post_id":  post.ID,
		"title":    post.Title,
		"content":  strings.Join(segments, "\n\n"),
		"segments": segments,
		"sent_at":  time.Now().UTC().Format(time.RFC3339),
	}
	raw, err := json.Marshal(payloadObj)
	if err != nil {
		return out, err
	}
	headers := map[string]string{}
	if ch.Secret != "" {
		mac := hmac.New(sha256.New, []byte(ch.Secret))
		mac.Write(raw)
		headers["X-Leefast-Signature"] = "sha256=" + hex.EncodeToString(mac.Sum(nil))
	}
	u, err := postkit.ValidateURL(ch.BaseURL)
	if err != nil {
		return out, &PublishError{Permanent: true, Message: err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := p.Client.Do(req)
	if err != nil {
		return out, &PublishError{Message: RedactSecrets(err.Error(), ch)}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return out, &PublishError{
			StatusCode: resp.StatusCode,
			Permanent:  resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 429,
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
			Message:    fmt.Sprintf("webhook returned HTTP %d", resp.StatusCode),
		}
	}
	out.LastPublishedSegmentIdx = len(segments) - 1
	out.LastPublishedRemoteID = "webhook_" + post.ID
	out.RemoteIDs = append(out.RemoteIDs, out.LastPublishedRemoteID)
	out.RemoteURL = ch.BaseURL
	return out, nil
}

// --- Dev.to / Hashnode / Ghost / WordPress ---

func (p *HTTPPublisher) publishDevTo(ctx context.Context, ch LocalChannel, post LocalPost, segments []string, out PublishOutcome) (PublishOutcome, error) {
	base := strings.TrimRight(ch.BaseURL, "/")
	if base == "" {
		base = "https://dev.to"
	}
	title := strings.TrimSpace(post.Title)
	if title == "" {
		title = deriveTitle(segments[0])
	}
	var res struct {
		ID  int64  `json:"id"`
		URL string `json:"url"`
	}
	_, err := p.doJSON(ctx, ch, http.MethodPost, base+"/api/articles", map[string]string{
		"api-key": ch.Token,
	}, map[string]any{
		"article": map[string]any{
			"title":         title,
			"body_markdown": strings.Join(segments, "\n\n"),
			"published":     true,
		},
	}, &res)
	if err != nil {
		return out, err
	}
	out.LastPublishedSegmentIdx = len(segments) - 1
	out.LastPublishedRemoteID = strconv.FormatInt(res.ID, 10)
	out.RemoteIDs = append(out.RemoteIDs, out.LastPublishedRemoteID)
	out.RemoteURL = res.URL
	return out, nil
}

func (p *HTTPPublisher) publishHashnode(ctx context.Context, ch LocalChannel, post LocalPost, segments []string, out PublishOutcome) (PublishOutcome, error) {
	base := strings.TrimRight(ch.BaseURL, "/")
	if base == "" {
		base = "https://gql.hashnode.com"
	}
	pubID := ch.Extra["publication_id"]
	if pubID == "" {
		pubID = ch.ChatID
	}
	title := strings.TrimSpace(post.Title)
	if title == "" {
		title = deriveTitle(segments[0])
	}
	query := `mutation PublishPost($input: PublishPostInput!) { publishPost(input: $input) { post { id url } } }`
	var res struct {
		Data struct {
			PublishPost struct {
				Post struct {
					ID  string `json:"id"`
					URL string `json:"url"`
				} `json:"post"`
			} `json:"publishPost"`
		} `json:"data"`
	}
	_, err := p.doJSON(ctx, ch, http.MethodPost, base, map[string]string{
		"Authorization": ch.Token,
	}, map[string]any{
		"query": query,
		"variables": map[string]any{
			"input": map[string]any{
				"publicationId":   pubID,
				"title":           title,
				"contentMarkdown": strings.Join(segments, "\n\n"),
			},
		},
	}, &res)
	if err != nil {
		return out, err
	}
	out.LastPublishedSegmentIdx = len(segments) - 1
	out.LastPublishedRemoteID = res.Data.PublishPost.Post.ID
	out.RemoteIDs = append(out.RemoteIDs, out.LastPublishedRemoteID)
	out.RemoteURL = res.Data.PublishPost.Post.URL
	return out, nil
}

func (p *HTTPPublisher) publishGhost(ctx context.Context, ch LocalChannel, post LocalPost, segments []string, out PublishOutcome) (PublishOutcome, error) {
	base := strings.TrimRight(ch.BaseURL, "/")
	if base == "" {
		return out, &PublishError{Permanent: true, Message: "ghost channel requires base_url"}
	}
	jwtToken, err := signGhostAdminJWT(ch.Token, time.Now())
	if err != nil {
		return out, &PublishError{Permanent: true, Message: err.Error()}
	}
	title := strings.TrimSpace(post.Title)
	if title == "" {
		title = deriveTitle(segments[0])
	}
	htmlBody := "<p>" + strings.ReplaceAll(strings.Join(segments, "\n\n"), "\n\n", "</p><p>") + "</p>"
	var res struct {
		Posts []struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		} `json:"posts"`
	}
	_, err = p.doJSON(ctx, ch, http.MethodPost, base+"/ghost/api/admin/posts/?source=html", map[string]string{
		"Authorization": "Ghost " + jwtToken,
	}, map[string]any{
		"posts": []map[string]any{{
			"title":  title,
			"html":   htmlBody,
			"status": "published",
		}},
	}, &res)
	if err != nil {
		return out, err
	}
	out.LastPublishedSegmentIdx = len(segments) - 1
	if len(res.Posts) > 0 {
		out.LastPublishedRemoteID = res.Posts[0].ID
		out.RemoteIDs = append(out.RemoteIDs, res.Posts[0].ID)
		out.RemoteURL = res.Posts[0].URL
	}
	return out, nil
}

func signGhostAdminJWT(adminKey string, now time.Time) (string, error) {
	parts := strings.SplitN(adminKey, ":", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", errors.New("ghost admin api key must be in <id>:<hex_secret> format")
	}
	secretBytes, err := hex.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("invalid ghost secret hex: %w", err)
	}
	header, _ := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT", "kid": parts[0]})
	payload, _ := json.Marshal(map[string]any{
		"iat": now.Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
		"aud": "/admin/",
	})
	signingInput := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, secretBytes)
	mac.Write([]byte(signingInput))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sig, nil
}

func (p *HTTPPublisher) publishWordPress(ctx context.Context, ch LocalChannel, post LocalPost, segments []string, out PublishOutcome) (PublishOutcome, error) {
	base := strings.TrimRight(ch.BaseURL, "/")
	if base == "" {
		return out, &PublishError{Permanent: true, Message: "wordpress channel requires base_url"}
	}
	title := strings.TrimSpace(post.Title)
	if title == "" {
		title = deriveTitle(segments[0])
	}
	pass := ch.Password
	if pass == "" {
		pass = ch.Token
	}
	creds := base64.StdEncoding.EncodeToString([]byte(ch.Username + ":" + pass))
	var res struct {
		ID   int64  `json:"id"`
		Link string `json:"link"`
	}
	_, err := p.doJSON(ctx, ch, http.MethodPost, base+"/wp-json/wp/v2/posts", map[string]string{
		"Authorization": "Basic " + creds,
	}, map[string]any{
		"title":   title,
		"content": strings.Join(segments, "\n\n"),
		"status":  "publish",
	}, &res)
	if err != nil {
		return out, err
	}
	out.LastPublishedSegmentIdx = len(segments) - 1
	out.LastPublishedRemoteID = strconv.FormatInt(res.ID, 10)
	out.RemoteIDs = append(out.RemoteIDs, out.LastPublishedRemoteID)
	out.RemoteURL = res.Link
	return out, nil
}

func deriveTitle(s string) string {
	line := strings.TrimSpace(strings.SplitN(s, "\n", 2)[0])
	if len(line) > 80 {
		line = strings.TrimSpace(line[:80])
	}
	if line == "" {
		return "Untitled Post"
	}
	return line
}
