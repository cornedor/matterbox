// Package config loads the matterbox user-facing configuration from
// ~/.config/matterbox/config.yaml. A missing or partial file is fine:
// defaults are filled in so first-run users don't need to write anything
// to get a working client.
//
// It also owns Dir/File (see paths.go), the single answer to "where does
// matterbox keep its files" that every other package asks — this package
// imports nothing internal, so anyone can.
package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config is the deserialised on-disk form. New fields should default to
// something sensible in fillDefaults so an empty/older config still
// produces a working app.
type Config struct {
	ServerURL string   `yaml:"server_url"`
	Reactions []string `yaml:"reactions"`
	// TeamOrder is the user's preferred left-to-right ordering of the team
	// tabs, by team URL name (case-insensitive; the team's display name is
	// also accepted). Teams not listed here are appended alphabetically.
	// Maintained in-app by reordering the team bar (< / >); see
	// internal/ui. Empty means "all alphabetical".
	TeamOrder []string `yaml:"team_order"`
	// Summary configures the "> Summarize" command (ctrl+k) which sends a
	// transcript to an OpenAI-compatible chat-completions endpoint and shows
	// the model's summary.
	Summary SummaryConfig `yaml:"summary"`
	// AISearch configures agentic search on the Search tab: a query ending
	// in "?" is handed to the model, which calls tools to find the relevant
	// messages. It reuses the Summary endpoint + model (same local server).
	AISearch AISearchConfig `yaml:"ai_search"`
	// Embeddings configures semantic search: a separate OpenAI-compatible
	// /v1/embeddings server (an embedding model, not the chat model) whose
	// vectors are stored alongside the FTS5 index and fused with keyword
	// ranking. Distinct from Summary because embeddings need their own model
	// loaded with --embeddings; see scripts/llama-embeddings.sh.
	Embeddings EmbeddingsConfig `yaml:"embeddings"`
	// Search tunes ranking for both the Search tab and AI search.
	Search SearchConfig `yaml:"search"`
	// MarkReadDelaySeconds is how long a channel must stay open before it is
	// marked read (on the server and in the sidebar/feed badges). A quick peek
	// shorter than this leaves the channel unread. Pointer so an absent key
	// defaults to defaultMarkReadDelaySeconds while an explicit 0 means "mark
	// read immediately" (the original behaviour). See internal/ui.
	MarkReadDelaySeconds *int `yaml:"mark_read_delay_seconds"`
	// GroupMessageSeconds collapses the author/timestamp header on a run of
	// consecutive messages from one person: a message sent within this many
	// seconds of the previous one (with nobody else posting in between) renders
	// as a bare continuation line under the first, instead of repeating the
	// name and time. Pointer so an absent key defaults to
	// defaultGroupMessageSeconds (120) while an explicit 0 disables grouping —
	// every message keeps its own header. See internal/ui.
	GroupMessageSeconds *int `yaml:"group_message_seconds"`
	// CollapseLongMessages folds a long message in the transcript down to a
	// short preview (the first few lines plus a "… N more lines" footer) so a
	// big paste or log dump doesn't bury the surrounding conversation; press the
	// collapse key (default z) on the selected message to expand or re-collapse
	// it. The value is the body-height threshold in visual rows: a message whose
	// body wraps to more rows than this is collapsed. Pointer so an absent key
	// defaults to defaultCollapseLongMessages (12) while an explicit 0 disables
	// collapsing — every message renders in full. See internal/ui.
	CollapseLongMessages *int `yaml:"collapse_long_messages"`
	// CollapsePreviewLines is how many leading visual rows a folded message
	// keeps as its preview (before the "… N more lines" footer). Pointer so an
	// absent key defaults to two-thirds of CollapseLongMessages (min 1) — the
	// original derived height — while an explicit value pins it. Clamped to at
	// least 1 and at most CollapseLongMessages in internal/ui, since a preview
	// taller than the fold threshold would never fold anything. Ignored when
	// collapsing is disabled (collapse_long_messages: 0). See internal/ui.
	CollapsePreviewLines *int `yaml:"collapse_preview_lines"`
	// CustomStatus toggles showing DM partners' custom statuses (the emoji +
	// text a user sets, e.g. "🌴 On vacation"): the full text in the messages
	// header and a small hint glyph in the sidebar. Pointer so an absent key
	// defaults to true; an explicit false hides the custom-status glyph and
	// text everywhere, leaving only the presence dots. See internal/ui.
	CustomStatus *bool `yaml:"custom_status"`
	// DateSeparators draws a subtle labelled rule ("Today", "Yesterday", or a
	// full date) above the first message of each local calendar day in the
	// message pane, so a long scroll-back stays anchored in time. Mirrors the
	// "unread messages" divider's shape in a dimmer colour. Pointer so an absent
	// key defaults to true; set `date_separators: false` to hide them. See internal/ui.
	DateSeparators *bool `yaml:"date_separators"`
	// Mouse enables mouse support: the wheel scrolls the message feed (and
	// inside a message taller than the pane), the open thread, and the Search /
	// Feed result lists; clicking a team tab or channel switches to it; clicking
	// a message selects it; clicking a Search hit / Feed bubble selects it and a
	// second click opens it; dragging within a message selects text that's
	// copied on release; and hovering a tab or channel highlights it. Pointer so
	// an absent key defaults to true; set `mouse: false` to keep the terminal's
	// native click-drag text selection / copy, which capturing the mouse
	// otherwise disables (most terminals fall back to shift-drag). See internal/ui.
	Mouse *bool `yaml:"mouse"`
	// AttachOnDrop attaches a file dragged onto the terminal. Terminals have no
	// drag-and-drop protocol — the emulator delivers a drop by pasting the
	// file's path — so this is a heuristic: a paste that is nothing but existing
	// absolute file paths becomes an attachment instead of composer text.
	// Pointer so an absent key defaults to true; set `attach_on_drop: false` if
	// you'd rather paste such paths as text. See internal/ui/dropfiles.go.
	AttachOnDrop *bool `yaml:"attach_on_drop"`
	// DownloadDir is where the "download attachment" key (s on a message)
	// saves files. A leading "~" is expanded to the home directory and the
	// directory is created on first download. Empty defaults to ~/Downloads.
	// See internal/ui.
	DownloadDir string `yaml:"download_dir"`
	// SQLTab adds a synthetic "SQL" tab: a read-only SQL editor over the local
	// message cache that renders each result row as a chat message. Pointer so
	// an absent key defaults to false — the tab is hidden — while an explicit
	// `sql_tab: true` shows it. See internal/ui/sqltab.go.
	SQLTab *bool `yaml:"sql_tab"`
	// FeedShowMuted lets muted channels into the unread feed (and its tab
	// badge), which otherwise leaves them out — muting a channel opts it out of
	// the "things to read" list. Pointer so an absent key defaults to false;
	// `feed_show_muted: true` starts the feed with them shown. This is only the
	// startup state: M on the Feed tab flips it for the session. See
	// internal/ui/feed.go.
	FeedShowMuted *bool `yaml:"feed_show_muted"`
	// CombinedChannels are local, read-only sidebar entries pinned to the top of
	// the DMs tab, each merging the DMs with the listed users (typically bots)
	// into one timeline. Reading one marks its member DMs read; replies go to a
	// thread in the message's own DM. Never sent to the server. See
	// internal/ui/combined.go.
	CombinedChannels []CombinedChannelConfig `yaml:"combined_channels"`
	// LocalTeams are local team tabs, sorted among the real teams (team_order
	// names them by name), that gather DMs, group DMs, channels from other
	// teams and combined channels. Never sent to the server. See
	// internal/ui/localteam.go.
	LocalTeams []LocalTeamConfig `yaml:"local_teams"`
	// HideMessages leaves matching messages out of the transcript and the unread
	// feed, in this client only. See internal/ui/hidemessages.go.
	HideMessages []HideMessageConfig `yaml:"hide_messages"`
	// KaomojiOptions are extra entries for the TUI's /kaomoji picker, listed
	// after the built-in set.
	KaomojiOptions []string `yaml:"kaomoji_options"`
	// Keybindings holds optional keymap tweaks. See internal/ui.
	Keybindings KeybindingsConfig `yaml:"keybindings"`
	// EmojiImages controls whether custom (server) emoji render as real
	// inline images via the Kitty graphics protocol instead of literal
	// `:name:` text. "auto" (default) probes the terminal at startup and
	// enables images only on a Kitty/Ghostty-class terminal with a truecolor
	// profile (and not inside tmux); "off" keeps the literal-text behaviour
	// everywhere. Unicode emoji are unaffected — they always render as font
	// glyphs. See internal/ui.
	EmojiImages string `yaml:"emoji_images"`
	// ImageThumbnails renders image attachments as inline thumbnails in the
	// transcript, so an image is visible without pressing space to open the
	// full-size preview. "off" (default) shows only the 🖼️ filename line;
	// "auto" additionally draws a thumbnail on the terminals that support it —
	// the same Kitty-graphics gate as EmojiImages, which it reuses rather than
	// probing again. Space still opens the full-size preview either way.
	// See internal/ui/inlineimg.go.
	ImageThumbnails string `yaml:"image_thumbnails"`
	// ImageClick is what a mouse click on a rendered inline thumbnail does
	// (image_thumbnails: auto, Kitty graphics). "preview" (default) opens the
	// in-app full-size preview (same as space); "open" hands it to the OS /
	// browser (same as o); "download" saves it to download_dir (same as s for
	// attachments); "off" leaves the click as a plain message select. Only the
	// thumbnail cells themselves are clickable — not the 🖼️ filename chip or
	// the rest of the message. See internal/ui/imageclick.go.
	ImageClick string `yaml:"image_click"`
	// FilePreviews previews the attachments that are text rather than pixels: the
	// first few lines of a log, diff, JSON or source file, syntax-highlighted, and
	// a CSV/TSV drawn as a box table, above the file's own chip in the transcript.
	// "auto" (default) draws them; "off" leaves every such file as a plain chip.
	//
	// Unlike ImageThumbnails this defaults on: the blocks are ordinary text lines,
	// so there is no terminal-support question and nothing to probe. Only files
	// under 2MB are fetched, and only when they come near the viewport.
	// See internal/ui/filepreview.go.
	FilePreviews string `yaml:"file_previews"`
	// CodeTheme is the colour scheme used to syntax-highlight fenced code
	// blocks in messages: any chroma style name (e.g. monokai, dracula,
	// github-dark, gruvbox, nord, catppuccin-mocha, tokyonight-night) plus the
	// bundled "everforest-dark". An unknown name falls back to the default so a
	// typo can't disable highlighting; NO_COLOR disables colour entirely.
	// Defaults to defaultCodeTheme (monokai). See internal/ui/highlight.go.
	CodeTheme string `yaml:"code_theme"`
	// Animations groups the optional motion effects so a user who finds
	// movement distracting can switch them off individually. An object rather
	// than a flat flag because more toggles are planned (e.g. animating GIFs in
	// the space-to-preview modal). See internal/ui.
	Animations AnimationsConfig `yaml:"animations"`
	// Giphy turns a pasted Giphy link into an inline ![alt](url) image in the
	// composer. The link is expanded instantly from its id (offline); when
	// api_key is set the line is then upgraded in place with the GIF's real
	// title and the chosen rendition. See internal/ui.
	Giphy GiphyConfig `yaml:"giphy"`
	// Telegram configures the outbound Telegram bridge used by the
	// `matterbox listen` daemon: a bot token (from @BotFather) and the chat id
	// that receives notifications. An empty bot_token disables delivery (the
	// daemon still keeps the local cache warm). See internal/listen.
	Telegram TelegramConfig `yaml:"telegram"`
	// Listen configures the `matterbox listen` background daemon: whether to
	// notify on direct mentions / DMs, whether to summarize the surrounding
	// context with the chat model, and the summary prompt. See internal/listen.
	Listen ListenConfig `yaml:"listen"`
	// Rules are per-message reactions evaluated by the `matterbox listen`
	// daemon: when a rule's conditions match an incoming post, its actions run
	// (notify, run a command, POST a webhook, react, mark read, log). When
	// empty the daemon falls back to the built-in notification behaviour
	// described by the listen.* options. See internal/listen/rules.go and
	// docs/rules.md.
	Rules []RuleConfig `yaml:"rules,omitempty"`
	// Jira configures the issue side panel: press the open-reference key (v) on
	// a message naming a Jira issue to fetch it from Jira Cloud and show it
	// inline. An empty base_url/email/api_token disables the panel. See
	// internal/jira and internal/ui.
	Jira JiraConfig `yaml:"jira"`
	// GitLab configures the merge-request side panel: press the open-reference
	// key (v) on a message linking a merge request to fetch it from GitLab and
	// show it inline. Disabled without a usable token (config, GITLAB_TOKEN, or
	// glab). See internal/forge/gitlab and internal/ui.
	GitLab GitLabConfig `yaml:"gitlab"`
	// GitHub configures the issue / pull-request side panel: press the
	// open-reference key (v) on a message naming a GitHub issue or pull
	// request to fetch it from GitHub and show it inline. Public repositories
	// are readable without a token (anonymous, 60 requests/hour); a token adds
	// private repos, approve/merge, and inline badges. See internal/forge/github
	// and internal/ui.
	GitHub GitHubConfig `yaml:"github"`
	// LanguageTool configures the optional grammar/spell checker for the
	// composer: while you type, the draft is checked against a LanguageTool
	// server and mistakes are underlined in place (alt+g surfaces the
	// suggestions). Off unless enabled is true. See internal/languagetool and
	// internal/ui/grammar.go.
	LanguageTool LanguageToolConfig `yaml:"language_tool"`
	// Telemetry holds the consent for anonymous usage telemetry and error
	// reports. Strictly opt-in: an absent section means "off", and the setup
	// wizard (`matterbox welcome`) is the only thing that ever asks — running
	// the client never prompts, so an install that predates telemetry stays
	// silent until its owner runs the wizard. See internal/telemetry and
	// https://matterbox.work/docs/telemetry.
	Telemetry TelemetryConfig `yaml:"telemetry"`
	// UpdateCheck controls the daily "is there a newer matterbox" check. On by
	// default, unlike telemetry: it reports nothing about you — the request
	// carries no version, no platform and no identifier, and the comparison
	// happens on this machine — so it is a request for a file rather than
	// something to consent to. See internal/update.
	UpdateCheck UpdateCheckConfig `yaml:"update_check"`
}

