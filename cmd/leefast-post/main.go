package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/leefast-ai/leefast-post/internal/daemon"
	"github.com/leefast-ai/leefast-post/internal/localmcp"
	"github.com/leefast-ai/leefast-post/postkit"
)

var (
	version = "0.1.0"
	commit  = "dev"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printRootHelp(stdout)
		return 0
	}

	switch args[0] {
	case "-h", "--help", "help":
		printRootHelp(stdout)
		return 0
	case "-v", "--version", "version":
		fmt.Fprintf(stdout, "leefast-post %s (%s)\n", version, commit)
		return 0
	case "auth":
		return runAuth(args[1:], stdout, stderr)
	case "channels":
		return runChannels(args[1:], stdout, stderr)
	case "draft":
		return runPostCommand("draft", args[1:], stdout, stderr)
	case "schedule":
		return runPostCommand("schedule", args[1:], stdout, stderr)
	case "publish":
		return runPostCommand("publish", args[1:], stdout, stderr)
	case "daemon":
		return runDaemon(args[1:], stdout, stderr)
	case "media":
		return runMedia(args[1:], stdout, stderr)
	case "mcp":
		return runMCP(args[1:], stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		printRootHelp(stderr)
		return 2
	}
}

func printRootHelp(w io.Writer) {
	fmt.Fprint(w, `leefast-post — Multi-platform social publishing, scheduling, media compliance, and MCP CLI

Usage:
  leefast-post <command> [flags]

Commands:
  auth       Manage cloud authentication (login, status, logout)
  channels   Manage local BYOK or cloud publishing channels (list, add, remove)
  draft      Validate and save a draft post
  schedule   Validate and schedule a post with anti-ban jitter
  publish    Validate and publish a post immediately (or --dry-run)
  daemon     Run the local single-machine scheduling daemon
  media      Inspect images/videos and check platform compliance (media check)
  mcp        Start the stdio JSON-RPC 2.0 MCP server (--local or --cloud)
  version    Print CLI version

Run "leefast-post <command> --help" for command flags.
`)
}

func openStore(stderr io.Writer) (*daemon.Store, bool) {
	st, err := daemon.NewStore("")
	if err != nil {
		fmt.Fprintf(stderr, "error opening local store: %v\n", err)
		return nil, false
	}
	return st, true
}

