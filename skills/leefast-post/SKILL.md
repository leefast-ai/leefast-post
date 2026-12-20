---
name: leefast-post
description: Safe draft-first multi-platform social publishing, zero-side-effect preflight linting, media compliance checks, anti-ban scheduling, and engagement analytics via Leefast Post Remote MCP (OAuth 2.1), local CLI/stdio MCP, n8n community node, and zero-login #import composer handoff.
license: MIT
metadata:
  author: leefast-ai
  homepage: https://post.leefast.com
  repository: https://github.com/leefast-ai/leefast-post
---

# Leefast Post Agent Skill

Use **Leefast Post** (`https://post.leefast.com` and `leefast-post` CLI) to validate, draft, and schedule social posts across platforms safely—without risking account bans, broken links, media rejections, or hallucinated live publishes.

## Non-Negotiable Anti-Hallucination & Security Rules

1. **Draft-first by default (`is_published: false`)**: Use `post_create_draft` (or `leefast-post draft`) unless the user explicitly instructs you to schedule or publish immediately. Remote MCP drafts enter `draft_awaiting_approval` and return an internal review link. Call `post_create_approval_link` to generate a sign-in-free, expiring, revocable client approval link (`https://post.leefast.com/approve/<token>`) to share with any reviewer or client.
2. **Never claim a post is live when `is_published` is `false`**: Always inspect the returned `state`/`status` (`draft`, `draft_awaiting_approval`, `needs_creator_consent`, `scheduled`, `publishing`, `published`, `partially_failed`, `failed`) and relay `approval_url` whenever `agent_instruction` is present.
3. **Never skip preflight validation**: Always run `post_dry_run_validate` (and `post_check_media_compliance` when attaching media) before creating or scheduling a post. Fix character limits, URL shorteners, >85% 7-day duplicate warnings, or codec/aspect issues first.
4. **Never guess channel IDs**: Call `post_list_channels` first. Every cloud workspace includes `@sandbox-preview` (`provider: "sandbox"`) for risk-free end-to-end verification.
5. **Respect TikTok Direct Post rules**: Never preselect a privacy level or auto-enable comment/duet/stitch or bypass commercial content disclosures. TikTok posts initiated over MCP enter `needs_creator_consent` for explicit human confirmation at `approval_url`.
6. **Never inspect or echo raw credentials**: Do not read or print `~/.leefast-post/credentials.json`, `pst_...` API keys, or OAuth Bearer tokens.

---

## Option 1: Remote MCP Server (One-Click OAuth 2.1)

Connect any Streamable HTTP (`2025-03-26`) MCP client directly to:

- **MCP Endpoint**: `https://post.leefast.com/mcp`
- **Auth**: OAuth 2.1 with mandatory PKCE (`S256`; `plain` rejected), Dynamic Client Registration (`/oauth/register`, RFC 7591), CIMD, and RFC 8707 resource isolation (`resource=https://post.leefast.com/mcp`). Scoped API keys (`Authorization: Bearer pst_...`) are also supported.
- **Discovery**:
  - `/.well-known/oauth-protected-resource/mcp` (RFC 9728)
  - `/.well-known/oauth-authorization-server` (RFC 8414)
  - `/.well-known/mcp.json`, `/.well-known/glama.json`, `/.well-known/agent-card.json`
- **Scopes**: `post:read`, `post:draft`, `post:media`, `post:publish`

### Client Quick Connect

```bash
# Claude Code / Claude Desktop
claude mcp add --transport http leefast-post https://post.leefast.com/mcp
```

```json
// Cursor (~/.cursor/mcp.json)
{
  "mcpServers": {
    "leefast-post": {
      "url": "https://post.leefast.com/mcp"
    }
  }
}
```

- **ChatGPT Connectors**: Add MCP Server URL `https://post.leefast.com/mcp` and complete One-click OAuth 2.1.
- **Agent Skills**: `npx skills add leefast-ai/leefast-post`

---

## Option 2: Local Open-Source CLI (`leefast-post`) & stdio MCP

Install the zero-dependency MIT binary:

```bash
# Go install
go install github.com/leefast-ai/leefast-post/cmd/leefast-post@latest

# Homebrew
brew install leefast-ai/tap/leefast-post

# Installer script
curl -fsSL https://post.leefast.com/install.sh | sh
```

### Local vs. Cloud-Bridge stdio MCP

- **Local BYOK stdio MCP** (stores local state in `~/.leefast-post/`; logs strictly to `stderr`; exposes `post_list_channels`, `post_dry_run_validate`, `post_check_media_compliance`, `post_create_draft`, `post_schedule_post`, `post_list_posts`):

```json
{
  "mcpServers": {
    "leefast-post-local": {
      "command": "leefast-post",
      "args": ["mcp", "--local"]
    }
  }
}
```

- **Cloud-Bridge stdio MCP** (for clients that only speak stdio):

```bash
leefast-post auth login --token "$LEEFAST_POST_TOKEN"
leefast-post mcp --cloud
```

### Essential Local CLI Commands

```bash
# List or add local BYOK channels
leefast-post channels list
leefast-post channels add --provider bluesky --name "Personal Bluesky" --handle alice.bsky.social --password "$BSKY_APP_PASSWORD"

# Probe image/video headers and check platform rules
leefast-post media check ./launch-card.png --providers x_byok,bluesky,tiktok

# Zero-side-effect preflight lint
leefast-post publish --local --dry-run --text "Shipping v1.0 today: https://example.com #GoLang"

# Save a local draft, or schedule with +0..300s positive-only anti-ban jitter
leefast-post draft --local --text "Release draft for review"
leefast-post schedule --local --at 2026-12-20T15:00:00Z --text "Scheduled launch post"

# Start the local scheduling daemon
leefast-post daemon
```

---

## 25-Tool Safe Publishing Workflow

Follow this exact sequence: **Discover -> Media & Compliance -> Preflight -> Draft (10-Second Human Approval) -> Schedule & Monitor**.

| Step | Tool | Scope | Purpose |
| --- | --- | --- | --- |
| 1 | `post_list_channels` | `post:read` | List connected channels (`@sandbox-preview` included), `auto_publish_mcp`, and `circuit_open` flags. |
| 1 | `post_get_channel_constraints` | `post:read` | Inspect `provider`, `min_interval_seconds`, `circuit_open`, and trust status for a channel. |
| 1 | `post_quota_status` | `post:read` | Check monthly publishing cap, hosted X link post allowance, and video optimization quota. |
| 1 | `post_list_snippets` | `post:read` | List reusable workspace content snippets (first comments, hashtags, CTAs, disclaimers). |
| 2 | `post_list_media` | `post:read` | Browse active, non-expired uploaded media assets in the workspace library for reuse. |
| 2 | `post_presign_media_upload` | `post:media` | Reserve quota and obtain a short-lived HMAC-signed `upload_url` (`PUT`) for local media. |
| 2 | `post_import_media_from_url` | `post:media` | Stream a public image/video URL into workspace storage (SVG/HTML rejected). |
| 2 | `post_check_media_compliance` | `post:media` | Verify dimensions, file size, duration, and codec against target providers. |
| 3 | `post_dry_run_validate` | `post:draft` | Zero-side-effect lint: X 23-char URL weight, Bluesky graphemes, hashtags, shorteners, 7-day >85% duplicate check, TikTok rules. |
| 4 | `post_create_draft` | `post:draft` | Create `draft_awaiting_approval` (`is_published: false`) with optional per-channel `targets[]` and `first_comment_delay_seconds` (0–3600). |
| 4 | `post_update_draft` | `post:draft` | Update copy, `first_comment`, `media_ids`, schedule, or `targets[]` on an unpublished draft (refuses approved/scheduled/published). |
| 4 | `post_delete_post` | `post:draft` | Delete an unpublished draft or awaiting-approval post in the workspace (refuses publishing/published). |
| 4 | `post_create_approval_link` | `post:draft` | Generate an expiring, revocable, sign-in-free client approval link (`/approve/<token>`, `is_published: false`). |
| 4 | `post_create_tracked_link` | `post:draft` | Create a tracked short link (`/r/<code>`) bound to a post target so outbound clicks aggregate into analytics snapshots. |
| 5 | `post_schedule_post` | `post:publish` | Schedule with RFC3339 `scheduled_at` and optional `first_comment_delay_seconds` (0–3600). Keep `exact_launch_mode: false` for positive-only `+0..300s` anti-ban jitter. |
| 5 | `post_list_posts` | `post:read` | Filter posts by `status`, `channel_id`, `from`, and `to`. |
| 5 | `post_get_post_status` | `post:read` | Inspect per-target `status`, `remote_post_url`, and thread `last_published_segment_idx`. |
| 5 | `post_retry_failed_targets` | `post:publish` | Retry ONLY failed targets and resume threads from checkpoint with zero duplicates. |
| 5 | `post_get_analytics` | `post:read` | Fetch aggregate impressions, engagements, clicks, engagement rate, and per-platform breakdown (`7d`/`30d`/`90d`). |
| 5 | `post_top_performers` | `post:read` | Rank top and worst published posts by engagement rate, impressions, or engagements with copy hook features. |
| 6 | `post_configure_auto_plug` | `post:publish` | List (`post:read`), create, update, or delete Auto-Plug follow-up reply rules (`delay_minutes` or `engagement_threshold`). |
| 6 | `post_manage_evergreen` | `post:publish` | List (`post:read`) or manage recurring weekly Evergreen Queue slots and reusable items (copy variations, cooldown days, anti-spam & quota gated). |
| 6 | `post_schedule_reshare` | `post:publish` | List (`post:read`), schedule, or cancel Auto-RT / Reshare boosts (`1..168h` delay) with optional auto-unboost on X, Bluesky, and Mastodon. |
| 7 | `post_list_inbox` | `post:read` | List unified engagement inbox items (comments, replies, mentions) synced across channels with status counts and reply history. |
| 7 | `post_reply_comment` | `post:publish` | Send a real reply to an inbox item (`editor`, `auto_publish_mcp == 1`, circuit clear, anti-spam guarded). |