// UpdateCheckConfig holds the one switch on the update check: whether it runs.
// What it does when it finds something is not configurable — a four-second note
// in the footer and a line when you quit, and nothing is ever installed without
// `matterbox upgrade`.
type UpdateCheckConfig struct {
	// Enabled turns the daily check on. Pointer so an absent key can default to
	// true in fillDefaults while an explicit `enabled: false` still turns it
	// off — the distinction a plain bool cannot make.
	Enabled *bool `yaml:"enabled"`
}

// UpdateCheckEnabled reports whether the daily update check may run. Absent
// means yes: this one is opt-out, and the reasoning is on UpdateCheck above.
func (c Config) UpdateCheckEnabled() bool {
	return c.UpdateCheck.Enabled == nil || *c.UpdateCheck.Enabled
}

// TelemetryConfig records the answer to the telemetry question the setup
// wizard asks: may matterbox report anonymous usage and error data. Nothing is
// sent unless enabled is explicitly true — see internal/telemetry, which
// no-ops on anything else.
type TelemetryConfig struct {
	// Enabled turns anonymous telemetry + error reporting on. Only an explicit
	// true sends anything; absent (nobody has answered the question) and false
	// (answered no) are both off.
	//
	// Pointer with omitempty so an unanswered question writes no key at all:
	// `enabled: null` would be both puzzling to read and a type error against
	// config.schema.json, which the editor would underline on every fresh
	// install. A pointer to false is not empty, so a recorded "no" still lands
	// on disk.
	Enabled *bool `yaml:"enabled,omitempty"`
	// AnonymousID is the random identifier events are grouped by, minted on
	// opt-in. It is not derived from your account, server, hostname or
	// anything else about you — clear it (or the whole section) to become a
	// new, unrelated user. Absent while telemetry is off.
	AnonymousID string `yaml:"anonymous_id,omitempty"`
}

// TelemetryEnabled reports whether the user opted in to anonymous telemetry.
// Only an explicit `enabled: true` counts: absent (never asked) and false both
// mean no.
func (c Config) TelemetryEnabled() bool {
	return c.Telemetry.Enabled != nil && *c.Telemetry.Enabled
}

// LanguageToolConfig holds the grammar/spell-checker settings. The feature is
// opt-in (enabled defaults false); server_url and language fall back to sensible
// defaults in fillDefaults so enabling it needs only `enabled: true`.
type LanguageToolConfig struct {
	// Enabled turns the composer grammar/spell check on. Pointer so an absent
	// key defaults to false (feature hidden) while `enabled: true` opts in.
	Enabled *bool `yaml:"enabled"`
	// ServerURL is the LanguageTool API base (the /v2 root), e.g.
	// http://localhost:8010/v2. The check endpoint is this + /check. Defaults to
	// http://localhost:8010/v2.
	ServerURL string `yaml:"server_url"`
	// Language is the checking language code, e.g. en-US, en-GB, nl, or "auto"
	// to let the server detect it per message. Defaults to "auto".
	Language string `yaml:"language"`
	// Picky enables LanguageTool's "picky" level — stricter style, typography
	// and grammar rules on top of the defaults. Pointer so an absent key
	// defaults to false (the default level). Set `picky: true` for strict mode.
	Picky *bool `yaml:"picky"`
}

// LanguageToolEnabled reports whether the composer grammar checker is on.
func (c Config) LanguageToolEnabled() bool {
	return c.LanguageTool.Enabled != nil && *c.LanguageTool.Enabled
}

// JiraConfig holds the Jira Cloud connection used by the issue side panel. All
// fields empty by default (the panel is opt-in). base_url + email + api_token
// must all be set for the panel to fetch; projects gates bare-ID detection.
type JiraConfig struct {
	// BaseURL is the instance root, e.g. https://your-instance.atlassian.net.
	// Also used to recognise /browse/KEY links that point at this instance.
	BaseURL string `yaml:"base_url"`
	// Email is the Atlassian account email — the username half of the Cloud
	// Basic-auth pair.
	Email string `yaml:"email"`
	// APIToken is an Atlassian API token (id.atlassian.com → Security → API
	// tokens). The JIRA_API_TOKEN environment variable overrides this, handy for
	// keeping the secret out of the YAML file.
	APIToken string `yaml:"api_token"`
	// Projects is the allowlist of project keys (e.g. ["ABC", "PROJ"]) for which
	// a BARE id like ABC-123 in message text opens the panel. Empty (the
	// default) means only full atlassian.net/browse/KEY links are detected — no
	// bare-id guessing, so look-alikes like "UTF-8" never trigger.
	Projects []string `yaml:"projects"`
	// StoryPointsField pins the custom-field id that holds story points (e.g.
	// "customfield_10016"). Empty (the default) auto-detects it from the
	// instance's field metadata — set this only if auto-detection picks the
	// wrong field.
	StoryPointsField string `yaml:"story_points_field"`
}

// GitHubConfig holds the GitHub connection used by the issue / pull-request
// side panel. base_url defaults to https://github.com. Public repositories are
// readable without a token (anonymous, 60 requests/hour); token may be left
// empty to fall back to env / an existing `gh` CLI login (same pattern as
// GitLab + glab). OAuth device flow (`matterbox github login`) is an optional
// alternative when you don't use gh / a PAT.
//
// ClientID is only needed for that optional device-flow login.
type GitHubConfig struct {
	// BaseURL is the instance root, e.g. https://github.com or
	// https://ghe.example.com. Also used to recognize issue/pull URLs that
	// point at this instance.
	BaseURL string `yaml:"base_url"`
	// Token is an optional personal access token. Empty falls back through
	// GITHUB_TOKEN / GH_TOKEN (which override this when set, like GitLab),
	// then `gh auth login` for this host, then optional matterbox OAuth from
	// `matterbox github login`.
	Token string `yaml:"token"`

	// ClientID configures GitHub OAuth device-flow login. Only needed for the
	// optional `matterbox github login` command — not for normal TUI use when
	// a PAT / gh CLI token is available.
	ClientID string `yaml:"client_id"`

	// Scopes are the OAuth scopes requested during `matterbox github login`.
	// If unset, defaults to ["public_repo", "repo:status"] — enough to view
	// public repos and PR checks without a broad private-repo write grant.
	Scopes []string `yaml:"scopes"`
}

// GitLabConfig holds the GitLab connection used by the merge-request side
// panel. base_url is required; token may be left empty to fall back to an
// existing glab CLI login (or the GITLAB_TOKEN env var).
type GitLabConfig struct {
	// BaseURL is the instance root, e.g. https://git.example.com. Also used to
	// recognise /-/merge_requests/N links that point at this instance.
	BaseURL string `yaml:"base_url"`
	// Token is a personal or project access token (read_api is enough to view;
	// api is needed for the approve/merge actions). Empty falls back to the
	// GITLAB_TOKEN env var, then to the token glab stored for this host in
	// ~/.config/glab-cli/config.yml — so an existing `glab auth login` just
	// works without copying the secret into this file.
	Token string `yaml:"token"`
}

// TelegramConfig holds the credentials for the Telegram bridge. Both fields are
// empty by default (the bridge is opt-in); set them to forward mentions.
type TelegramConfig struct {
	// BotToken is the bot token from @BotFather. Empty disables delivery.
	BotToken string `yaml:"bot_token"`
	// ChatID is the destination: a numeric chat id (message the bot, then read
	// it from https://api.telegram.org/bot<token>/getUpdates) or an
	// @channelusername.
	ChatID string `yaml:"chat_id"`
}

