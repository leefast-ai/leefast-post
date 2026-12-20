# leefast-post

[![CI](https://github.com/leefast-ai/leefast-post/actions/workflows/ci.yml/badge.svg)](https://github.com/leefast-ai/leefast-post/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/leefast-ai/leefast-post/postkit.svg)](https://pkg.go.dev/github.com/leefast-ai/leefast-post/postkit)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Pure Go standard library. Zero third-party dependencies. Multi-platform social publishing CLI, local scheduling daemon, stdio MCP server, and reusable `postkit` Go library.

`leefast-post` validates post limits, extracts Bluesky UTF-8 facets, splits threads deterministically, inspects PNG/JPEG/WebP/GIF/MP4 headers for platform compliance, and runs a lightweight local BYOK scheduler on your machine.

## Install

```bash
go install github.com/leefast-ai/leefast-post/cmd/leefast-post@latest
```

```bash
brew install leefast-ai/tap/leefast-post
```

Install the companion AI Agent Skill:

```bash
npx skills add leefast-ai/leefast-post
```

## Quickstart (`leefast-post daemon`)

1. Add one or more local BYOK channels (stored in `~/.leefast-post/credentials.json` with `0600` permissions):

```bash
leefast-post channels add \
  --provider bluesky \
  --name "Personal Bluesky" \
  --handle alice.bsky.social \
  --password "$BSKY_APP_PASSWORD"

leefast-post channels add \
  --provider mastodon \
  --name "Mastodon" \
  --url https://mastodon.social \
  --token "$MASTODON_TOKEN"
```

2. Validate text, links, and media before scheduling:

```bash
leefast-post media check ./launch-card.png --providers x_byok,bluesky,tiktok
leefast-post publish --local --dry-run --text "Shipping pure-Go social publishing today: https://example.com #GoLang"
```

3. Save a draft or schedule a post with positive-only anti-ban jitter (`+0..300s`, or `--exact` for exact launch):

```bash
leefast-post draft --local --text "Draft release notes for review"
leefast-post schedule --local --at 2026-12-20T15:00:00Z --text "Scheduled release post"
```

4. Start the local scheduling daemon:

```bash
leefast-post daemon
```

## Local stdio MCP

Launch `leefast-post mcp` in Claude Desktop, Cursor, or any MCP client over stdin/stdout (logs go strictly to `stderr`):

```json
{
  "mcpServers": {
    "leefast-post": {
      "command": "leefast-post",
      "args": ["mcp", "--local"]
    }
  }
}
```

Local mode exposes `post_list_channels`, `post_dry_run_validate`, `post_check_media_compliance`, `post_create_draft`, `post_schedule_post`, and `post_list_posts`.

To bridge stdio MCP to Leefast Post Cloud after running `leefast-post auth login`:

```bash
leefast-post mcp --cloud
```

## `postkit` Go library

```go
package main

import (
	"fmt"

	"github.com/leefast-ai/leefast-post/postkit"
)

func main() {
	report := postkit.LintPost(postkit.LintRequest{
		Providers: []string{"x_byok", "bluesky"},
		Content:   "Pure Go post validation at https://example.com #Go",
	})
	fmt.Println("valid:", report.Valid, "x_link_credits:", report.XLinkCreditsEstimated)
}
```

```bash
go get github.com/leefast-ai/leefast-post/postkit
```

## Local open-source CLI vs. Leefast Post Cloud

| | Open-source local CLI (`leefast-post`) | Leefast Post Cloud (`https://post.leefast.com`) |
| --- | --- | --- |
| Where it runs | Single machine (`~/.leefast-post/`) | Hosted 24/7 cloud scheduler |
| Dependency policy | Pure Go stdlib only | Managed infrastructure |
| Platforms | Tier-1 open & BYOK APIs (Bluesky, Mastodon, Dev.to, Hashnode, Ghost, WordPress, Discord, Slack, Telegram, Webhook, X BYOK) | Built-in connectors + OAuth 2.0 managed platforms (LinkedIn, Threads, TikTok, YouTube, Instagram, Facebook, Pinterest) |
| Media handling | Local header probe & compliance checks | Signed media upload/pull, Pad/Crop & Quote/Code Card tools |
| MCP | Local stdio process | Hosted Remote MCP (`https://post.leefast.com/mcp`) with OAuth 2.1 |
| Approval workflow | Local drafts & daemon queue | Mobile 10-second Approval Cards, team RBAC & analytics |

## n8n Community Node (`n8n-nodes-leefast-post`)

Automate RSS/webhook-to-draft workflows, media presign/import, compliance checks, anti-ban scheduling, and engagement recaps in n8n:

```bash
npm install n8n-nodes-leefast-post
```

Source and workflow guides live in [`integrations/n8n-nodes-leefast-post/`](integrations/n8n-nodes-leefast-post/README.md).

## License

[MIT](LICENSE) © 2026 Leefast AI
