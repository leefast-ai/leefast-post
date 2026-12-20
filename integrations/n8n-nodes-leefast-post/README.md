# n8n-nodes-leefast-post

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Official n8n community node for **[Leefast Post](https://post.leefast.com)** — draft-first multi-platform social publishing, zero-side-effect preflight linting, media compliance checks, positive-only anti-ban scheduling (`+0..300s` jitter), and post engagement analytics.

## Features

- **Draft-first anti-hallucination safety**: `Post -> Create Draft` defaults to `draft_awaiting_approval` (`is_published: false`), returning a 10-second human `approval_url` so automated workflows never publish unreviewed copy by accident.
- **Real `post.leefast.com/api/v1/*` coverage**:
  - **Post**: `Create Draft`, `Schedule Post`, `Publish Now`, `Dry-Run Validate`, `Get Status`, `List Posts`, `Retry Failed Targets`
  - **Channel**: `List Connected Channels` (every workspace includes `@sandbox-preview`), `Get TikTok Creator Info`
  - **Media**: `Upload Binary Media` (presign + signed `PUT`), `Attach Media URL`, `Check Media Compliance`
  - **Analytics**: `Get Post Engagement & Recap`, `Refresh Analytics`
- **AI Agent Tool compatible**: Marked `usableAsTool: true` for n8n AI Agent workflows.
- **Zero runtime dependencies**: Uses n8n's built-in HTTP request helpers and `n8n-workflow` peer dependency only.

## Installation

### In n8n UI (Recommended)

1. Open **Settings -> Community Nodes** in your n8n instance.
2. Select **Install a community node**.
3. Enter `n8n-nodes-leefast-post`, accept the confirmation, and select **Install**.

### Via npm (Docker / Custom n8n)

```bash
npm install n8n-nodes-leefast-post
```

## Credentials Setup (API Key)

1. Sign in to [post.leefast.com](https://post.leefast.com) and open **App -> Settings -> API Keys** (`https://post.leefast.com/app/settings`).
2. Create a scoped API key (`pst_...`) with the scopes required by your workflow:
   - `post:read` — list channels, inspect posts, fetch analytics, run credential connectivity test
   - `post:draft` — run `Dry-Run Validate` and `Create Draft`
   - `post:media` — presign uploads, import media URLs, check media compliance
   - `post:publish` — schedule posts, publish immediately, and retry failed targets
3. In n8n, create a **Leefast Post API** credential:
   - **API Key**: paste your `pst_...` token
   - **Base URL**: keep `https://post.leefast.com` (or enter a custom server URL)
4. Click **Test** — n8n verifies connectivity against `GET /api/v1/channels` with `Authorization: Bearer pst_...`.

## Typical Workflows

### 1. RSS / Blog Release -> Dry-Run -> Human-Approved Draft

1. **RSS Feed Trigger** (or **Webhook**) receives a new article title, summary, and hero image URL.
2. **Leefast Post (`Channel -> List Connected Channels`)** fetches target `channel_id` values (including `@sandbox-preview` for safe testing).
3. **Leefast Post (`Media -> Attach Media URL`)** imports the hero image and outputs `{{$json.media_id}}`.
4. **Leefast Post (`Post -> Dry-Run Validate`)** verifies X 23-char URL counts, Bluesky 300-grapheme limits, hashtags, and 7-day duplicate similarity.
5. **Leefast Post (`Post -> Create Draft`)** creates a `draft_awaiting_approval` post with `media_ids` and sends `{{$json.approval_url}}` to Slack or Telegram for a 10-second human sign-off.

### 2. Scheduled Multi-Platform Campaign with Anti-Ban Jitter

1. **Schedule Trigger** prepares campaign copy and binary image assets.
2. **Leefast Post (`Media -> Upload Binary Media`)** presigns and uploads the binary buffer (`data`) via signed `PUT`, returning `media_id`.
3. **Leefast Post (`Media -> Check Media Compliance`)** confirms compatibility for `x_byok,bluesky,linkedin_personal`.
4. **Leefast Post (`Post -> Schedule Post`)** schedules with `exactLaunchMode: false` (default `+0..300s` positive-only anti-ban jitter) and an `Idempotency-Key` so retries never double-post.

### 3. Engagement Recap Digest

1. **Schedule Trigger** (weekly) runs **Leefast Post (`Analytics -> Get Post Engagement & Recap`)** with `days: 7`.
2. Formats `total_published`, `success_rate`, `avg_engagement_rate`, `total_impressions`, `top_performing_posts`, and `worst_performing_posts` into your team digest.

## Development & Local Testing

```bash
npm install
npm run build
npm test
npm pack --dry-run
```

## License

[MIT](LICENSE) © 2026 Leefast AI