// ListenConfig holds the behaviour of the `matterbox listen` daemon. Defaults
// in fillDefaults.
type ListenConfig struct {
	// NotifyOnMention forwards a notification when you are directly @mentioned
	// or sent a DM. Pointer so an absent key defaults to true while an explicit
	// false runs the daemon as a cache-warmer only.
	NotifyOnMention *bool `yaml:"notify_on_mention"`
	// Summarize controls whether the notification is an LLM summary of the
	// surrounding conversation (true) — using the `summary` endpoint+model — or
	// just the raw message text (false). A summary automatically falls back to
	// raw text when the chat server is down. Pointer so an absent key defaults
	// to true.
	Summarize *bool `yaml:"summarize"`
	// NotifyPrompt is the system prompt for the notification summary. The
	// reader's @username and the message source are appended at request time.
	NotifyPrompt string `yaml:"notify_prompt"`
	// RespectMutes skips notifications for channels you've muted in Mattermost.
	// Pointer so an absent key defaults to true.
	RespectMutes *bool `yaml:"respect_mutes"`
	// RespectDND skips notifications while your Mattermost status is Do Not
	// Disturb. Pointer so an absent key defaults to true; set false to keep
	// notifying through DND (urgent notify actions still bypass either way).
	RespectDND *bool `yaml:"respect_dnd"`
	// QuietHours suppresses notifications during a daily window, "HH:MM-HH:MM"
	// in local time (e.g. "22:00-08:00"; may wrap past midnight). Empty = always
	// on. Messages are still cached — catch up with the bot's /unread command.
	QuietHours string `yaml:"quiet_hours"`
	// TwoWay enables the inbound Telegram channel: reply to a notification to
	// post back, tap the 👍 / ✓ buttons, and run /search /unread /digest. Needs
	// telegram.chat_id (the only sender the bot obeys). Pointer so an absent key
	// defaults to true; set false for notify-only.
	TwoWay *bool `yaml:"two_way"`
	// NotifyDMs controls whether direct-message channels trigger notifications.
	// When false (the default), only explicit channel @mentions are forwarded —
	// a DM conversation you are actively reading no longer pings you on Telegram.
	// Set true to restore the original behaviour. Pointer so an absent key
	// defaults to false.
	NotifyDMs *bool `yaml:"notify_dms"`
	// NotifyDelaySeconds is how long (in seconds) the daemon waits after seeing
	// a mention before sending the Telegram notification. During that window it
	// checks the Mattermost server's LastViewedAt for the channel: if any client
	// (TUI, mobile, web — on any machine) has since marked it read, the
	// notification is suppressed. 0 = deliver immediately. Pointer so an absent
	// key defaults to 60.
	NotifyDelaySeconds *int `yaml:"notify_delay_seconds"`
}

// RuleConfig is one rule in the `rules:` list for the `matterbox listen`
// daemon. It is the YAML form; internal/listen compiles it (validating globs,
// regexps, and action types at startup). See docs/rules.md.
type RuleConfig struct {
	// Name labels the rule in the daemon log (optional).
	Name string `yaml:"name,omitempty"`
	// Stop halts evaluation of later rules once this one matches.
	Stop bool `yaml:"stop,omitempty"`
	// On lists the events the rule reacts to: message (the default), edit,
	// delete, reaction, reaction_removed, or schedule. Accepts a single value
	// or a list. A rule without `on` reacts to new messages only.
	On StringList `yaml:"on,omitempty"`
	// Schedule is the timer of an `on: schedule` rule — the trigger nothing in
	// Mattermost causes. Required for that kind, rejected for the rest.
	Schedule *RuleScheduleConfig `yaml:"schedule,omitempty"`
	// Match holds the conditions; all set conditions must hold (AND). An empty
	// match matches every non-system, non-empty post.
	Match RuleMatchConfig `yaml:"match"`
	// Actions run in order when Match passes.
	Actions []RuleActionConfig `yaml:"actions"`
}

// RuleScheduleConfig is the timer of an `on: schedule` rule. Set exactly one
// of cron / every. See internal/listen.ScheduleSpec.
type RuleScheduleConfig struct {
	// Cron is a five-field crontab expression in local time, e.g.
	// "0 9 * * 1-5" (09:00 on weekdays). Supports *, lists, ranges, steps and
	// names (mon, jan).
	Cron string `yaml:"cron,omitempty"`
	// Every is an interval ("30m", "6h"): the rule first fires one interval
	// after the daemon starts, and the last firing is remembered across
	// restarts.
	Every string `yaml:"every,omitempty"`
}

// RuleTimeConfig restricts a rule to a window of the local clock and/or certain
// weekdays. See internal/listen.TimeSpec.
type RuleTimeConfig struct {
	// After is the inclusive start of the window, "HH:MM" local.
	After string `yaml:"after,omitempty"`
	// Before is the exclusive end, "HH:MM" local. Earlier than after means the
	// window wraps midnight (22:00-06:00 is the night).
	Before string `yaml:"before,omitempty"`
	// Days limits the rule to certain weekdays: mon..sun (or 0-7). Accepts a
	// single value or a list.
	Days StringList `yaml:"days,omitempty"`
}

// RuleMatchConfig holds a rule's conditions. See internal/listen.MatchSpec.
type RuleMatchConfig struct {
	// Channel is a case-insensitive glob (*, ?) over the channel's display name,
	// or an exact channel id. Accepts a single value or a list (match any).
	Channel StringList `yaml:"channel,omitempty"`
	// Team is a case-insensitive glob (*, ?) over the team's URL name (the slug
	// in the channel URL, e.g. "core"), or an exact team id. Accepts a single
	// value or a list (match any). A DM carries no team, so a team condition
	// never matches a direct message.
	Team StringList `yaml:"team,omitempty"`
	// Author is a username (no leading @), matched case-insensitively. Accepts a
	// single value or a list (match any).
	Author StringList `yaml:"author,omitempty"`
	// Message is an RE2 regexp over the body (prefix (?i) for case-insensitive).
	Message string `yaml:"message,omitempty"`
	// Mention requires that you were directly named (@you).
	Mention bool `yaml:"mention,omitempty"`
	// DM, when set, requires a direct message (true) or a channel (false).
	DM *bool `yaml:"dm,omitempty"`
	// FromMe, when set, requires the post be your own (true) or someone else's
	// (false). `from_me: false` is the way to keep a DM rule from firing on the
	// messages you send — exec/webhook/react have no built-in self-skip the way
	// notify/send do.
	FromMe *bool `yaml:"from_me,omitempty"`
	// HasFile requires at least one attachment.
	HasFile bool `yaml:"has_file,omitempty"`
	// IsThread, when set, requires a thread reply (true) or a root post (false).
	IsThread *bool `yaml:"is_thread,omitempty"`
	// Viewing, when set, requires that you are (true) or are not (false) looking
	// at the post's channel: a matterbox TUI on this machine has it open and its
	// terminal has focus. `viewing: false` keeps a desktop-notification rule
	// quiet about the conversation you're already reading. With no TUI running
	// — or a daemon on another host — you are viewing nothing, so such a rule
	// behaves exactly as it did before.
	Viewing *bool `yaml:"viewing,omitempty"`
	// Following, when set, requires that you do (true) or don't (false) follow
	// the post's thread — the membership Mattermost's collapsed reply threads
	// notify on. With is_thread: true it is "a reply in a thread I follow".
	Following *bool `yaml:"following,omitempty"`
	// Emoji matches a reaction trigger's shortcode (no colons), as a
	// case-insensitive glob or exact name. Accepts a single value or a list
	// (match any). Needs `on: reaction`.
	Emoji StringList `yaml:"emoji,omitempty"`
	// Reactor is the username (no leading @) whose reaction fires the rule.
	// Accepts a single value or a list. On a reaction trigger `author` and
	// `from_me` still describe the post's writer, so "someone reacted to my
	// message" is from_me: true.
	Reactor StringList `yaml:"reactor,omitempty"`
	// ChannelType restricts the conversation kind: public, private, dm, or
	// group. Accepts a single value or a list (match any).
	ChannelType StringList `yaml:"channel_type,omitempty"`
	// FromBot, when set, requires the post come from a bot or incoming webhook
	// (true) or from a person (false) — the integrations whose text lives in
	// attachments rather than the message body.
	FromBot *bool `yaml:"from_bot,omitempty"`
	// Time restricts the rule to a window of the local clock and/or certain
	// weekdays, tested against the moment the trigger fired.
	Time *RuleTimeConfig `yaml:"time,omitempty"`
	// Not inverts a nested match: the rule fires only when the post does NOT
	// satisfy it (e.g. everything in a channel except posts from a bot).
	Not *RuleMatchConfig `yaml:"not,omitempty"`
	// Frequency gates the rule on a rolling-window threshold: even when the
	// fields match, the actions run only once `count` matches accumulate within
	// `within` (optionally grouped `by` author/channel). See internal/listen.
	Frequency *RuleFrequencyConfig `yaml:"frequency,omitempty"`
	// Cooldown gates the rule to fire at most once per interval: even when the
	// fields match, the actions run only if the rule hasn't fired within the last
	// `every` (optionally grouped `by` author/channel/team). Persisted, so the
	// interval survives a restart. The general form of "once a day/week". See
	// internal/listen.CooldownSpec.
	Cooldown *RuleCooldownConfig `yaml:"cooldown,omitempty"`
	// State matches against the persistent ledger (the state_* actions). A single
	// condition or a list (all ANDed). See internal/listen.StateCondSpec.
	State StateMatchList `yaml:"state,omitempty"`
}

// RuleFrequencyConfig is the rolling-window gate on a rule. See
// internal/listen.FrequencySpec.
type RuleFrequencyConfig struct {
	// Count is how many matches within the window fire the rule (>= 1).
	Count int `yaml:"count"`
	// Within is the window length as a Go duration ("10m", "1h30m").
	Within string `yaml:"within"`
	// By groups the counting: author, channel, or global (default).
	By string `yaml:"by,omitempty"`
}

// RuleCooldownConfig is the minimum-interval gate on a rule. See
// internal/listen.CooldownSpec.
type RuleCooldownConfig struct {
	// Every is the minimum time between firings as a Go duration ("48h", "168h").
	Every string `yaml:"every"`
	// By groups the cooldown: author, channel, team, or global (default).
	By string `yaml:"by,omitempty"`
}

// RuleStateMatchConfig is one condition on a ledger key. See
// internal/listen.StateCondSpec.
type RuleStateMatchConfig struct {
	// Key is the ledger key to read (required).
	Key string `yaml:"key"`
	// Exists requires the key be present (true) or absent (false).
	Exists *bool `yaml:"exists,omitempty"`
	// Eq / Ne compare the stored value as a string.
	Eq *string `yaml:"eq,omitempty"`
	Ne *string `yaml:"ne,omitempty"`
	// Gt / Gte / Lt / Lte compare the stored value as a number.
	Gt  *float64 `yaml:"gt,omitempty"`
	Gte *float64 `yaml:"gte,omitempty"`
	Lt  *float64 `yaml:"lt,omitempty"`
	Lte *float64 `yaml:"lte,omitempty"`
}

