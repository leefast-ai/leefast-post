---
name: leefast-post
description: Safe draft-first multi-platform social publishing, preflight linting, media compliance verification, and scheduling using the leefast-post CLI and MCP tools.
---

# leefast-post Skill

Use `leefast-post` to validate, draft, and schedule social posts across platforms without risking account bans, broken links, or unapproved live posts.

## Core Safety Rules

1. **Draft-first by default**: Prefer `post_create_draft` (or `leefast-post draft`) when preparing content on behalf of a user unless the user explicitly asks to schedule or publish immediately.
2. **Never claim a post is live without verification**: A draft or scheduled item has `is_published: false`. Report the exact status returned by the tool (`draft`, `scheduled`, `published`, or `partial_failed`).
3. **Always preflight before scheduling or publishing**: Run `post_dry_run_validate` (or `leefast-post publish --dry-run`) and fix character limit, duplicate similarity, shortener, or media compliance issues first.
4. **Never inspect or echo credentials**: `~/.leefast-post/credentials.json` holds sensitive API tokens. Never read or print raw secret values.

## MCP Workflow

1. Discover channels with `post_list_channels`.
2. Check media attachments (PNG, JPEG, WebP, GIF, MP4/MOV) with `post_check_media_compliance`.
3. Validate copy, hashtags, URL shorteners, Bluesky UTF-8 facets, and X Link Credit impact with `post_dry_run_validate`.
4. Save a draft via `post_create_draft`, or schedule via `post_schedule_post` (passing RFC3339 `scheduled_at`; leave `exact_launch_mode` false to keep anti-ban jitter active unless exact timing is requested).
5. Inspect queue state with `post_list_posts`.

## CLI Workflow

```bash
# Inspect media compatibility across platforms
leefast-post media check ./clip.mp4 --providers x_byok,bluesky,tiktok

# Zero-side-effect preflight lint
leefast-post publish --local --dry-run --text "Announcement https://example.com"

# Save a local draft
leefast-post draft --local --text "Draft update for review"

# Schedule with positive-only anti-ban jitter (+0..300s)
leefast-post schedule --local --at 2026-12-20T15:00:00Z --text "Scheduled post"

# Run the local scheduling daemon
leefast-post daemon
```