### Self-Healing Error Handling

When a Remote MCP tool returns `isError: true`, read `structuredContent`:

```json
{
  "code": "...",
  "retryable": false,
  "field": "...",
  "remediation": "...",
  "suggested_next_tool": "..."
}
```

Follow `remediation` and invoke `suggested_next_tool` instead of blindly retrying writes.

---

## Zero-Login Free Social Tools `#import` Entry

Leefast Hub (`https://leefast.com`) hosts 24 zero-login social utilities (such as the X thread splitter, Bluesky character counter, LinkedIn see-more preview & post formatter, and TikTok/Reels 9:16 safe-zone preview). Agents and external tools can hand off prepared copy directly into the Leefast Post Composer with zero prior login via a URL fragment:

```text
https://post.leefast.com/app/compose#import=<base64url>
```

Encode a UTF-8 JSON payload as unpadded URL-safe Base64 (`+` -> `-`, `/` -> `_`, strip `=`):

```json
{
  "v": 1,
  "text": "1/2 Shipping our pure-Go release today.\n\n2/2 Read the full changelog.",
  "target_provider": "x",
  "platforms": ["x", "bluesky"],
  "thread_segments": [
    "1/2 Shipping our pure-Go release today.",
    "2/2 Read the full changelog."
  ],
  "first_comment": "https://post.leefast.com/cli",
  "source_tool": "x-thread-splitter"
}
```

The web app captures `#import=...` immediately on landing into `sessionStorage`, preserves it across OIDC login, pre-fills Composer text/threads/first-comment, and auto-selects matching channels.

---

## n8n Workflow Automation

For no-code/low-code RSS, webhook, and scheduled digest pipelines, install the official community node package:

```bash
npm install n8n-nodes-leefast-post
```

See `integrations/n8n-nodes-leefast-post/README.md` for credential setup (`pst_...` API key tested against `GET /api/v1/channels`) and `Post`, `Channel`, `Media`, and `Analytics` operations.