// StateMatchList accepts either a single state condition (a mapping) or a list
// of them, always unmarshalling to a slice (every entry ANDed) — mirroring
// StringList's single-or-list ergonomics for the common one-condition case.
type StateMatchList []RuleStateMatchConfig

// UnmarshalYAML accepts a single condition mapping or a sequence of them.
func (s *StateMatchList) UnmarshalYAML(unmarshal func(any) error) error {
	var one RuleStateMatchConfig
	if err := unmarshal(&one); err == nil {
		*s = StateMatchList{one}
		return nil
	}
	var many []RuleStateMatchConfig
	if err := unmarshal(&many); err != nil {
		return err
	}
	*s = StateMatchList(many)
	return nil
}

// RuleActionConfig is one action. type is required; the remaining fields are
// read per type. See internal/listen.ActionSpec.
type RuleActionConfig struct {
	// Type is one of: notify, exec, webhook, react, mark_read, send, log.
	Type string `yaml:"type"`
	// Summarize (notify) overrides listen.summarize for this rule only.
	Summarize *bool `yaml:"summarize,omitempty"`
	// Urgent (notify) delivers even during quiet hours / for muted channels.
	Urgent bool `yaml:"urgent,omitempty"`
	// ChatID (notify) overrides the destination Telegram chat for this rule.
	ChatID string `yaml:"chat_id,omitempty"`
	// Command (exec) is the argv; the post is piped to stdin as JSON and its
	// fields exported as MATTERBOX_* env vars.
	Command []string `yaml:"command,omitempty"`
	// URL (webhook) receives the post envelope as a JSON POST body.
	URL string `yaml:"url,omitempty"`
	// Headers (webhook) are extra request headers; values are expanded from the
	// daemon's environment ($TOKEN) so secrets stay out of the config.
	Headers map[string]string `yaml:"headers,omitempty"`
	// Emoji (react) is the Mattermost emoji shortcode to add (no colons).
	Emoji string `yaml:"emoji,omitempty"`
	// Text is the log line prefix (log), or the message body — a text/template
	// over the post — for the send action.
	Text string `yaml:"text,omitempty"`
	// Channel (send) is the target channel — "team/channel" or "@user". Empty
	// posts into the channel the triggering message arrived in.
	Channel string `yaml:"channel,omitempty"`
	// Thread (send) posts as a reply in the triggering post's thread instead of a
	// new top-level post. Ignored when Channel is set.
	Thread bool `yaml:"thread,omitempty"`
	// Key (state_set/state_incr/state_del) is the ledger key, a text/template
	// over the post (e.g. "failures:{{ .author }}").
	Key string `yaml:"key,omitempty"`
	// Value (state_set) is the value to store, a text/template over the post and
	// current state (e.g. "{{ .create_at }}").
	Value string `yaml:"value,omitempty"`
	// By (state_incr) is the amount to add; nil means 1 (negative decrements).
	By *int `yaml:"by,omitempty"`
}

// StringList is a YAML field that accepts either a single scalar ("ops") or a
// list (["ops", "alerts"]), so a condition can match one value or several
// without a breaking schema change. It always unmarshals to a slice.
type StringList []string

// UnmarshalYAML accepts a scalar or a sequence of scalars.
func (s *StringList) UnmarshalYAML(unmarshal func(any) error) error {
	var one string
	if err := unmarshal(&one); err == nil {
		if one == "" {
			*s = nil
		} else {
			*s = StringList{one}
		}
		return nil
	}
	var many []string
	if err := unmarshal(&many); err != nil {
		return err
	}
	*s = StringList(many)
	return nil
}

// GiphyConfig configures pasted-Giphy-link expansion. Defaults in fillDefaults.
type GiphyConfig struct {
	// APIKey is a Giphy API key (https://developers.giphy.com). Optional: with
	// no key a pasted link still expands offline to a working image, but the alt
	// text comes from the URL slug ("gif" for a bare media link) rather than the
	// GIF's real title. The GIPHY_API_KEY environment variable overrides this.
	APIKey string `yaml:"api_key"`
	// Rendition is which Giphy size to post: "fixed_height" (default, 200px tall
	// — the picker's look), "fixed_height_small" (100px), "fixed_width" (200px
	// wide), "downsized" / "downsized_medium" (full dimensions, size-capped;
	// needs api_key), or "original" (full quality, can be several MB).
	Rendition string `yaml:"rendition"`
}

// AnimationsConfig groups the optional motion toggles. Each field is a pointer
// so an absent key takes the (on) default while an explicit false disables just
// that animation. Defaults in fillDefaults.
type AnimationsConfig struct {
	// CustomEmoji animates GIF custom (server) emoji: every appearance of an
	// animated-GIF emoji cycles through its frames in place. No effect unless
	// emoji_images renders custom emoji as images in the first place. Pointer
	// so an absent key defaults to true; an explicit false freezes them on the
	// first frame (the pre-animation behaviour).
	CustomEmoji *bool `yaml:"custom_emoji"`
	// ImagePreview animates GIFs in the image-preview modal (space on a message
	// with an image attachment). Same Kitty-only path as still previews; an
	// explicit false shows the first frame only. Pointer so an absent key
	// defaults to true.
	ImagePreview *bool `yaml:"image_preview"`
	// InlineImages animates GIF attachments rendered as inline thumbnails in the
	// transcript (image_thumbnails: auto). Only thumbnails actually on screen
	// animate — scrolling one out of view freezes it — so a channel full of GIFs
	// costs nothing once they're off screen. Pointer so an absent key defaults to
	// true; an explicit false shows the first frame only.
	InlineImages *bool `yaml:"inline_images"`

	// NativeAnimation switches every animated surface above — custom emoji,
	// inline thumbnails, and the image-preview modal — from client-side
	// re-transmission on a timer to the Kitty graphics protocol's native
	// animation frames (a=f to upload frames, a=a to run the loop): every frame
	// is uploaded once and the terminal itself times and loops the animation,
	// so nothing needs a running Cmd for that image again until it's freed.
	// It also unlocks *video* (mp4/webm/mov/animated-webp): inline thumbnails as
	// short looping previews, and the space-to-preview modal streams the whole
	// clip (decode-ahead, plays once, holds the last frame). Only in a binary
	// built with the `video` tag (cgo + libav; see internal/ui/video_libav.go) —
	// without that tag video keeps its 🎬 icon regardless of this flag.
	//
	// Plain bool (not a pointer) because false is the wanted default: it is
	// experimental, depends on animation-frame support beyond the base
	// graphics protocol most Kitty-class terminals implement, and a terminal
	// that only does the bare minimum could show a frozen or blank image
	// instead of falling back — so it needs an explicit opt-in.
	NativeAnimation bool `yaml:"native_animation"`

	// NativeGIFProtocol is the former name for NativeAnimation, kept as a
	// deprecated read-alias so configs written before the rename keep working.
	// A pointer so we can tell the key apart from an absent one and migrate it
	// (fillDefaults folds a non-nil value into NativeAnimation, then clears this
	// so a rewrite drops the stale key); omitempty so it is never emitted anew.
	NativeGIFProtocol *bool `yaml:"native_gif_protocol,omitempty"`
}

// KeybindingsConfig holds optional keymap tweaks. Defaults in fillDefaults.
type KeybindingsConfig struct {
	// NavModifier sets the modifier for the arrow-key sidebar navigation
	// (switch team with ←/→ and channel with ↑/↓ from any focus). One of
	// "ctrl" (default), "alt", "shift", "super" (the macOS ⌘ / Windows key;
	// also accepted as "cmd"), "meta", "hyper", or "none" to turn arrow-nav
	// off — which frees ctrl+←/→ for the composer's word-jump. The ctrl+h/j/k/l
	// vim aliases stay bound regardless. On macOS ctrl+arrows collide with
	// Mission Control: "shift" is the most broadly compatible alternative, and
	// "super" (⌘) works on terminals that speak the Kitty keyboard protocol
	// (Ghostty, kitty, WezTerm) but not the default Terminal.app / iTerm2.
	NavModifier string `yaml:"nav_modifier"`

	// VimNav controls when the ctrl+h/j/k/l vim keys switch team / channel:
	// "global" (default) navigates from any focus, including while typing;
	// "reading" navigates only outside text inputs, so ctrl+h / ctrl+k stay
	// available as the composer's emacs editing keys; "off" never navigates
	// with the vim keys. The modifier-arrow aliases (see NavModifier) keep
	// navigating in every mode. See internal/ui.
	VimNav string `yaml:"vim_nav"`

	// CtrlArrowNav is the superseded boolean toggle. Kept only so a config
	// written before NavModifier existed keeps working: when NavModifier is
	// unset, an explicit false migrates to "none". fillDefaults clears it once
	// migrated, so a rewritten config carries only nav_modifier.
	CtrlArrowNav *bool `yaml:"ctrl_arrow_nav,omitempty"`

	// Bindings maps an action id (e.g. "channel_next", "delete_post") to the
	// key or keys that trigger it, replacing that action's defaults. A value
	// may be a single string ("shift+d") or a list (["i", "a"]); an empty
	// list or "none" unbinds the action. Unknown action names and unparseable
	// chords are reported as startup errors (see internal/ui). Absent by
	// default — the action ids are documented in the config header.
	Bindings map[string]StringOrList `yaml:"bindings,omitempty"`
}

// StringOrList is a yaml field that accepts either a single scalar string or
// a list of strings, so `compose: i` and `compose: [i, a]` both parse. A null
// or empty value yields an empty slice (used to unbind an action).
type StringOrList []string

// UnmarshalYAML accepts a scalar (→ one element), a sequence (→ the list), or
// null/empty (→ empty slice).
func (s *StringOrList) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		if value.Tag == "!!null" || value.Value == "" {
			*s = []string{}
			return nil
		}
		*s = []string{value.Value}
		return nil
	case yaml.SequenceNode:
		var list []string
		if err := value.Decode(&list); err != nil {
			return err
		}
		*s = list
		return nil
	default:
		return fmt.Errorf("keybinding value must be a string or a list, got yaml kind %d", value.Kind)
	}
}

// SearchConfig tunes local message search ranking. Defaults in fillDefaults.
type SearchConfig struct {
	// RecencyHalfLifeDays controls how strongly older messages are
	// down-weighted in ranked results: a match's relevance weight halves for
	// every this-many days of age, so recent discussion outranks stale chat
	// unless an older message is much more relevant. Lower = stronger recency
	// bias; raise it to make age matter less. Defaults to 90.
	RecencyHalfLifeDays float64 `yaml:"recency_half_life_days"`
}