func runAuth(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(stdout, `Usage:
  leefast-post auth login --token <api_key_or_token> [--api-url https://post.leefast.com] [--no-verify]
  leefast-post auth status [--json]
  leefast-post auth logout
`)
		return 0
	}

	switch args[0] {
	case "login":
		fs := flag.NewFlagSet("auth login", flag.ContinueOnError)
		fs.SetOutput(stderr)
		token := fs.String("token", "", "API key or Bearer token")
		apiURL := fs.String("api-url", daemon.DefaultAPIURL, "Cloud API base URL")
		noVerify := fs.Bool("no-verify", false, "Skip live /api/v1/auth/me verification")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		tok := strings.TrimSpace(*token)
		if tok == "" {
			tok = strings.TrimSpace(os.Getenv("LEEFAST_POST_TOKEN"))
		}
		if tok == "" {
			fmt.Fprintln(stderr, "error: --token or LEEFAST_POST_TOKEN is required")
			return 2
		}
		if _, err := postkit.ValidateURL(*apiURL); err != nil {
			fmt.Fprintf(stderr, "error: invalid --api-url: %v\n", err)
			return 2
		}

		auth := &daemon.CloudAuth{
			APIURL:    strings.TrimRight(*apiURL, "/"),
			Token:     tok,
			UpdatedAt: time.Now().UTC(),
		}
		if !*noVerify {
			client := daemon.NewCloudClient(*apiURL, tok, false)
			me, err := client.AuthMe(context.Background())
			if err != nil {
				fmt.Fprintf(stderr, "error verifying credentials: %v\n", err)
				return 1
			}
			if !me.Authenticated {
				fmt.Fprintln(stderr, "error: token rejected by server (unauthenticated)")
				return 1
			}
			if me.User != nil {
				auth.UserEmail = me.User.Email
			}
			if me.Workspace != nil {
				auth.WorkspaceID = me.Workspace.ID
				auth.WorkspaceName = me.Workspace.Name
			}
		}

		st, ok := openStore(stderr)
		if !ok {
			return 1
		}
		if _, err := st.UpdateCredentials(func(c *daemon.CredentialsFile) error {
			c.Cloud = auth
			return nil
		}); err != nil {
			fmt.Fprintf(stderr, "error saving credentials: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Authenticated against %s\n", auth.APIURL)
		return 0

	case "status":
		fs := flag.NewFlagSet("auth status", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "Output JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		st, ok := openStore(stderr)
		if !ok {
			return 1
		}
		creds, err := st.LoadCredentials()
		if err != nil {
			fmt.Fprintf(stderr, "error reading credentials: %v\n", err)
			return 1
		}
		out := map[string]any{
			"cloud_authenticated": creds.Cloud != nil && creds.Cloud.Token != "",
			"local_channels":      len(creds.Channels),
		}
		if creds.Cloud != nil {
			out["api_url"] = creds.Cloud.APIURL
			out["user_email"] = creds.Cloud.UserEmail
			out["workspace_id"] = creds.Cloud.WorkspaceID
			out["workspace_name"] = creds.Cloud.WorkspaceName
		}
		if *asJSON {
			printJSON(stdout, out)
			return 0
		}
		if creds.Cloud != nil && creds.Cloud.Token != "" {
			fmt.Fprintf(stdout, "Cloud: authenticated (%s", creds.Cloud.APIURL)
			if creds.Cloud.UserEmail != "" {
				fmt.Fprintf(stdout, ", %s", creds.Cloud.UserEmail)
			}
			fmt.Fprintln(stdout, ")")
		} else {
			fmt.Fprintln(stdout, "Cloud: not authenticated")
		}
		fmt.Fprintf(stdout, "Local BYOK channels: %d\n", len(creds.Channels))
		return 0

	case "logout":
		st, ok := openStore(stderr)
		if !ok {
			return 1
		}
		if _, err := st.UpdateCredentials(func(c *daemon.CredentialsFile) error {
			c.Cloud = nil
			return nil
		}); err != nil {
			fmt.Fprintf(stderr, "error clearing cloud credentials: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "Logged out of cloud credentials (local BYOK channels preserved).")
		return 0

	default:
		fmt.Fprintf(stderr, "unknown auth subcommand %q\n", args[0])
		return 2
	}
}

func runChannels(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(stdout, `Usage:
  leefast-post channels list [--cloud|--local] [--json]
  leefast-post channels add --provider <name> --name <label> [flags]
  leefast-post channels remove <id>

Supported local BYOK providers:
  sandbox, bluesky, mastodon, x_byok, discord, slack, telegram,
  devto, hashnode, ghost, wordpress, webhook
`)
		return 0
	}

	switch args[0] {
	case "list":
		fs := flag.NewFlagSet("channels list", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cloud := fs.Bool("cloud", false, "List channels from cloud workspace")
		local := fs.Bool("local", false, "List local BYOK channels")
		asJSON := fs.Bool("json", false, "Output JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		st, ok := openStore(stderr)
		if !ok {
			return 1
		}
		creds, err := st.LoadCredentials()
		if err != nil {
			fmt.Fprintf(stderr, "error loading credentials: %v\n", err)
			return 1
		}
		if *cloud && !*local {
			if creds.Cloud == nil || creds.Cloud.Token == "" {
				fmt.Fprintln(stderr, "error: cloud credentials not configured; run leefast-post auth login")
				return 1
			}
			client := daemon.NewCloudClient(creds.Cloud.APIURL, creds.Cloud.Token, false)
			channels, err := client.ListChannels(context.Background())
			if err != nil {
				fmt.Fprintf(stderr, "error fetching cloud channels: %v\n", err)
				return 1
			}
			if *asJSON {
				printJSON(stdout, map[string]any{"channels": channels})
				return 0
			}
			for _, ch := range channels {
				label := ch.DisplayName
				if label == "" {
					label = ch.Name
				}
				fmt.Fprintf(stdout, "%s\t%s\t%s\t(%s)\n", ch.ID, ch.Provider, label, ch.Status)
			}
			return 0
		}

		redacted := make([]daemon.RedactedChannel, len(creds.Channels))
		for i, ch := range creds.Channels {
			redacted[i] = ch.Redacted()
		}
		if *asJSON {
			printJSON(stdout, map[string]any{"channels": redacted})
			return 0
		}
		if len(redacted) == 0 {
			fmt.Fprintln(stdout, "No local channels configured. Add one with: leefast-post channels add --provider sandbox --name Preview")
			return 0
		}
		for _, ch := range redacted {
			fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\n", ch.ID, ch.Provider, ch.Name, ch.Handle)
		}
		return 0

	case "add":
		fs := flag.NewFlagSet("channels add", flag.ContinueOnError)
		fs.SetOutput(stderr)
		provider := fs.String("provider", "", "Provider name (e.g. bluesky, mastodon, x_byok, discord, slack, telegram, devto, hashnode, ghost, wordpress, webhook, sandbox)")
		name := fs.String("name", "", "Display label for the channel")
		handle := fs.String("handle", "", "Account handle or identifier")
		baseURL := fs.String("url", "", "Instance or webhook URL")
		token := fs.String("token", "", "API token or bot token")
		secret := fs.String("secret", "", "Webhook signing secret or app password")
		username := fs.String("username", "", "Username (WordPress/Bluesky)")
		password := fs.String("password", "", "Password or app password")
		chatID := fs.String("chat-id", "", "Telegram chat ID or Slack channel ID")
		pubID := fs.String("pub-id", "", "Hashnode publication ID")
		consumerKey := fs.String("consumer-key", "", "X OAuth 1.0a consumer key")
		consumerSecret := fs.String("consumer-secret", "", "X OAuth 1.0a consumer secret")
		accessToken := fs.String("access-token", "", "X OAuth 1.0a access token")
		accessSecret := fs.String("access-secret", "", "X OAuth 1.0a access secret")
		asJSON := fs.Bool("json", false, "Output JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}

		norm := postkit.NormalizeProvider(*provider)
		if norm == "" {
			fmt.Fprintln(stderr, "error: --provider is required")
			return 2
		}
		if _, ok := postkit.GetPlatformRule(norm); !ok {
			fmt.Fprintf(stderr, "error: unknown provider %q\n", *provider)
			return 2
		}
		if *baseURL != "" {
			if _, err := postkit.ValidateURL(*baseURL); err != nil {
				fmt.Fprintf(stderr, "error: invalid --url: %v\n", err)
				return 2
			}
		}
		label := strings.TrimSpace(*name)
		if label == "" {
			label = norm
		}

		var extra map[string]string
		if *pubID != "" {
			extra = map[string]string{"publication_id": *pubID}
		}

		ch := daemon.LocalChannel{
			ID:             daemon.NewID("ch"),
			Provider:       norm,
			Name:           label,
			Handle:         *handle,
			BaseURL:        strings.TrimRight(*baseURL, "/"),
			Token:          *token,
			Secret:         *secret,
			Username:       *username,
			Password:       *password,
			ChatID:         *chatID,
			ConsumerKey:    *consumerKey,
			ConsumerSecret: *consumerSecret,
			AccessToken:    *accessToken,
			AccessSecret:   *accessSecret,
			Extra:          extra,
			CreatedAt:      time.Now().UTC(),
		}

		st, ok := openStore(stderr)
		if !ok {
			return 1
		}
		if _, err := st.UpdateCredentials(func(c *daemon.CredentialsFile) error {
			c.Channels = append(c.Channels, ch)
			return nil
		}); err != nil {
			fmt.Fprintf(stderr, "error saving channel: %v\n", err)
			return 1
		}
		if *asJSON {
			printJSON(stdout, ch.Redacted())
			return 0
		}
		fmt.Fprintf(stdout, "Added channel %s (%s: %s)\n", ch.ID, ch.Provider, ch.Name)
		return 0

	case "remove":
		if len(args) < 2 {
			fmt.Fprintln(stderr, "usage: leefast-post channels remove <channel_id>")
			return 2
		}
		targetID := args[1]
		st, ok := openStore(stderr)
		if !ok {
			return 1
		}
		found := false
		if _, err := st.UpdateCredentials(func(c *daemon.CredentialsFile) error {
			next := make([]daemon.LocalChannel, 0, len(c.Channels))
			for _, ch := range c.Channels {
				if ch.ID == targetID {
					found = true
					continue
				}
				next = append(next, ch)
			}
			c.Channels = next
			return nil
		}); err != nil {
			fmt.Fprintf(stderr, "error removing channel: %v\n", err)
			return 1
		}
		if !found {
			fmt.Fprintf(stderr, "channel %q not found\n", targetID)
			return 1
		}
		fmt.Fprintf(stdout, "Removed channel %s\n", targetID)
		return 0

	default:
		fmt.Fprintf(stderr, "unknown channels subcommand %q\n", args[0])
		return 2
	}
}

func runPostCommand(mode string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(mode, flag.ContinueOnError)
	fs.SetOutput(stderr)
	text := fs.String("text", "", "Post content text")
	title := fs.String("title", "", "Optional article title (Dev.to/Hashnode/Ghost/WordPress)")
	channelsArg := fs.String("channels", "", "Comma-separated channel IDs (default: all configured channels)")
	mediaArg := fs.String("media", "", "Comma-separated local media file paths")
	firstReply := fs.String("first-reply", "", "Optional first reply text")
	at := fs.String("at", "", "Schedule timestamp in RFC3339 (required for schedule)")
	exact := fs.Bool("exact", false, "Disable random anti-ban jitter for exact scheduled launch")
	dryRun := fs.Bool("dry-run", false, "Validate post without saving or publishing")
	cloud := fs.Bool("cloud", false, "Send to Leefast Post Cloud API")
	local := fs.Bool("local", false, "Use local BYOK store and daemon")
	asJSON := fs.Bool("json", false, "Output JSON")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	channelIDs := splitCSV(*channelsArg)
	mediaPaths := splitCSV(*mediaArg)

	var scheduledAt *time.Time
	if mode == "schedule" && !*dryRun {
		if strings.TrimSpace(*at) == "" {
			fmt.Fprintln(stderr, "error: --at <RFC3339> is required for schedule")
			return 2
		}
		ts, err := time.Parse(time.RFC3339, *at)
		if err != nil {
			fmt.Fprintf(stderr, "error: invalid --at timestamp (expected RFC3339): %v\n", err)
			return 2
		}
		scheduledAt = &ts
	}

	st, ok := openStore(stderr)
	if !ok {
		return 1
	}
	creds, err := st.LoadCredentials()
	if err != nil {
		fmt.Fprintf(stderr, "error reading store: %v\n", err)
		return 1
	}

	useCloud := *cloud || (!*local && creds.Cloud != nil && creds.Cloud.Token != "" && len(creds.Channels) == 0)
	if useCloud {
		return runCloudPost(mode, creds, *title, *text, *firstReply, channelIDs, mediaPaths, scheduledAt, *exact, *dryRun, *asJSON, stdout, stderr)
	}

	selected, err := filterLocalChannels(creds.Channels, channelIDs)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	mediaInfos := make([]postkit.MediaInfo, 0, len(mediaPaths))
	for _, mp := range mediaPaths {
		info, err := postkit.InspectMediaFile(mp)
		if err != nil {
			fmt.Fprintf(stderr, "error inspecting media %s: %v\n", mp, err)
			return 1
		}
		mediaInfos = append(mediaInfos, info)
	}

	providers := make([]string, len(selected))
	for i, ch := range selected {
		providers[i] = ch.Provider
	}
	q, _ := st.LoadQueue()
	var recent []string
	for _, p := range q.Posts {
		recent = append(recent, p.MasterContent)
	}
	lintRep := postkit.LintPost(postkit.LintRequest{
		Providers:   providers,
		Content:     *text,
		FirstReply:  *firstReply,
		Media:       mediaInfos,
		RecentPosts: recent,
	})

	if *dryRun {
		if *asJSON {
			printJSON(stdout, lintRep)
		} else {
			fmt.Fprintf(stdout, "Dry-run valid=%v warnings=%d x_link_credits=%d\n", lintRep.Valid, len(lintRep.Warnings), lintRep.XLinkCreditsEstimated)
			for _, w := range lintRep.Warnings {
				fmt.Fprintf(stdout, "  [%s] %s: %s\n", w.Severity, w.Code, w.Message)
			}
		}
		if !lintRep.Valid {
			return 1
		}
		return 0
	}

	if !lintRep.Valid {
		if *asJSON {
			printJSON(stdout, map[string]any{"error": "preflight validation failed", "lint": lintRep})
		} else {
			fmt.Fprintln(stderr, "preflight validation failed:")
			for _, w := range lintRep.Warnings {
				fmt.Fprintf(stderr, "  [%s] %s: %s\n", w.Severity, w.Code, w.Message)
			}
		}
		return 1
	}

	now := time.Now().UTC()
	postStatus := daemon.StatusDraft
	tgtStatus := daemon.TargetDraft
	jitterSec := 0
	if mode == "schedule" {
		postStatus = daemon.StatusScheduled
		tgtStatus = daemon.TargetPending
		jitterSec = int(daemon.ComputeJitter(*exact, daemon.DefaultMaxJitter) / time.Second)
	} else if mode == "publish" {
		postStatus = daemon.StatusPublishing
		tgtStatus = daemon.TargetPending
	}

	targets := make([]daemon.TargetJob, 0, len(selected))
	for _, ch := range selected {
		segs := []string{*text}
		if rule, ok := postkit.GetPlatformRule(ch.Provider); ok && rule.SupportsThreads {
			if cnt := postkit.CountCharacters(ch.Provider, *text); !cnt.Valid {
				split := postkit.SplitThread(*text, postkit.ThreadOptions{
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
			Content:                 *text,
			ThreadSegments:          segs,
			Status:                  tgtStatus,
			LastPublishedSegmentIdx: -1,
		})
	}

	post := daemon.LocalPost{
		ID:              daemon.NewID("post"),
		Title:           *title,
		MasterContent:   *text,
		FirstReply:      *firstReply,
		MediaPaths:      mediaPaths,
		Mode:            mode,
		Status:          postStatus,
		ScheduledAt:     scheduledAt,
		JitterSeconds:   jitterSec,
		ExactLaunchMode: *exact,
		Targets:         targets,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	if _, err := st.UpdateQueue(func(q *daemon.QueueFile) error {
		q.Posts = append(q.Posts, post)
		return nil
	}); err != nil {
		fmt.Fprintf(stderr, "error saving post: %v\n", err)
		return 1
	}

	if mode == "publish" {
		sched := daemon.NewScheduler(st, nil)
		sched.ChannelCooldown = 0
		if err := sched.Tick(context.Background()); err != nil {
			fmt.Fprintf(stderr, "error publishing post: %v\n", err)
			return 1
		}
		qAfter, _ := st.LoadQueue()
		for _, p := range qAfter.Posts {
			if p.ID == post.ID {
				post = p
				break
			}
		}
	}

	if *asJSON {
		printJSON(stdout, map[string]any{"post": post, "lint": lintRep})
	} else {
		fmt.Fprintf(stdout, "%s %s (%d target(s))\n", post.ID, post.Status, len(post.Targets))
		if mode == "schedule" && scheduledAt != nil {
			fmt.Fprintf(stdout, "Scheduled at %s (+%ds jitter)\n", scheduledAt.Format(time.RFC3339), jitterSec)
		}
	}
	if mode == "publish" && (post.Status == daemon.StatusFailed || post.Status == daemon.StatusPartialFailed) {
		return 1
	}
	return 0
}

func runCloudPost(
	mode string,
	creds daemon.CredentialsFile,
	title, text, firstReply string,
	channelIDs, mediaPaths []string,
	scheduledAt *time.Time,
	exact, dryRun, asJSON bool,
	stdout, stderr io.Writer,
) int {
	if creds.Cloud == nil || creds.Cloud.Token == "" {
		fmt.Fprintln(stderr, "error: cloud mode requires authentication (run leefast-post auth login)")
		return 1
	}
	ctx := context.Background()
	client := daemon.NewCloudClient(creds.Cloud.APIURL, creds.Cloud.Token, false)

	if dryRun {
		chID := ""
		if len(channelIDs) > 0 {
			chID = channelIDs[0]
		}
		res, err := client.DryRun(ctx, map[string]any{
			"channel_id":    chID,
			"content":       text,
			"first_comment": firstReply,
		})
		if err != nil {
			fmt.Fprintf(stderr, "cloud dry-run error: %v\n", err)
			return 1
		}
		printJSON(stdout, res)
		return 0
	}

	mediaIDs := make([]string, 0, len(mediaPaths))
	for _, mp := range mediaPaths {
		id, err := client.PresignAndUploadMedia(ctx, mp)
		if err != nil {
			fmt.Fprintf(stderr, "error uploading media %s: %v\n", mp, err)
			return 1
		}
		mediaIDs = append(mediaIDs, id)
	}

	apiMode := mode
	if mode == "publish" {
		apiMode = "publish_now"
	}
	targets := make([]map[string]any, 0, len(channelIDs))
	for _, id := range channelIDs {
		tgt := map[string]any{
			"channel_id": id,
			"sync_state": "synced",
			"content":    text,
		}
		if firstReply != "" {
			tgt["first_comment"] = firstReply
		}
		targets = append(targets, tgt)
	}
	payload := map[string]any{
		"mode":              apiMode,
		"title":             title,
		"master_content":    text,
		"media_ids":         mediaIDs,
		"exact_launch_mode": exact,
		"targets":           targets,
	}
	if scheduledAt != nil {
		payload["scheduled_at"] = scheduledAt.Format(time.RFC3339)
	}
	res, err := client.CreatePost(ctx, payload, daemon.NewID("cli"))
	if err != nil {
		fmt.Fprintf(stderr, "cloud post error: %v\n", err)
		return 1
	}
	if asJSON {
		printJSON(stdout, res)
	} else {
		fmt.Fprintf(stdout, "Cloud %s request accepted\n", apiMode)
	}
	return 0
}

func runDaemon(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	fs.SetOutput(stderr)
	interval := fs.Duration("interval", daemon.DefaultPollInterval, "Queue poll interval")
	cooldown := fs.Duration("cooldown", daemon.DefaultChannelCooldown, "Minimum per-channel publish cooldown")
	once := fs.Bool("once", false, "Run one scheduler tick and exit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	st, ok := openStore(stderr)
	if !ok {
		return 1
	}
	sched := daemon.NewScheduler(st, nil)
	sched.Interval = *interval
	sched.ChannelCooldown = *cooldown
	sched.Logf = func(format string, a ...any) {
		fmt.Fprintf(stderr, format+"\n", a...)
	}

	if *once {
		if err := sched.Tick(context.Background()); err != nil {
			fmt.Fprintf(stderr, "daemon tick error: %v\n", err)
			return 1
		}
		return 0
	}

	fmt.Fprintf(stdout, "leefast-post daemon started (store=%s interval=%s cooldown=%s)\n", st.HomeDir(), sched.Interval, sched.ChannelCooldown)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := sched.Run(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(stderr, "daemon exited with error: %v\n", err)
		return 1
	}
	return 0
}

func runMedia(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(stdout, `Usage:
  leefast-post media check <file> [--providers x,bluesky,tiktok] [--json]
`)
		return 0
	}
	if args[0] != "check" {
		fmt.Fprintf(stderr, "unknown media subcommand %q\n", args[0])
		return 2
	}

	fs := flag.NewFlagSet("media check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	providersArg := fs.String("providers", "x_byok,bluesky,mastodon,threads,linkedin_personal,tiktok", "Comma-separated provider names")
	asJSON := fs.Bool("json", false, "Output JSON")
	// Allow file path before or after flags
	var filePath string
	var flagArgs []string
	for i := 1; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "-") && filePath == "" && (i == 1 || !strings.HasPrefix(args[i-1], "-")) {
			filePath = args[i]
			continue
		}
		flagArgs = append(flagArgs, args[i])
	}
	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if filePath == "" && fs.NArg() > 0 {
		filePath = fs.Arg(0)
	}
	if filePath == "" {
		fmt.Fprintln(stderr, "usage: leefast-post media check <file> [--providers ...]")
		return 2
	}

	info, err := postkit.InspectMediaFile(filePath)
	if err != nil {
		fmt.Fprintf(stderr, "error inspecting media: %v\n", err)
		return 1
	}
	reports := postkit.CheckMediaCompliance(info, splitCSV(*providersArg))

	allOK := true
	for _, r := range reports {
		if !r.Compatible {
			allOK = false
			break
		}
	}
	if *asJSON {
		printJSON(stdout, map[string]any{"media": info, "reports": reports})
	} else {
		fmt.Fprintf(stdout, "%s (%s) %dx%d %d bytes", info.Format, info.MIMEType, info.Width, info.Height, info.SizeBytes)
		if info.DurationSec > 0 {
			fmt.Fprintf(stdout, " %.1fs", info.DurationSec)
		}
		if info.VideoCodec != "" {
			fmt.Fprintf(stdout, " codec=%s", info.VideoCodec)
		}
		fmt.Fprintln(stdout)
		for _, r := range reports {
			status := "OK"
			if !r.Compatible {
				status = "FAIL"
			}
			fmt.Fprintf(stdout, "  %-18s %s\n", r.Provider, status)
			for _, iss := range r.Issues {
				fmt.Fprintf(stdout, "    [%s] %s (%s)\n", iss.Severity, iss.Message, iss.Remediation)
			}
		}
	}
	if !allOK {
		return 1
	}
	return 0
}

func runMCP(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cloud := fs.Bool("cloud", false, "Bridge stdio MCP to remote Leefast Post cloud endpoint")
	local := fs.Bool("local", false, "Run local BYOK stdio MCP server (default)")
	endpoint := fs.String("endpoint", localmcp.DefaultCloudMCPEndpoint, "Remote MCP endpoint when --cloud is set")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	st, ok := openStore(stderr)
	if !ok {
		return 1
	}

	cloudMode := *cloud && !*local
	token := strings.TrimSpace(os.Getenv("LEEFAST_POST_TOKEN"))
	if cloudMode && token == "" {
		if creds, err := st.LoadCredentials(); err == nil && creds.Cloud != nil {
			token = creds.Cloud.Token
		}
	}

	err := localmcp.Serve(context.Background(), localmcp.Options{
		CloudMode:     cloudMode,
		CloudEndpoint: *endpoint,
		CloudToken:    token,
		Version:       version,
		Store:         st,
		Stdin:         stdin,
		Stdout:        stdout,
		Stderr:        stderr,
	})
	if err != nil {
		fmt.Fprintf(stderr, "mcp error: %v\n", err)
		return 1
	}
	return 0
}

func filterLocalChannels(all []daemon.LocalChannel, ids []string) ([]daemon.LocalChannel, error) {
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
			return nil, fmt.Errorf("channel %q not found in local credentials", id)
		}
		out = append(out, ch)
	}
	return out, nil
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func printJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}