// LocalTeamConfig is one local team. Members are usernames (with or without a
// leading @): their DMs, and group DMs with only members, are listed; a member
// without a DM yet gets a row that creates it when opened. Hide takes the
// team's DMs, channels and combined channels out of their usual tab, so
// opening one (ctrl+p, a permalink) lands here instead.
type LocalTeamConfig struct {
	Name     string                   `yaml:"name"`
	Hide     bool                     `yaml:"hide"`
	Members  []string                 `yaml:"members"`
	Channels []LocalTeamChannelConfig `yaml:"channels"`
	Combined []string                 `yaml:"combined"`
}

// LocalTeamChannelConfig is a channel from a real team, addressed as
// "team/channel" by URL names, optionally shown under another name.
type LocalTeamChannelConfig struct {
	Channel string `yaml:"channel"`
	Name    string `yaml:"name"`
}

// CombinedChannelConfig is one combined channel: a sidebar name, the
// usernames (with or without a leading @) whose DMs it merges, and channels
// from real teams (team/channel, URL names) it merges too. HideMembers takes
// the members' DMs out of the sidebar; ctrl+p still opens them.
type CombinedChannelConfig struct {
	Name        string   `yaml:"name"`
	Members     []string `yaml:"members"`
	Channels    []string `yaml:"channels"`
	HideMembers bool     `yaml:"hide_members"`
}

// HideMessageConfig is one hide_messages entry. All conditions given must hold,
// and at least one is required. Author is a username (@ optional), Message a Go
// regexp, Reaction an emoji shortcode the message carries, from anyone.
type HideMessageConfig struct {
	Author   StringList `yaml:"author,omitempty"`
	Message  string     `yaml:"message,omitempty"`
	Reaction StringList `yaml:"reaction,omitempty"`
}

// SummaryConfig holds the settings for the message-summary command. All
// fields default in fillDefaults so an empty/missing section still works
// against a local llama.cpp / Ollama style server.
type SummaryConfig struct {
	// Endpoint is the base URL of the OpenAI-compatible server. The client
	// appends "/v1/chat/completions" (a trailing "/v1" is accepted too).
	Endpoint string `yaml:"endpoint"`
	// APIKey is the optional Bearer token sent in each request's Authorization
	// header. Not needed for a local server; required by hosted API services.
	APIKey string `yaml:"api_key"`
	// Model is the model id sent in the request. Defaults to whatever was
	// available locally when this build shipped; run `curl <endpoint>/v1/models`
	// to see what your server actually has loaded.
	Model string `yaml:"model"`
	// Prompt is the system prompt prepended to the transcript. The current
	// user's @username is appended at request time so the model can flag
	// where the reader is mentioned.
	Prompt string `yaml:"prompt"`
}

// AISearchConfig holds the settings for agentic search on the Search tab.
// The endpoint + model come from SummaryConfig (one local server); these
// fields tune the agent itself. Both default in fillDefaults.
type AISearchConfig struct {
	// Prompt is the system prompt that frames the search agent: how to use
	// the tools, when to stop, and to never answer from its own knowledge.
	// The available team names and the current scope are appended at request
	// time so the model knows where it can look.
	Prompt string `yaml:"prompt"`
	// MaxSteps caps how many tool-call rounds the agent may take before it is
	// forced to answer with whatever it has. Keeps a small model from looping
	// and bounds the per-search token + latency cost.
	MaxSteps int `yaml:"max_steps"`
	// TimeoutMinutes bounds the whole agentic run (all tool rounds together),
	// not a single request. Generous because each round waits on a local model;
	// raise it for a slow server or a high MaxSteps. Defaults in fillDefaults.
	TimeoutMinutes int `yaml:"timeout_minutes"`
}

// EmbeddingsConfig holds the settings for semantic search. Defaults in
// fillDefaults target a second local llama.cpp instance (separate port from the
// chat server) launched with --embeddings.
type EmbeddingsConfig struct {
	// Endpoint is the base URL of the OpenAI-compatible embeddings server. The
	// client appends "/v1/embeddings" (a trailing "/v1" is accepted too).
	// Defaults to a different port than Summary.Endpoint because an embedding
	// model and a chat model are separate llama.cpp instances.
	Endpoint string `yaml:"endpoint"`
	// APIKey is the optional Bearer token (not needed for a local server).
	APIKey string `yaml:"api_key"`
	// Model is the embedding model id sent in each request. EmbeddingGemma is
	// the default: it pairs with the Gemma chat model and supports Matryoshka
	// truncation (see Dim).
	Model string `yaml:"model"`
	// Dim truncates each embedding to its first Dim components (then
	// renormalizes) before storing — a Matryoshka model stays meaningful at a
	// smaller size, cutting the on-disk vector to Dim bytes. 0 keeps the model's
	// native dimensionality.
	Dim int `yaml:"dim"`
	// AutoIndex enables the TUI's background indexer, which embeds not-yet-
	// embedded messages while you use the app (newest first, plus new messages
	// as they arrive). Pointer so an absent key defaults to true while an
	// explicit `false` keeps it off — e.g. to reserve the GPU for the chat model
	// and only embed via the `matterbox embed` command. Either way matterbox
	// runs fine when the embeddings server is down (semantic search just
	// degrades to keyword).
	AutoIndex *bool `yaml:"auto_index"`
}

// PlaceholderServerURL is the stand-in server_url written into a fresh
// config when none is set. Commands that need a real server (e.g. `login`)
// treat a server_url still equal to this as "not configured yet".
const PlaceholderServerURL = "https://mattermost.example.com"

// defaultServerURL is a placeholder used when config.yaml is missing or
// has no server_url set. Point it at your own Mattermost instance by
// setting server_url in config.yaml.
const defaultServerURL = PlaceholderServerURL

// Summary defaults. The model is the one that was available on the local
// server (http://127.0.0.1:8321) at build time; override it in config.yaml
// once your server loads a different model.
const (
	defaultSummaryEndpoint = "http://127.0.0.1:8321"
	defaultSummaryModel    = "gemma-4-E4B-it-UD-Q4_K_XL.gguf"
	defaultSummaryPrompt   = "You are a concise assistant that summarizes Mattermost chat conversations for a busy reader.\n\n" +
		"Given the transcript below, produce a short summary that captures:\n" +
		"- the main topics discussed, grouped by theme;\n" +
		"- any decisions made and open questions still unanswered;\n" +
		"- concrete action items and who owns them.\n\n" +
		"Use short markdown bullet points. Refer to people by their @username exactly as written in the transcript. " +
		"Skip greetings and small talk. If little of substance was discussed, say so in one line."
)

// Embeddings defaults. The endpoint is a SEPARATE port from the summary/chat
// server (127.0.0.1:8321) because semantic search needs an embedding model
// loaded with --embeddings — its own llama.cpp instance. EmbeddingGemma is a
// Matryoshka model, so the default Dim truncates 768→256 to quarter the on-disk
// vector size at little quality cost.
const (
	defaultEmbeddingsEndpoint = "http://127.0.0.1:8322"
	defaultEmbeddingsModel    = "embeddinggemma-300m-qat-Q8_0.gguf"
	defaultEmbeddingsDim      = 256
)

// defaultSearchRecencyHalfLifeDays mirrors store.defaultRecencyHalfLife (90
// days): old enough to keep strong older matches reachable, recent-biased
// enough that stale chat sinks. Kept here so the config is self-documenting.
const defaultSearchRecencyHalfLifeDays = 90

// defaultGiphyRendition is the Giphy size posted when none is configured:
// fixed_height (200px tall) matches how the Mattermost GIF picker normally
// posts (a /200.gif), and is light enough that everyone in the channel loads
// it quickly.
const defaultGiphyRendition = "fixed_height"

// LanguageTool defaults: a locally-running server and per-message language
// auto-detection, so enabling the feature needs only `enabled: true`.
const (
	defaultLanguageToolURL  = "http://localhost:8010/v2"
	defaultLanguageToolLang = "auto"
)

// defaultMarkReadDelaySeconds is the dwell a channel must stay open before
// it's marked read. Long enough that an accidental peek doesn't clear
// unread, short enough not to feel laggy when you actually read it.
const defaultMarkReadDelaySeconds = 5

// defaultCodeTheme is the chroma style used to highlight fenced code blocks
// when code_theme is unset: monokai, a high-contrast dark scheme that suits the
// app's dark-terminal assumption. Any chroma style name (or the bundled
// everforest-dark) overrides it. See internal/ui/highlight.go.
const defaultCodeTheme = "monokai"

// defaultDownloadDir is where attachments are saved when no download_dir is
// configured. A leading "~" is expanded to the user's home directory in
// internal/ui when the directory is resolved.
const defaultDownloadDir = "~/Downloads"

// defaultGroupMessageSeconds is the window within which consecutive
// same-author messages collapse under a single header. Two minutes mirrors
// the grouping window the Mattermost web client and similar chat clients use.
const defaultGroupMessageSeconds = 120

// defaultCollapseLongMessages is the body-height threshold (in soft-wrapped
// visual rows) above which a message folds to a preview in the transcript.
const defaultCollapseLongMessages = 12

// AI-search defaults. The agent runs against the same local server as the
// summarizer (Summary.Endpoint / Summary.Model).
const (
	defaultAISearchMaxSteps       = 32
	defaultAISearchTimeoutMinutes = 4
	// The prompt frames the loop and the stopping rule only; how search_messages
	// works lives in its tool schema, which the model sees on every round
	// anyway. Saying it twice cost context the local model doesn't have and let
	// the two drift apart. Numbered steps, not bullets: a 2-3B model follows an
	// ordered procedure noticeably better than a rule list.
	defaultAISearchPrompt = "You are the search agent for a Mattermost chat archive. You answer only from messages you actually find with the tools — never from your own knowledge, and never by inventing content.\n\n" +
		"A question usually names three different things, and only one of them is something to search for:\n" +
		"- WHO — a person. Their name is not in the message text; it is who wrote it. Pass it as 'author'. Unsure of the spelling, or given a real name? Call find_people first.\n" +
		"- WHERE — a client, project, team or channel. That name lives in the channel title, not inside messages. Pass it as 'team' or 'channel', or find it with list_channels.\n" +
		"- WHAT — the actual subject. Only this belongs in 'query' and 'terms'.\n" +
		"Putting a WHO or a WHERE into 'terms' is the most common way to find nothing.\n\n" +
		"Nearly half of this archive is direct messages, and a DM belongs to no team — so a 'team' scope cannot see any of them. For \"did <person> do <thing> for <client>\", filter by the PERSON; the client name is what narrows it, not what you search for.\n\n" +
		"Work like this:\n" +
		"1. Call search_messages. Put a short description of what you want in 'query', and the words people would really have typed in 'terms' — jargon, product and tool names, error text, and the same words in any other language this team writes in. Route names per the rule above.\n" +
		"2. Read the results. If they answer the question, stop searching.\n" +
		"3. If they don't, search once more with different 'terms' or a rephrased 'query' — never repeat a call you already made. Follow up a hint that names a direct message or a channel: that is where the answer usually is.\n" +
		"4. Call read_around on a hit's mN ref only when you need the surrounding conversation to be sure.\n" +
		"5. Call finish with a one- or two-sentence answer naming the channel(s) the evidence came from. If nothing relevant turned up, say so plainly.\n\n" +
		"Two or three searches should be enough. Prefer answering from what you already found over searching again."
)

// legacyAISearchPrompts are the SHA-256 hashes of every previously shipped
// default agent prompt. A config carrying one of these was never edited by the
// user, so Load silently rolls it forward to the current default instead of
// leaving the agent driving a tool surface that no longer exists — which is
// exactly what happened when the tool gained modes and every existing config
// kept instructing the model to use parameters that had been renamed.
// Append a hash here whenever defaultAISearchPrompt changes; a prompt that
// matches nothing in the list is treated as the user's own and left alone.
var legacyAISearchPrompts = []string{
	"bf0c4a2d55f8e11e975e1f7d98f7aef297bb35fd031dc12f56369b721b94ce78", // v1: "2-4 strongest keywords"
	"60495222a3ce68f22858afb03b84e6b9ac623a6fcbe36bf5aeb4a6de5fe5c45d", // v2: OR'd 'queries' array
	"22add116d02b0653dacf7a519dbdda54a28c2b26e0279c5b921e82fbba1f40e3", // v3: any_of/all_of levers
	"9f5147154de7dac362cee42543857a67bcbae80d7b2e6b31dc69adb427715705", // v4: keyword/semantic/hybrid modes
	"8d036e307c0029ebb3f5ae0b26c2e13b7815c5653e37d6ad11013250ed4c49f6", // v5: query/terms, no person routing
}

// isLegacyAISearchPrompt reports whether s is a verbatim earlier default (and
// so safe to replace). Compared on the trimmed text, since round-tripping
// through the YAML block scalar can add or drop a trailing newline.
func isLegacyAISearchPrompt(s string) bool {
	sum := sha256.Sum256([]byte(strings.TrimSpace(s)))
	got := hex.EncodeToString(sum[:])
	for _, want := range legacyAISearchPrompts {
		if got == want {
			return true
		}
	}
	return false
}

// defaultListenNotifyPrompt frames the notification summary for the
// `matterbox listen` Telegram bridge. Kept short: the output is a push
// notification, not a report.
const defaultListenNotifyPrompt = "You are a notification assistant for a Mattermost user. " +
	"Summarize the conversation below in one or two short sentences suitable for a phone push " +
	"notification: who said what, and what (if anything) the reader needs to do. Be concise and " +
	"concrete, refer to people by their @username, and never invent details that aren't in the text."

// defaultReactions is the picker list used when the user hasn't
// configured their own. Names match Mattermost's emoji shortcodes.
var defaultReactions = []string{
	"+1",
	"-1",
	"heart",
	"tada",
	"eyes",
	"rocket",
	"laughing",
	"thinking_face",
}

// Path returns the canonical config file location.
func Path() (string, error) {
	return File("config.yaml")
}

// Load reads config.yaml, applies defaults, and writes the file back to
// disk if it didn't already exist so the user can discover what's
// configurable just by opening it. Parse errors are surfaced verbatim
// (the user wrote something we couldn't make sense of — silently
// falling back to defaults would hide the typo).
func Load() (*Config, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	cfg := &Config{}
	b, err := os.ReadFile(p)
	switch {
	case errors.Is(err, os.ErrNotExist):
		cfg.fillDefaults()
		if werr := writeConfig(p, cfg); werr != nil {
			// Non-fatal: the app can run without persisting the file.
			fmt.Fprintf(os.Stderr, "matterbox: could not write default config to %s: %v\n", p, werr)
		}
		return cfg, nil
	case err != nil:
		return nil, fmt.Errorf("read config: %w", err)
	}
	if err := yaml.Unmarshal(b, cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", p, err)
	}
	tightenConfigPerms(p)
	// An existing config from before the summary feature won't have the
	// section at all. Detect that (whole section empty), fill the defaults,
	// and rewrite the file once so the discovered model + prompt show up as
	// editable defaults. Best-effort: a failed rewrite only means the file
	// keeps working off in-memory defaults.
	// A config still carrying an earlier shipped agent prompt gets rolled
	// forward (see legacyAISearchPrompts); a customized one is left alone.
	stalePrompt := isLegacyAISearchPrompt(cfg.AISearch.Prompt)
	if stalePrompt {
		cfg.AISearch.Prompt = ""
	}
	addDefaults := stalePrompt || cfg.Summary == (SummaryConfig{}) || cfg.AISearch == (AISearchConfig{}) || cfg.Embeddings == (EmbeddingsConfig{}) || cfg.Embeddings.AutoIndex == nil || cfg.Search == (SearchConfig{}) || cfg.MarkReadDelaySeconds == nil || cfg.GroupMessageSeconds == nil || cfg.CollapseLongMessages == nil || cfg.CollapsePreviewLines == nil || cfg.DownloadDir == "" || cfg.SQLTab == nil || cfg.Keybindings.NavModifier == "" || cfg.Keybindings.VimNav == "" || cfg.EmojiImages == "" || cfg.ImageThumbnails == "" || cfg.ImageClick == "" || cfg.FilePreviews == "" || cfg.CodeTheme == "" || cfg.Animations.CustomEmoji == nil || cfg.Animations.ImagePreview == nil || cfg.Animations.InlineImages == nil || cfg.Animations.NativeGIFProtocol != nil || cfg.Giphy.Rendition == "" || cfg.Listen.NotifyOnMention == nil || cfg.Listen.Summarize == nil || cfg.Listen.NotifyPrompt == "" || cfg.Listen.RespectMutes == nil || cfg.Listen.RespectDND == nil || cfg.Listen.TwoWay == nil || cfg.Listen.NotifyDMs == nil || cfg.Listen.NotifyDelaySeconds == nil
	cfg.fillDefaults()
	if addDefaults {
		if werr := writeConfig(p, cfg); werr != nil {
			fmt.Fprintf(os.Stderr, "matterbox: could not add LLM defaults to %s: %v\n", p, werr)
		}
	} else {
		// An already-complete config isn't rewritten, but still make sure the
		// editor-autocomplete support (schema file + header modeline) is in place.
		ensureAutocomplete(p, b)
	}
	return cfg, nil
}

func (c *Config) fillDefaults() {
	if c.ServerURL == "" {
		c.ServerURL = defaultServerURL
	}
	if c.GitHub.BaseURL == "" {
		c.GitHub.BaseURL = "https://github.com"
	}
	if len(c.Reactions) == 0 {
		c.Reactions = append([]string(nil), defaultReactions...)
	}
	if c.Summary.Endpoint == "" {
		c.Summary.Endpoint = defaultSummaryEndpoint
	}
	if c.Summary.Model == "" {
		c.Summary.Model = defaultSummaryModel
	}
	if c.Summary.Prompt == "" {
		c.Summary.Prompt = defaultSummaryPrompt
	}
	if c.AISearch.Prompt == "" {
		c.AISearch.Prompt = defaultAISearchPrompt
	}
	if c.AISearch.MaxSteps <= 0 {
		c.AISearch.MaxSteps = defaultAISearchMaxSteps
	}
	if c.AISearch.TimeoutMinutes <= 0 {
		c.AISearch.TimeoutMinutes = defaultAISearchTimeoutMinutes
	}
	if c.Embeddings.Endpoint == "" {
		c.Embeddings.Endpoint = defaultEmbeddingsEndpoint
	}
	if c.Embeddings.Model == "" {
		c.Embeddings.Model = defaultEmbeddingsModel
	}
	if c.Embeddings.Dim <= 0 {
		c.Embeddings.Dim = defaultEmbeddingsDim
	}
	if c.Embeddings.AutoIndex == nil {
		t := true
		c.Embeddings.AutoIndex = &t
	}
	if c.Search.RecencyHalfLifeDays <= 0 {
		c.Search.RecencyHalfLifeDays = defaultSearchRecencyHalfLifeDays
	}
	if c.MarkReadDelaySeconds == nil {
		d := defaultMarkReadDelaySeconds
		c.MarkReadDelaySeconds = &d
	}
	if c.GroupMessageSeconds == nil {
		d := defaultGroupMessageSeconds
		c.GroupMessageSeconds = &d
	}
	if c.CollapseLongMessages == nil {
		d := defaultCollapseLongMessages
		c.CollapseLongMessages = &d
	}
	if c.CollapsePreviewLines == nil {
		// Two-thirds of the fold threshold: a preview generous enough to
		// recognise the message while still saving most of the screen.
		d := max(1, *c.CollapseLongMessages*2/3)
		c.CollapsePreviewLines = &d
	}
	if c.CustomStatus == nil {
		t := true
		c.CustomStatus = &t
	}
	if c.DateSeparators == nil {
		t := true
		c.DateSeparators = &t
	}
	if c.DownloadDir == "" {
		c.DownloadDir = defaultDownloadDir
	}
	if c.SQLTab == nil {
		f := false
		c.SQLTab = &f
	}
	if c.UpdateCheck.Enabled == nil {
		t := true
		c.UpdateCheck.Enabled = &t
	}
	if c.LanguageTool.Enabled == nil {
		f := false
		c.LanguageTool.Enabled = &f
	}
	if c.LanguageTool.ServerURL == "" {
		c.LanguageTool.ServerURL = defaultLanguageToolURL
	}
	if c.LanguageTool.Language == "" {
		c.LanguageTool.Language = defaultLanguageToolLang
	}
	if c.LanguageTool.Picky == nil {
		f := false
		c.LanguageTool.Picky = &f
	}
	if c.Keybindings.NavModifier == "" {
		// Default to the ctrl modifier, but honour a pre-NavModifier config's
		// ctrl_arrow_nav: false by migrating it to "none".
		c.Keybindings.NavModifier = "ctrl"
		if c.Keybindings.CtrlArrowNav != nil && !*c.Keybindings.CtrlArrowNav {
			c.Keybindings.NavModifier = "none"
		}
	}
	if c.Keybindings.VimNav == "" {
		c.Keybindings.VimNav = "global"
	}
	// The legacy toggle has been folded into NavModifier; drop it so a
	// rewritten config carries only the new key.
	c.Keybindings.CtrlArrowNav = nil
	if c.EmojiImages == "" {
		c.EmojiImages = "auto"
	}
	// Off rather than auto: an existing config predates the option, and silently
	// changing how every image message renders on upgrade would be a surprise.
	// The welcome wizard's last step offers it, which is where people find it.
	if c.ImageThumbnails == "" {
		c.ImageThumbnails = "off"
	}
	switch c.FilePreviews {
	case "auto", "off":
	default:
		c.FilePreviews = "auto"
	}
	switch c.ImageClick {
	case "preview", "open", "download", "off":
	default:
		c.ImageClick = "preview"
	}
	if c.CodeTheme == "" {
		c.CodeTheme = defaultCodeTheme
	}
	if c.Animations.CustomEmoji == nil {
		t := true
		c.Animations.CustomEmoji = &t
	}
	if c.Animations.ImagePreview == nil {
		t := true
		c.Animations.ImagePreview = &t
	}
	if c.Animations.InlineImages == nil {
		t := true
		c.Animations.InlineImages = &t
	}
	// Migrate the pre-rename native_gif_protocol key into native_animation, then
	// drop it so a rewrite persists the new name only. Either key being true wins:
	// the new one is a plain bool, so an explicit `native_animation: false` is
	// indistinguishable from an absent one and can't out-vote a legacy true.
	if !c.Animations.NativeAnimation && c.Animations.NativeGIFProtocol != nil {
		c.Animations.NativeAnimation = *c.Animations.NativeGIFProtocol
	}
	c.Animations.NativeGIFProtocol = nil
	if c.Giphy.Rendition == "" {
		c.Giphy.Rendition = defaultGiphyRendition
	}
	if c.Listen.NotifyOnMention == nil {
		t := true
		c.Listen.NotifyOnMention = &t
	}
	if c.Listen.Summarize == nil {
		t := true
		c.Listen.Summarize = &t
	}
	if c.Listen.NotifyPrompt == "" {
		c.Listen.NotifyPrompt = defaultListenNotifyPrompt
	}
	if c.Listen.RespectMutes == nil {
		t := true
		c.Listen.RespectMutes = &t
	}
	if c.Listen.RespectDND == nil {
		t := true
		c.Listen.RespectDND = &t
	}
	if c.Listen.TwoWay == nil {
		t := true
		c.Listen.TwoWay = &t
	}
	if c.Listen.NotifyDMs == nil {
		f := false
		c.Listen.NotifyDMs = &f
	}
	if c.Listen.NotifyDelaySeconds == nil {
		d := 60
		c.Listen.NotifyDelaySeconds = &d
	}
}

// Save writes cfg to config.yaml, replacing the file (with the documented
// header). Used by the setup wizard (`matterbox welcome`) to persist settings
// chosen interactively. Callers that only want to change one setting should
// Load, mutate, then Save so unrelated keys survive.
func Save(cfg *Config) error {
	p, err := Path()
	if err != nil {
		return err
	}
	return writeConfig(p, cfg)
}

// SaveTeamOrder persists the given left-to-right team-tab ordering to
// config.yaml, leaving every other setting as it is on disk. Best-effort
// from the caller's perspective: the UI fires this after each reorder and
// ignores the error, since a failed write only loses the new ordering.
func SaveTeamOrder(order []string) error {
	cfg, err := Load()
	if err != nil {
		return err
	}
	cfg.TeamOrder = order
	p, err := Path()
	if err != nil {
		return err
	}
	return writeConfig(p, cfg)
}

// SaveTelemetry persists the telemetry consent (and its anonymous id), leaving
// every other setting as it is on disk. Load-mutate-write like SaveTeamOrder,
// because the caller is a long-running process whose in-memory config may have
// drifted from the file, and a consent flag is the last thing that should drag
// unrelated stale values back to disk.
func SaveTelemetry(t TelemetryConfig) error {
	cfg, err := Load()
	if err != nil {
		return err
	}
	cfg.Telemetry = t
	p, err := Path()
	if err != nil {
		return err
	}
	return writeConfig(p, cfg)
}

// SaveImageClick persists the image_click setting (preview / open / download /
// off), leaving every other setting as it is on disk. Same load-mutate-write
// shape as SaveTeamOrder: the TUI may have drifted from the file, and a single
// preference change must not rewrite unrelated stale values.
func SaveImageClick(action string) error {
	cfg, err := Load()
	if err != nil {
		return err
	}
	cfg.ImageClick = action
	p, err := Path()
	if err != nil {
		return err
	}
	return writeConfig(p, cfg)
}

// writeConfig serialises a config to disk with a small header so the file
// reads as documentation as well as data.
// tightenConfigPerms drops group/other permissions on an existing config.
// Configs written by builds before FileMode are world-readable, and this file
// can hold a GitLab token, a Jira API token and a Telegram bot token — so it
// is tightened wherever it is read, not only when it happens to be rewritten.
// Best-effort and silent: a read-only or foreign-owned config still loads.
func tightenConfigPerms(p string) {
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm()&0o077 == 0 {
		return
	}
	_ = os.Chmod(p, fi.Mode().Perm()&^0o077)
}

// FileMode is the permission bits config.yaml is written with. It holds
// credentials — gitlab.token, jira.api_token, telegram.bot_token — so it is
// owner-only, like the session token file next to it.
const FileMode os.FileMode = 0o600

func writeConfig(p string, cfg *Config) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	body, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	const header = schemaModeline +
		"# matterbox configuration\n" +
		"# server_url: Mattermost base URL (https://...).\n" +
		"# reactions:  emoji shortcodes shown in the reaction picker (R on a message).\n" +
		"# team_order: left-to-right team tabs (team names); reorder in-app with < / >.\n" +
		"# summary:    the '> Summarize' command (ctrl+k). endpoint is an\n" +
		"#             OpenAI-compatible server; api_key is an optional Bearer\n" +
		"#             token for hosted APIs; model is sent verbatim; prompt is\n" +
		"#             the system prompt prepended to the chat transcript.\n" +
		"# ai_search:  agentic search on the Search tab (a query ending in '?').\n" +
		"#             Reuses the summary endpoint+model; prompt frames the agent,\n" +
		"#             max_steps caps the tool-call rounds, timeout_minutes bounds\n" +
		"#             the whole run.\n" +
		"# embeddings: semantic search. A SEPARATE OpenAI-compatible server from\n" +
		"#             summary (its own port + an embedding model loaded with\n" +
		"#             --embeddings; see scripts/llama-embeddings.sh). model is\n" +
		"#             sent verbatim; dim truncates each vector (Matryoshka) to\n" +
		"#             that many dimensions before storing; auto_index toggles the\n" +
		"#             background indexer (false = embed only via `matterbox embed`).\n" +
		"# search:     ranking for the Search tab and AI search. recency_half_life_days\n" +
		"#             halves a match's relevance weight per that many days of age\n" +
		"#             (lower = stronger recency bias; default 90).\n" +
		"# mark_read_delay_seconds: how long a channel must stay open before it's\n" +
		"#             marked read (default 5). 0 marks read immediately on open.\n" +
		"# group_message_seconds: collapse the name+time header on consecutive\n" +
		"#             messages from the same person sent within this many seconds\n" +
		"#             of each other (default 120). 0 keeps a header on every\n" +
		"#             message.\n" +
		"# collapse_long_messages: fold a message taller than this many wrapped\n" +
		"#             rows down to a preview plus a \"… N more lines\" footer, so a\n" +
		"#             big paste doesn't bury the conversation (default 12; press z\n" +
		"#             on the message to expand). 0 disables folding — everything\n" +
		"#             renders in full.\n" +
		"# collapse_preview_lines: how many leading rows a folded message keeps as\n" +
		"#             its preview (default: two-thirds of collapse_long_messages).\n" +
		"#             Clamped to 1…collapse_long_messages; ignored when folding is\n" +
		"#             off.\n" +
		"# custom_status: show DM partners' custom statuses (default true); false\n" +
		"#             shows presence dots only.\n" +
		"# download_dir: where the download-attachment key (s on a message) saves\n" +
		"#             files (default ~/Downloads). A leading ~ is expanded and the\n" +
		"#             directory is created on first download.\n" +
		"# attach_on_drop: attach a file dragged onto the terminal (default true).\n" +
		"#             Terminals deliver a drop by pasting the file's path, so this\n" +
		"#             is a heuristic: a paste that is nothing but existing absolute\n" +
		"#             file paths is attached instead of typed into the composer.\n" +
		"#             Set false to paste such paths as plain text.\n" +
		"# sql_tab:    show the read-only SQL tab — a query editor over your local\n" +
		"#             message cache whose rows render as chat messages (default\n" +
		"#             false, hidden). Set true to add it to the tab strip.\n" +
		"# feed_show_muted: include muted channels in the unread feed and its tab\n" +
		"#             badge (default false — muting opts a channel out of the\n" +
		"#             feed). This only sets the startup state; M on the Feed tab\n" +
		"#             toggles it for the session.\n" +
		"# kaomoji_options: extra entries for the /kaomoji picker, listed after the\n" +
		"#             built-in set, e.g. [\"(╯°□°)╯︵ ┻━┻\", \"(づ｡◕‿‿◕｡)づ\"].\n" +
		"# keybindings: nav_modifier sets the modifier for arrow-key team/channel\n" +
		"#             navigation: ctrl (default), alt, shift, super (the ⌘/Windows\n" +
		"#             key; also \"cmd\"), meta, hyper, or none. On macOS ctrl+arrows\n" +
		"#             clash with Mission Control — try shift, or super on a\n" +
		"#             Kitty-protocol terminal (Ghostty/kitty/WezTerm).\n" +
		"#             vim_nav controls the ctrl+h/j/k/l keys: global (default,\n" +
		"#             navigate from anywhere incl. while typing), reading (navigate\n" +
		"#             only outside text inputs, freeing ctrl+h/ctrl+k for the\n" +
		"#             composer's emacs editing), or off. Arrow nav stays on in all\n" +
		"#             modes.\n" +
		"#             bindings rebinds individual actions by id: a single key or a\n" +
		"#             list, e.g.  bindings: {compose: [i, a], delete_post: shift+d}.\n" +
		"#             An empty list or \"none\" unbinds. Modifiers: ctrl/alt/shift/\n" +
		"#             super/meta/hyper. Unknown action ids and bad chords are\n" +
		"#             reported at startup with the full list of valid actions.\n" +
		"#             Jump-to actions: goto_team (alt+1…9), goto_dm (alt+d),\n" +
		"#             goto_feed (alt+u); search_here / search_all answer to\n" +
		"#             ctrl+f / ctrl+shift+f. On macOS, alt+ reaches the app only\n" +
		"#             with macos-option-as-alt = true in Ghostty — otherwise\n" +
		"#             rebind these here (e.g. goto_team: [super+1, …]).\n" +
		"# emoji_images: render custom (server) emoji as inline images via the\n" +
		"#             Kitty graphics protocol. auto (default) enables them on a\n" +
		"#             Kitty/Ghostty truecolor terminal outside tmux; off keeps\n" +
		"#             literal :name: text. Unicode emoji are unaffected.\n" +
		"# image_thumbnails: draw image attachments as inline thumbnails in the\n" +
		"#             transcript, so you see the image without pressing space for\n" +
		"#             the full-size preview. off (default) shows just the filename\n" +
		"#             line; auto draws thumbnails wherever emoji_images works (same\n" +
		"#             Kitty-graphics terminal gate). Space still opens the full\n" +
		"#             preview either way.\n" +
		"# image_click: what a mouse click on a rendered inline thumbnail does\n" +
		"#             (needs image_thumbnails: auto). preview (default) opens the\n" +
		"#             in-app full-size preview (same as space); open hands it to\n" +
		"#             the OS/browser (same as o); download saves it to download_dir\n" +
		"#             (same as s for attachments); off leaves the click as a plain\n" +
		"#             message select. Only the thumbnail cells are clickable — not\n" +
		"#             the filename chip or the rest of the message. Also settable\n" +
		"#             live via \"> Image click on thumbnail\".\n" +
		"# code_theme: colour scheme for syntax-highlighting fenced code blocks in\n" +
		"#             messages. Any chroma style name — monokai (default), dracula,\n" +
		"#             github-dark, gruvbox, nord, onedark, catppuccin-mocha,\n" +
		"#             tokyonight-night, … — plus the bundled everforest-dark. An\n" +
		"#             unknown name falls back to the default; NO_COLOR disables\n" +
		"#             code colour entirely.\n" +
		"# animations: optional motion effects, off-able if distracting.\n" +
		"#             custom_emoji (default true) animates GIF custom emoji in\n" +
		"#             place; image_preview (default true) animates GIFs in the\n" +
		"#             space-to-preview modal; inline_images (default true) animates\n" +
		"#             GIF thumbnails in the transcript, but only while they're on\n" +
		"#             screen. false freezes any of them on frame one.\n" +
		"#             native_animation (default false, experimental) plays all of\n" +
		"#             the above via the Kitty graphics protocol's native animation\n" +
		"#             frames instead of client-side re-transmission on a timer, so\n" +
		"#             the terminal times and loops the frames itself. Needs\n" +
		"#             animation-frame support beyond what most Kitty-class terminals\n" +
		"#             implement; a terminal that doesn't support it may show a\n" +
		"#             frozen or blank image instead of falling back, which is why\n" +
		"#             this needs an explicit opt-in. In a binary built with the\n" +
		"#             `video` tag it also plays mp4/webm/mov/webp video (space\n" +
		"#             streams the whole clip). (Was native_gif_protocol; still read.)\n" +
		"# giphy:      expand a pasted Giphy link into an inline image. The link is\n" +
		"#             turned into ![alt](url) instantly (offline, from its id);\n" +
		"#             with api_key set (https://developers.giphy.com, or the\n" +
		"#             GIPHY_API_KEY env var) the line is then upgraded with the\n" +
		"#             GIF's real title. rendition picks the size: fixed_height\n" +
		"#             (default, 200px), fixed_height_small (100px), fixed_width,\n" +
		"#             downsized / downsized_medium (need api_key), or original.\n" +
		"# telegram:   outbound bridge for `matterbox listen`. bot_token is a\n" +
		"#             @BotFather token; chat_id is the destination (numeric id, or\n" +
		"#             @channelusername). Empty bot_token disables delivery.\n" +
		"# listen:     the `matterbox listen` daemon. notify_on_mention (default\n" +
		"#             true) forwards direct @mentions and DMs to Telegram;\n" +
		"#             summarize (default true) sends an LLM summary of the\n" +
		"#             surrounding context (via the summary endpoint+model, falling\n" +
		"#             back to raw text when it's down) instead of the bare message;\n" +
		"#             notify_prompt is that summary's system prompt;\n" +
		"#             respect_mutes (default true) skips channels you muted in\n" +
		"#             Mattermost; respect_dnd (default true) skips notifications\n" +
		"#             while your Mattermost status is Do Not Disturb (status_change\n" +
		"#             websocket events; urgent notify actions still bypass);\n" +
		"#             quiet_hours (e.g. \"22:00-08:00\", local, may wrap\n" +
		"#             midnight; empty = always on) suppresses pushes in that window\n" +
		"#             (messages are still cached — use the bot's /unread);\n" +
		"#             two_way (default true) enables replying from Telegram and the\n" +
		"#             /search /unread /digest commands (needs telegram.chat_id);\n" +
		"#             notify_dms (default false) also forwards DM messages — off by\n" +
		"#             default so chatting in a DM you're actively reading stays quiet;\n" +
		"#             notify_delay_seconds (default 60) waits this long before sending\n" +
		"#             the notification, then checks the server's read state — if any\n" +
		"#             client marked the channel read during the window the notification\n" +
		"#             is suppressed (0 = deliver immediately, no read-check).\n" +
		"#             A notification is always skipped for the conversation you have\n" +
		"#             open and focused in a matterbox TUI on this machine — you're\n" +
		"#             already reading it. Rules gate on the same thing with viewing.\n" +
		"# rules:      event automation for `matterbox listen`. Each rule has an\n" +
		"#             optional on: (which events it reacts to — message (default),\n" +
		"#             edit, delete, reaction, reaction_removed, or schedule), a\n" +
		"#             match (conditions, ANDed) and actions (run in order). An\n" +
		"#             `on: schedule` rule needs a schedule: { cron: \"0 9 * * 1-5\" }\n" +
		"#             or { every: 30m } and fires off the clock, not off a message.\n" +
		"#             Match on\n" +
		"#             channel (display-name glob or id), author, message (RE2 regexp\n" +
		"#             over the body *and* any attachment text; its capture groups\n" +
		"#             reach templates as .match), mention (you were @named), dm,\n" +
		"#             from_me (your own posts; set false to skip them), from_bot,\n" +
		"#             channel_type (public/private/dm/group), has_file, is_thread,\n" +
		"#             following (you follow the post's thread),\n" +
		"#             emoji + reactor (reaction triggers), time: { after, before,\n" +
		"#             days } (a local-clock window), viewing (the\n" +
		"#             channel is open + focused in your TUI — `viewing: false`\n" +
		"#             keeps a desktop-notify rule off the chat you're reading);\n" +
		"#             channel and\n" +
		"#             author take a single value or a list (match any), and a nested\n" +
		"#             not: inverts a sub-match. A frequency: { count, within, by }\n" +
		"#             block fires the rule only on a burst (count matches within the\n" +
		"#             window, grouped by author/channel/global); a state: condition\n" +
		"#             (or list) matches on the persistent ledger (key + exists/eq/ne/\n" +
		"#             gt/gte/lt/lte). Actions: notify\n" +
		"#             (Telegram; urgent bypasses quiet_hours/mutes, chat_id routes\n" +
		"#             elsewhere), exec (run a command; the post is piped in as JSON +\n" +
		"#             MATTERBOX_* env vars), webhook (POST the post as JSON; headers\n" +
		"#             add request headers, values expanded from $ENV), react (emoji),\n" +
		"#             mark_read, log, and the persistent ledger actions state_set /\n" +
		"#             state_incr / state_del (key/value are templates over the post,\n" +
		"#             exposed to later actions via .state and MATTERBOX_STATE*).\n" +
		"#             stop: true ends evaluation. With no rules the daemon uses a\n" +
		"#             built-in notify rule from the listen options above.\n" +
		"#             `matterbox rules list/test/stats/state` inspect and dry-run\n" +
		"#             them; a SIGHUP (systemctl --user reload matterbox-listen)\n" +
		"#             swaps an edited ruleset in without a restart. Full\n" +
		"#             reference + examples in docs/rules.md.\n" +
		"# jira:       the issue side panel. Press v on a message naming a Jira\n" +
		"#             issue to fetch it from Jira Cloud and view it inline.\n" +
		"#             base_url is the instance root (https://you.atlassian.net);\n" +
		"#             email + api_token are the Cloud Basic-auth pair (an API\n" +
		"#             token from id.atlassian.com, or the JIRA_API_TOKEN env var).\n" +
		"#             projects allowlists project keys (e.g. [ABC, PROJ]) whose\n" +
		"#             bare ids (ABC-123) open the panel; empty means only full\n" +
		"#             atlassian.net/browse/KEY links are detected.\n" +
		"#             story_points_field pins the story-points custom field id\n" +
		"#             (e.g. customfield_10016); empty auto-detects it.\n" +
		"# gitlab:     the merge-request side panel. Press v on a message linking a\n" +
		"#             merge request to fetch it from GitLab and view it inline\n" +
		"#             (title, pipeline status, merge readiness, approvals).\n" +
		"#             base_url is the instance root (https://git.example.com);\n" +
		"#             token is a personal/project access token (read_api to view,\n" +
		"#             api to approve/merge). Empty token falls back to GITLAB_TOKEN\n" +
		"#             or an existing glab CLI login for the same host.\n" +
		"# github:     the issue / pull-request side panel. Same open key (v).\n" +
		"#             base_url defaults to https://github.com. Empty token falls\n" +
		"#             back to GITHUB_TOKEN/GH_TOKEN, then an existing `gh auth\n" +
		"#             login`, then optional `matterbox github login` OAuth.\n" +
		"#             client_id is only needed for that optional device-flow login.\n" +
		"# language_tool: composer grammar/spell check (off by default). enabled\n" +
		"#             true turns it on; while you type the draft is checked against\n" +
		"#             a LanguageTool server and mistakes are underlined in place —\n" +
		"#             alt+g opens the suggestions for the mistake at the cursor.\n" +
		"#             server_url is the API /v2 root (default\n" +
		"#             http://localhost:8010/v2); language is the code to check\n" +
		"#             against — en-US, en-GB, nl, … or auto (default) to detect\n" +
		"#             it per message; picky true enables strict mode (extra\n" +
		"#             style/typography/grammar rules; default false).\n" +
		"# telemetry:  anonymous usage + error reporting, off unless you opted in\n" +
		"#             (`matterbox welcome` asks; using the client never does).\n" +
		"#             enabled false stops it for good;\n" +
		"#             anonymous_id is the random id events are grouped by —\n" +
		"#             delete it for a fresh one. Details:\n" +
		"#             https://matterbox.work/docs/telemetry\n"
	out := append([]byte(header), body...)
	// An existing file is updated in place instead, so the user's comments
	// and any keys this version doesn't know survive the save.
	if existing, err := os.ReadFile(p); err == nil {
		merged, ok, err := mergeConfigYAML(existing, cfg)
		if err != nil {
			return err
		}
		if ok {
			out = merged
			if !hasSchemaModeline(merged) {
				out = append([]byte(schemaModeline), merged...)
			}
		}
	}
	if err := os.WriteFile(p, out, FileMode); err != nil {
		return err
	}
	// WriteFile leaves an existing file's mode alone, so tighten it explicitly:
	// configs written by older builds (or copied in by hand) are world-readable
	// and this file can hold GitLab/Jira/Telegram tokens.
	if err := os.Chmod(p, FileMode); err != nil {
		return err
	}
	// Drop the JSON Schema next to the config so a YAML-aware editor picks up
	// the schemaModeline in the header above and offers autocomplete. Non-fatal:
	// a failure only loses editor assistance, not the (already written) config.
	if err := writeSchemaBeside(p); err != nil {
		fmt.Fprintf(os.Stderr, "matterbox: could not write config schema next to %s: %v\n", p, err)
	}
	return nil
}
