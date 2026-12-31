package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/atotto/clipboard"
	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/aisearch"
	"matterbox/internal/config"
	"matterbox/internal/editor"
	"matterbox/internal/embed"
	"matterbox/internal/forge"
	"matterbox/internal/forge/github"
	"matterbox/internal/forge/gitlab"
	"matterbox/internal/hidden"
	"matterbox/internal/jira"
	"matterbox/internal/languagetool"
	"matterbox/internal/mm"
	"matterbox/internal/opener"
	"matterbox/internal/replyto"
	"matterbox/internal/semindex"
	"matterbox/internal/store"
	"matterbox/internal/telemetry"
	"matterbox/internal/update"
	"matterbox/internal/viewport"

	"matterbox/internal/safeterm"
)

// inputPromptFunc returns a PromptFunc for the input editor that only
// renders the given prompt string on the first visual line and pads
// continuation lines with two spaces, keeping multi-line content
// visually aligned. promptWidth (passed to SetPromptFunc) must equal
// the rune width of the prompt — currently always "> " or "↳ ", both 2.
func inputPromptFunc(prompt string) func(visualLine int, focused bool) string {
	return func(visualLine int, _ bool) string {
		if visualLine == 0 {
			return prompt
		}
		return "  "
	}
}

type focus int

const (
	focusChannels focus = iota
	focusMessages
	focusThread
	focusInput
	focusAttachments
	focusTeams
	focusSearch
	focusFeed
	focusRef
	focusInfo
	focusSQL
	focusSQLResults
)

const numFocus = 12

// dmTeamID is a synthetic team identifier used to bucket DMs / group-DMs,
// which carry an empty Channel.TeamId on the server.
const dmTeamID = "__dm__"

// searchTeamID is a synthetic team identifier for the virtual "Search"
// tab. Its body is the live-search UI (input + result bubbles) rather
// than the channel list.
const searchTeamID = "__search__"

// feedTeamID is a synthetic team identifier for the virtual "Feed" tab.
// Its body is the combined unread feed (one bubble per unread channel)
// rather than the channel list. No channels are stored under this key —
// the feed is computed on demand from m.unread / m.mentions across every
// bucket.
const feedTeamID = "__feed__"

// sqlTeamID is a synthetic team identifier for the virtual "SQL" tab. Its
// body is a read-only SQL editor over the local message cache; results render
// as chat messages. See internal/ui/sqltab.go.
const sqlTeamID = "__sql__"

type tabKind int

const (
	tabTeam tabKind = iota
	tabDM
	tabSearch
	tabFeed
	tabSQL
)

type Model struct {
	client *mm.Client
	ctx    context.Context

	me          *model.User
	teams       []*model.Team
	teamsLoaded bool
	// teamOrder is the user's preferred left-to-right team-tab ordering,
	// by URL name, loaded from config.yaml and re-saved after each in-app
	// reorder. applyTeamOrder uses it to sort m.teams; teams not listed
	// fall to the end alphabetically.
	teamOrder      []string
	hasDMs         bool
	channels       map[string][]*model.Channel // teamID → channels (DMs under dmTeamID)
	channelsLoaded bool
	members        model.ChannelMembersWithTeamData
	membersLoaded  bool
	// mutedChannels is the set of channel ids the user has muted, derived from
	// members' notify props. Rebuilt by setMembers whenever members changes so
	// channelMuted is an O(1) lookup instead of a linear members scan — the feed
	// badge tally calls it once per unread/mention channel on every render.
	mutedChannels map[string]bool
	userNames     map[string]string // userID → username

	// deactivatedUsers is the set of user ids whose account has been
	// deactivated (User.DeleteAt != 0). It is filled from the full user
	// records we already fetch — the DM-partner batch behind the sidebar and
	// the channel-info member list — and kept current by user_updated events.
	// Dead accounts are hidden from the DM sidebar and the member list.
	deactivatedUsers map[string]bool

	// Presence + custom status for DM partners. statuses is the live
	// presence (online/away/dnd; offline/unknown absent) refreshed by the
	// poll + status_change WS events. customStatuses holds the emoji/text a
	// user set, captured with the DM-name fetch and refreshed via
	// user_updated WS events. showCustomStatus snapshots the config flag;
	// statusPollStarted guards against starting more than one poll timer.
	statuses          map[string]string
	customStatuses    map[string]model.CustomStatus
	showCustomStatus  bool
	statusPollStarted bool

	// launchEnv holds the app_started properties between New() (which has the
	// config) and the point every late-arriving fact is in (the graphics probe,
	// the channel list). Nil once sent, and nil for the whole session when
	// telemetry is off. See telemetryapp.go.
	launchEnv *telemetry.Env

	// tel carries the telemetry state that spans two events — a conversation
	// opened here and painted there, a search issued on one goroutine and
	// answered on another. Behind a pointer so an opted-out session pays eight
	// bytes rather than the struct on every per-keystroke Model copy, and so
	// View (value receiver) can still record a slow frame. Nil when telemetry
	// is off; every method on it is nil-safe. See telemetryui.go.
	tel *uiTelemetry

	// mouseEnabled mirrors config.Mouse: when true, View requests mouse
	// reporting — the wheel scrolls the focused message/thread pane and the
	// Search / Feed result lists (see handleMouseWheel), clicks switch
	// team/channel, select messages, and select/open Search hits & Feed bubbles,
	// and drags select text to copy. Off keeps the terminal's native text selection.
	mouseEnabled bool

	// imageClick mirrors config.ImageClick: what a mouse click on a rendered
	// inline thumbnail does — "preview", "open", "download", or "off". See
	// imageclick.go. Only the thumbnail cells carry the OSC 8 target.
	imageClick string

	// attachOnDrop mirrors config.AttachOnDrop: when true, a paste that is
	// nothing but existing absolute file paths is treated as a drag-and-drop
	// (terminals deliver a drop as a pasted path) and attached rather than
	// typed into the composer. See dropfiles.go.
	attachOnDrop bool

	// hover is the clickable element the pointer is currently over (a team tab
	// or a channel row), painted with a hover style; textSel is an in-progress
	// or just-finished click-drag text selection in the message, thread,
	// reference, or channel-info pane.
	// wrapIdx caches one pane's content split into logical lines plus each line's
	// visual-row start, keyed by content version, so a drag maps screen cells to
	// content coordinates without re-measuring every line per motion event. All
	// three live in mouse.go.
	hover   hoverState
	textSel textSel
	// composerDrag is true while a left-button drag that began in the compose
	// box is in flight; the editor owns the selection itself (see editor.Model),
	// this only routes motion/release back to it. Lives in mouse.go.
	composerDrag bool
	// sidePaneW is the right detail pane's width once its divider has been
	// dragged (0 = half the right area); paneDrag is true while that drag is in
	// flight; paneDragOff is the pressed column's distance left of the border,
	// so grabbing either side of it doesn't make it jump. All live in mouse.go.
	sidePaneW   int
	paneDrag    bool
	paneDragOff int
	wrapIdx     wrapCache
	// clickCount / lastClick* synthesise double- and triple-clicks: the terminal
	// only reports individual presses, so handleMouseClick counts presses landing
	// at (about) the same cell within multiClickInterval. 2 selects a word, 3 a
	// line; a 4th press restarts the cycle. Lives in mouse.go.
	clickCount             int
	lastClickAt            time.Time
	lastClickX, lastClickY int
	// hoverLink is the link the pointer is currently over (empty url = none). The
	// post owning it re-renders with that link background-highlighted (markdownBody
	// + the hover bit in postLineFingerprint) and the footer shows its target. See
	// linkclick.go.
	hoverLink hoverLink

	teamIdx    int
	channelIdx int
	chanOff    int

	// openChannelID is the channel whose messages m.posts holds — i.e.
	// what the messages pane is actually showing. It is distinct from the
	// sidebar cursor (m.channelIdx), which navigation moves without
	// opening. Sending, the pane title, optimistic append and live updates
	// all key off this, not the cursor, so moving the selection while a
	// conversation is open never retargets the open panel.
	openChannelID string

	// serverURL is the Mattermost base URL (config server_url). Used to
	// recognise a clicked link as an in-app permalink (/<team>/pl/<postID>)
	// so it opens the message inside the app instead of the browser. Empty
	// when unconfigured, which disables that interception. See permalink.go.
	serverURL string

	// drafts holds the unsent composer text per channel, keyed by channelID
	// (channel drafts only — in-progress edits aren't tracked here; thread
	// replies live in threadDrafts). It mirrors the server's per-channel
	// drafts: it's seeded from the drafts API at startup (loadDrafts), restored
	// into the composer when a channel is opened and re-captured from it when
	// one is left (see swapChannelDraft), autosaved while typing
	// (scheduleDraftSave), and cleared on send. An empty/whitespace-only draft
	// is dropped rather than stored, so the map only ever holds channels with
	// real pending text.
	drafts map[string]string
	// threadDrafts holds the unsent reply text per thread, keyed by the thread
	// root post id. It's the thread-reply analogue of drafts: a thread has its
	// own draft, separate from its channel's, so opening a thread swaps the
	// channel draft out of the composer and this thread's draft in (see
	// swapToThreadDraft / closeThread). It mirrors the server's per-thread
	// drafts (a Draft with RootId set) the same way drafts mirrors channel ones.
	threadDrafts map[string]string
	// draftSaveSeq sequences the debounced draft autosave so a stale tick
	// (superseded by a newer keystroke) is ignored. It's shared by channel and
	// thread drafts — one composer, one pending autosave. See scheduleDraftSave.
	draftSaveSeq int

	// markReadDelay is how long the open channel must stay open before it's
	// marked read (server + badges). Snapshotted from config at New(); 0 means
	// mark read immediately on open (the original behaviour).
	markReadDelay time.Duration
	// termFocused is the terminal's focus, from its focus/blur reports (DECSET
	// 1004, requested via tea.View.ReportFocus). termFocusKnown records that the
	// terminal actually sends them: until the first report we know nothing, and
	// both the mark-read gate and the control socket fall back accordingly. See
	// focus.go.
	termFocused    bool
	termFocusKnown bool
	// groupWindow is the span within which a message from the same author as
	// the one above it renders without its own name/time header (a continuation
	// line). Snapshotted from config at New(); 0 disables grouping so every
	// message keeps its header. See groupWithPrev.
	groupWindow time.Duration

	// collapseRows is the body-height threshold (in soft-wrapped visual rows)
	// above which a message folds to a preview in the transcript; collapseShow
	// is how many leading rows that preview keeps (config collapse_preview_lines,
	// defaulting to two-thirds of collapseRows, clamped to 1…collapseRows).
	// Snapshotted from config at New(); collapseRows == 0 disables collapsing
	// entirely. collapseKeyHint is the expand/collapse key's label, baked into
	// the fold footer so it reflects the live keymap. See collapseBody and
	// expandedPosts.
	collapseRows    int
	collapseShow    int
	collapseKeyHint string
	// showDateSeparators mirrors config.DateSeparators: when true (the default)
	// renderMessages draws a subtle date rule above the first message of each
	// local calendar day. See dateDivider and crossesLocalDay.
	showDateSeparators bool
	// expandedPosts records the posts the user has explicitly expanded (keyed by
	// post id); a post not in the set folds whenever its body exceeds
	// collapseRows. Tracking expansions rather than collapses means a new long
	// message folds by default without any bookkeeping. nil until the first
	// toggle. See collapseBody and toggleCollapse.
	expandedPosts map[string]bool
	// thumbsCollapsed records the posts whose inline thumbnails the user has hidden
	// (keyed by post id) — the mirror image of expandedPosts, because the defaults
	// are mirrored: a long body folds until you expand it, a thumbnail shows until
	// you collapse it. Both are driven by the same key (see toggleCollapse), and a
	// collapsed post's thumbnails are not merely undrawn but unhooked from every
	// cost they carry: not fetched, not animated, not held in terminal memory (see
	// thumbKeysInRows and releaseThumbs). nil until the first toggle.
	thumbsCollapsed map[string]bool
	// viewGen is bumped on every channel open. A scheduled mark-read tick
	// captures the generation it was queued under and only fires if it still
	// matches — so switching (or refocusing) before the dwell elapses drops the
	// stale tick, and reopening the same channel starts a fresh full dwell.
	viewGen int
	// viewSettled is true once the open channel's dwell has elapsed and it has
	// been marked read. While false, live posts arriving in the channel do not
	// mark it read early — the pending dwell tick covers them.
	viewSettled bool
	// markUnreadHold is the channel the user marked unread by hand, held so the
	// dwell (and the next live post, and a refocus) can't immediately mark it
	// read again while it's still open. Cleared on the next channel enter. See
	// markunread.go.
	markUnreadHold string

	// unreadBoundary is the LastViewedAt timestamp captured when the open
	// channel was entered with unread messages (0 when opened already-read).
	// It seeds the "new messages" divider but is not itself what renderMessages
	// draws against — see unreadDividerID.
	unreadBoundary int64
	// unreadDividerID is the post the "new messages" divider sits above,
	// resolved once from the posts loaded for the freshly-opened channel and
	// then frozen ("" = no divider). Anchoring to a fixed post — rather than
	// re-comparing CreateAt against the boundary each render — keeps the
	// divider from latching onto a message sent or received while the channel
	// is open, which the live boundary comparison did whenever the boundary
	// had drifted past every loaded post. unreadDividerResolved guards the
	// one-time resolution. See resolveUnreadDivider.
	unreadDividerID       string
	unreadDividerResolved bool

	posts   []*model.Post
	postIdx int // index of the selected post in m.posts

	// anchorMsgSelTop is a one-shot flag: when true, the next
	// renderMessages call positions the selected post at the *top* of
	// the viewport instead of the usual "ensure visible" behaviour
	// (which would otherwise drop it at the bottom). Used after
	// prepending older cached posts so the new selection appears
	// where the previous top of content used to be, keeping the view
	// stable from the user's perspective. Cleared on each render.
	anchorMsgSelTop bool

	// anchorMsgSelBottom is the mirror of anchorMsgSelTop: the next
	// renderMessages call pins the selected post to the *bottom* of the
	// viewport. Used by the paths that page in / append newer posts and by
	// End/G, where the viewport offset would otherwise be stale after a
	// trimPostWindowHead drop shifted the content up. Cleared on each render.
	anchorMsgSelBottom bool

	// anchorMsgSelContext is the feed-open anchor: the next renderMessages
	// places the selected post (the first unread) unreadContextPosts below
	// the pane's top edge, so the messages above it show where the reader
	// left off and every unread message that fits is on screen. See
	// contextAnchorOffset. Cleared on each render.
	anchorMsgSelContext bool

	// msgsFollowTail is a one-shot flag set by the live new-post path when the
	// transcript's bottom was on screen as the post arrived: the next
	// renderMessages keeps the bottom on screen so the new message shows without
	// a scroll, wherever the selection sits (it only defends the selection's
	// own top row) and even under a wheel offset parked at the bottom. A
	// reader who had scrolled up is left alone. Cleared on each render.
	msgsFollowTail bool

	// keepMsgOffset is a one-shot flag: when set, the next renderMessages
	// keeps pendingMsgOffset as the viewport offset instead of re-deriving it
	// from the selection. Set by intra-message scrolling — when the selected
	// post is taller than the pane, ↑/↓/PageUp/PageDown scroll *within* it
	// rather than moving the selection. pendingMsgOffset is an absolute
	// visual-row offset; it stays valid because the selection doesn't move
	// during an intra-scroll, so the posts above it keep identical heights and
	// the post's start row is unchanged between renders. Cleared on each render.
	keepMsgOffset    bool
	pendingMsgOffset int

	// msgScrollFree / threadScrollFree are sticky flags set while the mouse
	// wheel free-scrolls the feed / open thread, decoupled from the selection.
	// While set, renderMessages / renderThread keep msgFreeOffset /
	// threadFreeOffset (clamped to content) instead of anchoring to the
	// selection, so a background re-render (e.g. a new message arriving) doesn't
	// yank the view back mid-scroll. The next keypress re-syncs the selection to
	// the post on screen and clears the flag (see handleKey). Unlike
	// keepMsgOffset these are NOT cleared per render.
	msgScrollFree    bool
	msgFreeOffset    int
	threadScrollFree bool
	threadFreeOffset int

	// chanFree is the sidebar's wheel free-scroll: while it holds the current
	// team + cursor, chanOff is kept as the wheel left it instead of sliding to
	// keep the cursor row on screen. Moving the cursor or switching team ends it.
	chanFree chanFreeScroll

	// loadingOlder / loadingNewer are set while a wheel-triggered server fetch
	// for older / newer history is in flight and cleared when it returns (see
	// olderPostsMsg / newerPostsMsg / errMsg). They stop a fast wheel flick that
	// stays pegged at an edge from stacking one PostsBefore/PostsAfter request
	// per momentum frame; the instant cache prepend/append is naturally rate-
	// limited (it pushes the offset off the edge), so only the network fetch
	// needs the guard.
	loadingOlder bool
	loadingNewer bool

	// Wheel events are coalesced onto a frame tick. A MacBook trackpad emits a
	// momentum flood of MouseWheelMsg (easily 60-120/sec, continuing after the
	// fingers lift); moving + re-rendering the viewport per event lets bubbletea's
	// msg queue back up, and the buffer then drains *after* the gesture ends — the
	// "keeps scrolling at constant speed" feel. Instead handleMouseWheel only
	// accumulates wheelPending lines for wheelTarget (O(1), so the queue never
	// backs up) and arms a single wheelFlushMsg; the flush applies the summed
	// delta once per frame. wheelTicking guards against arming more than one tick.
	wheelPending int
	wheelTarget  wheelTarget
	wheelTicking bool

	// channel filter
	filter      textinput.Model
	filterMode  bool
	filterValue string // committed/live filter applied to channel list
	// sidebarUnreadOnly narrows the current team's visible channel list to only
	// channels with unread activity. Toggled from the command palette.
	sidebarUnreadOnly bool

	// global channel switcher (ctrl+k). When switcherMode is true, the
	// switcher owns every keystroke and an overlay popup is rendered in
	// place of the main body. switcherCmdPending is non-nil while the
	// switcher is in "> command" arg-prompt mode, waiting for the user
	// to enter the captive argument for a previously-selected command.
	switcher           *textinput.Model
	switcherMode       bool
	switcherIdx        int
	switcherCmdPending *switcherCommand

	// switcherUsers holds the directory matches for the current switcher
	// query — people you have no DM channel with yet, so someone who just
	// joined the workspace is still reachable from ctrl+p. switcherUserSeq
	// is bumped on every query change so a late response is discarded.
	switcherUsers   []*model.User
	switcherUserSeq int

	// indexer is the background channel-backfill state machine. Only one
	// run is active at a time; subsequent triggers surface a hint.
	indexer indexerState

	// embedder is the background semantic-index loop: it embeds not-yet-
	// embedded cached messages (and new arrivals) into post_vectors while the
	// app runs. Optional — disabled when there's no store/embeddings config or
	// auto_index is off — and self-healing when the embeddings server is down.
	embedder embedderState

	// typing drives the "Typing animation" > command: a fake key-by-key
	// reveal of a message implemented as a stream of EditPost calls.
	typing typingAnim

	// gorillas is the open Gorillas game, if any. See gorillas.go.
	gorillas gorillasState

	// kurve is the open "Achtung, die Kurve" game, if any. See kurve.go.
	kurve kurveState

	// stl is the open 3D viewer for an .stl attachment, if any. See stlview.go.
	stl stlState

	// typingIndicator drives the animated three-dot cue on the composer
	// separator when someone else is typing in the open channel. Unlike
	// `typing` above, it's fed by inbound `typing` WebSocket events, not a
	// local command. See typingindicator.go.
	typingIndicator typingIndicator

	// nextTypingSend is the earliest moment we may announce our own typing
	// to the server again. Composer edits push a `user_typing` request up
	// the socket, throttled to one per typingSendInterval. See typingsend.go.
	nextTypingSend time.Time

	// Persisted per-channel usage counters (loaded from
	// ~/.config/matterbox/channel_stats.json). Used as a sort signal in
	// the switcher so frequently-opened channels float to the top.
	openStats map[string]channelStat

	// Persisted popularity counters for the autocomplete pickers (loaded
	// from ~/.config/matterbox/picker_stats.json). emojiUsage counts how
	// often each emoji shortcode was accepted (`:` picker + reaction
	// picker); mentionUsage counts how often each username was accepted
	// from the `@` picker. Both are sort signals so the candidates you pick
	// most float to the top within a match-quality tier. See pickerstats.go.
	emojiUsage   map[string]int
	mentionUsage map[string]int
	kaomojiUsage map[string]int

	// store is the local SQLite database that caches messages and powers
	// future local search. Best-effort: if Open fails, it stays nil and
	// the app falls back to the original fresh-fetch behaviour. Every
	// access in this package is guarded by `if m.store != nil`.
	store *store.Store

	// lastActiveTeamID / lastActiveChannelID are the last team and
	// channel recorded when the user explicitly opened a channel.
	// Persisted to channel_stats.json and restored on startup.
	lastActiveTeamID    string
	lastActiveChannelID string

	// lastChannelByTeam maps a persistent team bucket (real team or the
	// synthetic DMs bucket) to the last channel opened there, so switching
	// to a team reopens that channel instead of the first one. Persisted to
	// channel_stats.json alongside lastActive; synthetic tabs are excluded.
	lastChannelByTeam map[string]string

	// templates are the composer snippets from templates.json (loaded on
	// first use, see templates.go); templatePicker is their sheet.
	templates      map[string]string
	templatePicker templatePickerState

	focus focus
	// msgsClaim / threadClaim are the key-ownership state each pane's content
	// was last rendered against, so syncSelBarFocus can spot a pane still
	// advertising keys it no longer has. See keyClaim / paneClaim.
	msgsClaim   keyClaim
	threadClaim keyClaim
	width       int
	height      int
	// cellPxW/cellPxH are the terminal's character-cell size in pixels, learned
	// from a startup XTWINOPS query (see requestCellSize / the uv.CellSizeEvent
	// handler). Zero until the terminal answers (or if it never does). The
	// image-preview modal uses them to size a placement to the image's native
	// pixels and avoid upscaling a small image to fill the box (see sizePreview).
	cellPxW, cellPxH int
	msgsView         viewport.Model

	input editor.Model
	// lastInputHeight is the input height the messages pane was last
	// reflowed for. syncInputHeight compares against it to reflow only
	// when the textarea's DynamicHeight actually changed.
	lastInputHeight int
	// history backs composer undo/redo (ctrl+z / ctrl+y). It's keyed by
	// composerContextKey so undo never crosses into another channel's draft.
	history composerHistory

	loading bool
	status  string

	// splash is the startup progress screen shown until the first transcript
	// is ready; see splash.go. Inactive (the zero value) at every other time.
	splash splashState

	// updateCheck is config update_check.enabled, snapshotted at New(). On
	// unless the config turns it off.
	updateCheck bool
	// updateFound is the newer release the startup check turned up, held until
	// there is a free moment to mention it; updateNoticed marks it mentioned,
	// so it is said once per session and not again. See updatecheck.go.
	updateFound   *update.Release
	updateNoticed bool

	// toast is the overlay notice in the body's top-right corner — the update
	// notice's surface, kept off the footer's status slot because that slot is a
	// mode line that takes itself back. See toast.go.
	toast toastState

	ws      *model.WebSocketClient
	wsRetry int
	// membershipResyncQueued guards the debounce in scheduleMembershipResync:
	// one pending refetch covers however many membership events arrive in its
	// window (being added to a team lands several at once).
	membershipResyncQueued bool

	unread   map[string]int
	mentions map[string]int

	mention mentionState
	emoji   emojiState
	slash   slashState
	lang    langState

	// cmdShimmer drives the animated orange gradient drawn over a recognised
	// "/command" at the start of the composer (see updateCommandHighlight).
	cmdShimmer cmdShimmerState

	// serverCmds caches each team's autocomplete-enabled slash commands
	// (built-in + plugin), keyed by team id, for the composer's "/" popup.
	// serverCmdsReq guards the fetch so each team is loaded at most once.
	serverCmds    map[string][]serverCommand
	serverCmdsReq map[string]bool

	// Pending file attachments composed for the next outgoing post. Each
	// chip carries its own spinner and upload context so uploads run
	// concurrently and can be cancelled individually (e.g. when removed
	// mid-upload). attachmentIdx is the cursor when focus == focusAttachments.
	attachments   []pendingAttachment
	attachmentIdx int
	uploadCancel  map[string]context.CancelFunc
	// attachBarFocused is whether the last layout was done for a focused strip
	// (which draws an extra hint row); see syncAttachBarFocus.
	attachBarFocused bool

	// Thread sidebar state. threadOpen toggles the panel; the rest
	// describes which thread is being shown and the loaded posts.
	threadOpen      bool
	threadRootID    string
	threadChannelID string
	threadPosts     []*model.Post
	threadIdx       int
	threadLoading   bool
	threadView      viewport.Model
	// threadFollowing is whether the reader follows the open thread, valid
	// once threadFollowKnown (see threadfollow.go).
	threadFollowing   bool
	threadFollowKnown bool

	// threadSelectID is the reply the thread pane should land on once its posts
	// arrive — set when a thread is opened *on* a reply, so the cursor ends up on
	// the message the user acted on rather than on the newest one. Cleared as
	// soon as it is honoured.
	threadSelectID string

	// replyParentID is the message inside the open thread that the composer is
	// answering — the nested-reply target (see nestedreply.go). "" means the
	// reply answers the thread as a whole, which is all a plain Mattermost
	// reply can say. It is composer state, not post state: set by the reply
	// key, shown above the input, consumed on send, and dropped whenever the
	// composer's target changes (thread switch, close, edit).
	replyParentID string

	// Reference side panel (open-reference key `v` on a message naming a Jira
	// issue or linking a change request on a configured forge). refOpen toggles
	// the panel; it's mutually exclusive with the thread panel — opening one
	// closes the other (the right slot hosts one detail pane). refs are the
	// references found on the source post (←/→ cycle them, across providers in
	// appearance order); refIdx is the one shown. refGen drops a stale async
	// fetch the user already cycled/closed past. See ref.go; forge rendering
	// lives in forge.go.
	refOpen         bool
	refChannelID    string // channel of the post the refs came from (panelmemo.go)
	refView         viewport.Model
	refs            []reference
	refIdx          int
	refLoading      bool
	refErr          error
	refGen          int
	refJobsExpanded bool        // forge CI job list expanded past the per-group cap
	jiraIssue       *jira.Issue // loaded data when the current ref is a Jira issue
	jiraClient      *jira.Client
	jiraProjects    []string
	// forges are the configured code forges (GitLab, GitHub, …), in config order.
	// A reference remembers its forge by index. Disabled providers are skipped.
	// refChange is the loaded change request when the current ref is a forge one.
	refChange *forge.Change
	// panelHint is the key hint a side panel wrote into the status slot when it
	// opened, remembered so closing the panel can take it away again — but only
	// while nothing else has written there since. See setPanelHint.
	panelHint string
	// refThreads is the change request's conversation — the inline notes and the
	// ones on it as a whole — listed under the description. Best-effort, and
	// only for a forge that can serve them (see forge.Reviewer).
	refThreads            []forge.Thread
	forges                []forge.Provider
	changeStatus          *changeStatusManager // inline badge state; nil only in bare test models
	changeFetchGen        int                  // bumped on navigation to debounce scroll fetches
	changeFetchSettledGen int                  // set by settle tick; fetches fire when gen == settledGen

	// Jira field editors, opened with s/p/a/P while the panel shows a Jira
	// issue. jiraPicker is the modal list picker for Status / Priority /
	// Assignee; the points editor is a separate numeric text input. Both are
	// modal — they own every keystroke while open (see jira_edit.go).
	jiraPicker       jiraPickerState
	jiraPointsActive bool
	jiraPointsKey    string
	jiraPointsInput  textinput.Model

	// jiraComment* is the modal composer for adding a comment (c) or replying to
	// one (R). jiraCommentMention, when set, makes the post a reply that
	// @mentions the quoted comment's author; jiraCommentReplyTo is that author's
	// name for the modal's "replying to" line. See jira_comment.go.
	jiraCommentActive  bool
	jiraCommentKey     string
	jiraCommentInput   editor.Model
	jiraCommentMention *jira.Mention
	jiraCommentReplyTo string

	// Forge action confirm, opened with A (approve) / M (merge) while the panel
	// shows a change request. Modal — owns every keystroke while open (forge.go).
	refConfirm refConfirmState
	// diff is the full-screen diff review view, opened with the diff key while
	// the panel shows a merge/pull request on a forge that can serve one. nil is
	// closed; a pointer because the parsed, highlighted diff is far too big to
	// copy on every event (see diffview.go).
	diff *diffState
	// linkConfirm warns before opening a clicked link whose scheme isn't http(s)
	// — handing a file:/mailto:/custom-scheme target to the OS launcher can do
	// more than open a browser tab. Modal (linkclick.go).
	linkConfirm linkConfirmState

	// Channel-info side panel (open with the channel-info key on a channel/DM
	// tab). Like the reference panel it hosts the single right slot, so opening
	// it closes the thread sidebar / reference panel and vice-versa. It shows the
	// open channel's purpose, header, member list, pinned messages, mute state
	// and id. infoChannelID is the channel it describes (always the open channel
	// at open time). members/pinned are fetched async; the *Loading/*Err flags
	// track each fetch. infoTargets is the ordered list of focusable items — the
	// links in the purpose/header and each pinned message — that ↑/↓ cycle and
	// enter/o activate (open a link, or jump to a pinned message); infoIdx is the
	// selected one (-1 = none). infoTargetRows[i] is target i's first content
	// line, for scroll-into-view and click resolution. See info.go.
	infoOpen      bool
	infoChannelID string
	// channelPanels remembers the right-slot panel each channel had open when
	// the user left it, reopened on return. See panelmemo.go.
	channelPanels     map[string]panelMemo
	panelOrder        []string // parked channels, least recent first
	infoView          viewport.Model
	infoContentVer    uint64
	infoMembers       []*model.User
	infoMembersLoaded bool
	infoMembersErr    error
	infoPinned        []*model.Post
	infoPinnedLoaded  bool
	infoPinnedErr     error
	infoTargets       []infoTarget
	infoIdx           int
	infoHoverIdx      int // member target the pointer is over (-1 = none)
	infoScrollFree    bool
	infoFreeOffset    int

	// infoMode selects which content the panel's viewport shows: the channel
	// facts, or the "All media" drill-down listing every cached attachment.
	// infoMainIdx parks the main view's selection while media is showing, so
	// esc lands back on the row the user left from.
	infoMode           infoMode
	infoMainIdx        int
	infoMedia          []*model.FileInfo
	infoMediaLoaded    bool
	infoMediaTruncated bool
	infoMediaErr       error

	// Profile mode (infoModeProfile): the user the panel describes, fetched
	// fresh when the "> View profile" palette entry raises it. See userprofile.go.
	infoProfileUserID string
	infoProfile       *model.User
	infoProfileLoaded bool
	infoProfileErr    error

	// editingPostID is non-empty while the user is editing an existing
	// post: the textarea is preloaded with that post's message and Send
	// patches it on the server instead of creating a new post. Cleared
	// after a successful patch, on esc, or when the post is deleted out
	// from under the editor. The post may live in either m.posts or
	// m.threadPosts; both panes are searched on send.
	editingPostID string

	// Delete-confirmation modal. While deleteConfirmPostID is non-empty
	// the modal owns every keystroke (y/enter confirms, n/esc cancels)
	// and renders over the body via lipgloss.Place. The summary text is
	// cached so we don't have to walk m.posts again on every render.
	deleteConfirmPostID string
	deleteConfirmText   string

	// Edit-history popup. historyMode owns every keystroke and renders
	// the popup as an overlay. historyPost is the current version (kept
	// to label the final entry); historyRevisions are the prior
	// versions, oldest first.
	historyMode      bool
	historyPost      *model.Post
	historyRevisions []*model.Post
	historyView      *viewport.Model

	// Keyboard cheatsheet popup (switcher "> Keys"). A scrollable viewport
	// listing every action grouped by context, showing the user's effective
	// bindings. While keysSheetMode is true the popup owns every keystroke
	// (esc/q close, arrows/pgup-pgdn scroll). See cheatsheet.go.
	keysSheetMode bool
	keysSheetView *viewport.Model
	// helpSheet reuses the cheatsheet popup to list the "/" slash commands
	// instead of key bindings (raised by /help). Only meaningful while
	// keysSheetMode is true. See openHelpSheet in cheatsheet.go.
	helpSheet bool

	// Key inspector popup (switcher "> Debug: key inspector"). While
	// keyDebugMode is true the popup owns every keystroke, decoding each into
	// a line in keyDebugLog (keystroke / String / modifier bits / code / text)
	// instead of acting on it, so the user can see exactly what the terminal
	// sends for e.g. option+arrow. esc closes it. See keydebug.go.
	keyDebugMode bool
	keyDebugLog  []string

	// textPopup is the read-only scrollable text sheet (message stats).
	textPopup textPopupState

	// Search tab state: live FTS5 search over the persisted message
	// corpus. Activated by F (all channels) or / (scoped to the current
	// channel), or by selecting the synthetic "Search" tab. See
	// internal/ui/search.go for the implementation.
	search searchState

	// combined holds the combined channels from config, whose synthetic rows
	// sit pinned at the top of the DM bucket (see combined.go).
	combined []*combinedChannel

	// hideRules are the compiled hide_messages entries; hideRevealID is the one
	// post shown regardless, because a jump targeted it (see hidemessages.go).
	hideRules    []hideRule
	hideRevealID string

	// localTeams are the local team tabs from config (see localteam.go).
	// teamTabs is the team part of the tab strip once any exist: m.teams plus
	// the local teams, sorted together by team_order. localHome maps a channel
	// a hiding local team took to that team's id; homeVisible holds the
	// buckets that lost channels to one, without them; channelAlias is the
	// local name a local team gives a channel. All rebuilt by
	// rebuildLocalTeams.
	localTeams   []*localTeam
	teamTabs     []*model.Team
	localHome    map[string]string
	homeVisible  map[string][]*model.Channel
	channelAlias map[string]string
	// groupNames are the user's own names for group DMs (see groupnames.go).
	groupNames map[string]string

	// Feed tab state: the combined unread feed (one bubble per unread
	// channel, across every team + DMs). Activated by U or by selecting
	// the synthetic "Feed" tab. See internal/ui/feed.go.
	feed feedState

	// showSQL snapshots config.SQLTab: when false (the default) the synthetic
	// "SQL" tab is omitted from the tab strip entirely (tabAt / maxTeamIdx skip
	// it). Set sql_tab: true in config.yaml to surface it.
	showSQL bool

	// ltClient is the LanguageTool grammar/spell checker for the composer, or
	// nil when language_tool.enabled is false. grammar holds the live findings
	// and popup state. See internal/ui/grammar.go.
	ltClient *languagetool.Client
	grammar  grammarState

	// SQL tab state: a read-only SQL editor over the local message cache,
	// with results rendered as chat messages. Reached by selecting the
	// synthetic "SQL" tab (only present when showSQL). See internal/ui/sqltab.go.
	sql sqlState

	// pendingJumpPostID, when non-empty, is the post id renderMessages
	// should center on after the next postsLoadedMsg lands — used by the
	// search-result → channel jump flow.
	pendingJumpPostID string
	// pendingJumpContext asks the pending jump to land with
	// anchorMsgSelContext rather than the default keep-visible rules. Set by
	// the feed, whose target is the first unread message: the block below it
	// is what the user came to read. Consumed with pendingJumpPostID.
	pendingJumpContext bool

	// pollDialog owns the modal-input flow used to fill in matterpoll's
	// "Add Option" interactive dialog (and any other plugin-emitted
	// dialog). The modal is opened by an `open_dialog` WS event that
	// arrives after the user fires the corresponding action button.
	pollDialog pollDialogState

	// createChan owns the "Create channel" form modal (> palette). Nil when
	// closed — it's boxed because its textinputs are fat and no unconditional
	// layout/render pass touches it.
	createChan *createChannelState

	// The rest of the channel modals, all raised from the > palette and all
	// boxed for the same reason as createChan: chanEdit is the rename /
	// purpose / header form (editchannel.go), chanConfirm the y/n confirm
	// behind archiving, leaving and public↔private (channelactions.go), and
	// joinChan the browse-and-join catalogue (joinchannel.go).
	chanEdit    *channelEditState
	chanConfirm *channelConfirmState
	joinChan    *joinChannelState

	// reactionEmojis is the picker list configured at startup from
	// ~/.config/matterbox/config.yaml. Snapshot at New() time — the file
	// isn't watched, so editing it requires a restart.
	reactionEmojis []string
	// kaomojiOptions are the user's extra entries for the /kaomoji picker
	// (kaomoji_options in config.yaml), appended after the built-in set.
	kaomojiOptions []string
	// kaomojiPicker is the /kaomoji sheet.
	kaomojiPicker kaomojiPickerState

	// savedPostIDs is the user's saved messages (Mattermost "flagged_post"
	// preferences), loaded once the user is known and kept current from the
	// preferences websocket events. savedPosts is their browser sheet.
	savedPostIDs map[string]bool
	savedPosts   savedPostsState

	// Summary command (ctrl+k → "> Summarize"). The endpoint/model/prompt
	// are snapshotted from config.yaml at New() time; summary holds the live
	// modal state (duration picker, in-flight request, result popup).
	summaryEndpoint string
	summaryAPIKey   string
	summaryModel    string
	summaryPrompt   string
	summary         summaryState

	// Agentic search on the Search tab (a query ending in "?"). Reuses the
	// summary endpoint+model; aiSearchPrompt frames the agent, aiSearchMaxSteps
	// bounds its tool-call rounds, and aiSearchTimeout bounds the whole run.
	// aiSearch holds the live run state (trace, in-flight request, final answer).
	aiSearchPrompt   string
	aiSearchMaxSteps int
	aiSearchTimeout  time.Duration
	aiSearch         aiSearchState

	// aiPeople is the resolved people directory (username + real name) the
	// agent matches a person's name against, cached across runs because it
	// costs a batched user fetch to build. m.userNames can't serve: it only
	// holds who the UI happened to render, and carries no real names — so
	// "did Stijn Bernards…" would resolve to nobody. Rebuilt when older than
	// aiPeopleTTL.
	aiPeople   map[string]aisearch.Person
	aiPeopleAt time.Time

	// Semantic-search indexing. embedClient talks to the embeddings server;
	// embedModel/embedDim identify the model (and Matryoshka truncation) the
	// vectors are written under; embedBatch is the per-request post count. All
	// snapshotted from config at New() time. The embedder loop (embedindex.go)
	// builds a semindex.Indexer from these per batch; step-4 search reuses
	// embedClient to embed the query.
	embedClient *embed.Client
	embedModel  string
	embedDim    int
	embedBatch  int

	// Reaction-picker modal. While reactionPickerPostID is non-empty the
	// modal owns every keystroke (↑/↓+↵ navigate/fire, esc cancels; digit
	// accelerators and typing-to-search via reactionSearch below).
	// reactionPickerIdx is the cursor position within the currently-shown
	// list (reactionPickerNames).
	reactionPickerPostID string
	reactionPickerIdx    int
	// reactionSearch is the free-text box at the foot of the picker. While its
	// value is empty the picker shows the configured reactionEmojis with digit
	// accelerators (the quick path); once the user types it filters the full
	// unicode + custom emoji set via emojiMatches — the same matcher the
	// `:`-autocomplete uses — so any emoji can be sent as a reaction.
	reactionSearch *textinput.Model

	// Open-target picker modal. When a post has more than one openable
	// target (attachments + links), `o` raises this list instead of
	// guessing. While openPickerItems is non-empty the modal owns every
	// keystroke (digit opens + fires, ↑/↓+↵ navigate, esc cancels);
	// openPickerIdx is the cursor within openPickerItems.
	openPickerItems []openable
	openPickerIdx   int

	// Code-block picker modal. When a post has more than one fenced ``` block,
	// the copy-code key raises this list instead of guessing which to copy.
	// While codePickerBlocks is non-empty the modal owns every keystroke (digit
	// copies + fires, ↑/↓+↵ navigate, esc cancels); codePickerIdx is the cursor
	// within codePickerBlocks.
	codePickerBlocks []codeBlock
	codePickerIdx    int

	// Image-preview modal (space on a message with an image attachment). While
	// preview.active the modal owns every keystroke (space/esc/q close, ←/→
	// cycle images) and renders the image inline via Kitty graphics. previewGen
	// is a monotonic token that lets a stale async decode / resize be dropped
	// after the user cycled or closed. See preview.go.
	preview    previewState
	previewGen int
	// animatePreview snapshots animations.image_preview: when false, a GIF in
	// the preview modal shows its first frame only. See preview.go.
	animatePreview bool
	// animateInline snapshots animations.inline_images: when false, a GIF drawn
	// as an inline thumbnail shows its first frame only. See inlineimg.go.
	animateInline bool
	// nativeAnim snapshots animations.native_animation (experimental, off by
	// default): true routes every animated surface — custom emoji, inline
	// thumbnails, and the image-preview modal — through the Kitty graphics
	// protocol's native animation frames (a=f/a=a) instead of client-side
	// re-transmission on a timer. Once transmitted, the terminal itself times
	// and loops the frames, so nothing needs a running Cmd for that image again
	// until it's freed. In a `video`-tagged build it also gates short-clip video
	// (see videoDecodeEnabled / decodeVideoFrames). See kittyanim.go.
	nativeAnim bool

	// giphyAPIKey / giphyRendition configure pasted-Giphy-link expansion. The
	// key (empty = offline-only) enables the background title upgrade; the
	// rendition picks which GIF size is posted. See giphy.go.
	giphyAPIKey    string
	giphyRendition string

	// downloadDir is the resolved (tilde-expanded) directory the
	// download-attachment key saves files into. See download.go.
	downloadDir string

	keys keyMap
	// vimNav controls when the ctrl+vim sidebar-nav keys fire (see keys.go).
	// Zero value (vimNavGlobal) is today's behaviour, so test Models that
	// don't set it keep navigating with ctrl+h/j/k/l from any focus.
	vimNav vimNavMode
	help   help.Model

	// emojiImg renders custom (server) emoji as inline Kitty-graphics images
	// (see emojiimg.go). A pointer so the value-copied Model shares one
	// manager; nil-safe everywhere (off when nil or when the startup probe
	// finds no support). customEmojiNames is the server's full custom-emoji
	// shortcode list, fetched once after channels load to seed the :-picker
	// (images stay lazy).
	emojiImg         *emojiImages
	customEmojiNames []string

	// inlineImg renders image attachments as inline thumbnails in the transcript
	// (image_thumbnails: auto — see inlineimg.go). A pointer for the same reason
	// as emojiImg, and nil-safe throughout. It reuses emojiImg's terminal probe
	// rather than running its own: the placeholder encoding is identical.
	inlineImg *inlineImages

	// filePrev previews the attachments that are text rather than pixels — the
	// head of a log/diff/JSON/source file, or a CSV as a box table (file_previews:
	// auto — see filepreview.go). A pointer for the same reason as inlineImg, and
	// nil-safe throughout. It needs no terminal probe at all: the blocks it draws
	// are ordinary text lines.
	filePrev *filePreviews

	// effectPopup is the composer's "\" effect picker (see effectpopup.go) — how
	// anyone finds out \shimmer{...} exists.
	effectPopup effectPopupState

	// effectsAnim drives the animated text effects (\shimmer{...} and friends)
	// carried invisibly in post bodies: the frame loop's guard, its phase, and
	// the viewport gate that stops it whenever no post with effects is on
	// screen. See effectsanim.go.
	effectsAnim effectsAnimState

	// imgAnimating guards the single GIF animation loop, shared by custom emoji
	// and inline image thumbnails: it's set when the first animated image of
	// either kind becomes ready and the tick is armed, and cleared when the loop
	// finds nothing left to animate. Prevents a second batch from starting a
	// parallel (rate-doubling) loop. See advanceImageAnim in emojiimg.go.
	imgAnimating bool

	// postLineCache memoizes renderPostLines / renderThreadPostLines
	// output keyed by post id, with a fingerprint over the inputs (see
	// postcache.go). Bounded at postLineCacheCap; cleared on width
	// change. Polls are intentionally not cached — their render depends
	// on the current selection.
	postLineCache map[string]postLineCacheEntry

	// postMarkdownCache memoizes the width-INDEPENDENT styled body that
	// renderMarkdown produces (the regex/emoji-heavy ~80% of a post's render
	// cost), keyed by post id. Unlike postLineCache it is NOT dropped on a
	// width change, so a resize re-wraps the cached body instead of re-styling
	// it. See postcache.go.
	postMarkdownCache map[string]postMarkdownCacheEntry

	// resizeGen counts WindowSizeMsgs so the deferred content re-render fires
	// only for the last size of a resize drag (see resizeSettleMsg). Each
	// frame bumps it and schedules a settle tick carrying the current value;
	// the handler runs the (expensive) re-render only when the tick's gen
	// still matches, coalescing a drag's event storm into one re-render.
	resizeGen int

	// msgsContentVer / threadContentVer are bumped whenever renderMessages /
	// renderThread rebuilds the corresponding viewport's content. The scroll
	// geometry cache (vcache) keys on them so a per-keystroke render that
	// didn't touch the message list — typing in the composer — reuses the
	// previously measured total-rows / scroll-percent instead of re-walking
	// every wrapped line. See scrollcache.go.
	msgsContentVer   uint64
	threadContentVer uint64
	refContentVer    uint64

	// msgsTailBehind reports that the loaded window's newest post is older than
	// the newest message cached for its channel — i.e. the transcript continues
	// below what renderMessages laid out. A window opened around a permalink or
	// search hit reaches only ~30 posts past its target, so "the viewport is at
	// the bottom of its content" does not mean "the user is at the bottom of the
	// channel"; the jump-to-bottom pill needs both facts (see msgsMoreBelow).
	//
	// tailBehindChan/Post memoize it against the tail post it was computed for:
	// the tail changes exactly when new content lands, so a scroll or a selection
	// move re-renders without going back to the store.
	msgsTailBehind bool
	tailBehindChan string
	tailBehindPost string
	// sqlContentVer is bumped whenever renderSQLResults rebuilds the SQL result
	// viewport, so the wrap-index cache (linkAt / hover) keys off it like the
	// transcript panes do.
	sqlContentVer uint64

	// msgRowStarts / threadRowStarts hold the cumulative visual-row offset of
	// each post in the corresponding viewport's content (len = nposts+1, the
	// last entry is the total). Captured by renderMessages / renderThread so the
	// emoji-animation visibility check can map the live YOffset back to the
	// posts actually on screen without re-rendering. See
	// viewportVisibleAnimatedEmoji.
	msgRowStarts    []int
	threadRowStarts []int

	// msgsRenderTail / msgsRenderSel identify the transcript the previous
	// renderMessages laid out: the newest post in the loaded window and the
	// selected one. When both still match, this render is drawing the same
	// window for a reader who hasn't moved, so a height change is content
	// shifting under them (a reaction chip appearing, an edit landing, an emoji
	// image resolving) rather than a scroll they asked for — which is what lets
	// renderMessages keep a bottom-parked transcript parked. See
	// msgsStayAtBottom.
	msgsRenderTail string
	msgsRenderSel  string

	// vcache memoizes layout-heavy render output (scrollbar geometry + the
	// channels sidebar) that doesn't change on most keystrokes. Behind a
	// pointer so writes from the value-receiver View path persist across
	// renders; nil in tests that build Model literals directly.
	vcache *viewCache
}

func New(client *mm.Client, cfg *config.Config) Model {
	// Launching counts as being here: it seeds the idle clock behind the focus
	// fallback, so a TUI on a terminal that never reports focus doesn't start
	// out looking abandoned (see focus.go).
	lastInputNanos.Store(time.Now().UnixNano())

	ti := textinput.New()
	ti.Prompt = "f "
	ti.Placeholder = "filter…"
	ti.CharLimit = 64
	ti.SetWidth(channelsWidth - 4)

	sw := textinput.New()
	sw.Prompt = "> "
	sw.Placeholder = "switch to channel or > for commands…"
	sw.CharLimit = 64
	sw.SetWidth(switcherWidth - 6)
	// Place the real terminal cursor instead of the drawn block (see switcherCursor).
	sw.SetVirtualCursor(false)

	rs := textinput.New()
	rs.Prompt = "search "
	rs.Placeholder = "any emoji…"
	rs.CharLimit = 64

	ta := editor.New()
	ta.Placeholder = "message…"
	ta.CharLimit = 4000
	// DynamicHeight grows the editor between MinHeight and MaxHeight rows as
	// content is added/removed (counting wrapped visual rows), so it owns its
	// own height — syncInputHeight only reflows the messages pane when that
	// height changes. It scrolls internally past MaxHeight.
	ta.DynamicHeight = true
	ta.MinHeight = 1
	ta.MaxHeight = maxInputHeight
	ta.MaxContentHeight = 10000
	ta.SetHeight(1)
	// Place the real terminal cursor in the composer (see composerCursor) so its
	// blink and colour follow the user's terminal rather than a static
	// reverse-video block.
	ta.NativeCursor = true
	ta.Styles.Placeholder = lipgloss.NewStyle().Foreground(dimColor)
	// Live-highlight inline markdown (bold/italic/strike/code) as the user types,
	// keeping the markers visible so they can see what each will change.
	ta.MarkdownHighlight = true
	// A newline inside a list item opens the next one ("- x" → "- ", "1. x" → "2. ").
	ta.ContinueLists = true
	// Keep a pipe table's columns padded to their widest cell as it is typed; a
	// newline opens the next row, tab steps from cell to cell.
	ta.ContinueTables = true
	// PromptFunc only renders "> " on the first visual row of the input
	// and pads continuation lines with two spaces so multi-line content
	// reads cleanly. The default prompt is updated when a thread is opened
	// (`m.input.SetPromptFunc(...)` in openThreadForPost).
	ta.SetPromptFunc(2, inputPromptFunc("> "))
	// Enter sends; alt+enter / shift+enter insert a newline. ctrl+j is
	// deliberately NOT bound here — it's the global "next channel" nav, and a
	// single key meaning "newline" or "switch channel" depending on focus is a
	// trap. v2's default kitty "disambiguate" flag makes shift+enter a distinct
	// keystroke on kitty-protocol-capable terminals.
	ta.KeyMap.InsertNewline = key.NewBinding(
		key.WithKeys("alt+enter", "shift+enter"),
		key.WithHelp("alt+↵/shift+↵", "newline"),
	)

	h := help.New()

	stats, la, lastByTeam := loadChannelStats()
	emojiUsage, mentionUsage, kaomojiUsage := loadPickerStats()

	var st *store.Store
	if p, err := store.DefaultPath(); err == nil {
		// Best-effort: silently degrade if the DB can't be opened. The
		// app stays functional without the cache.
		var opts []store.Option
		if cfg != nil && cfg.Search.RecencyHalfLifeDays > 0 {
			opts = append(opts, store.WithRecencyHalfLife(
				time.Duration(cfg.Search.RecencyHalfLifeDays*float64(24*time.Hour))))
		}
		var err error
		if st, err = store.Open(p, opts...); err != nil {
			// Silently degrading to no cache changes the whole product — no warm
			// open, no local search, no semantic index — and the user is never
			// told. Held until telemetry starts, if it does.
			telemetry.OperationFailed(telemetry.Failure{
				Where: "store.open",
				Class: telemetry.ClassifyError(err),
				Err:   err,
			})
		}
	}

	msgsView := viewport.New()
	msgsView.SoftWrap = true
	threadView := viewport.New()
	threadView.SoftWrap = true
	refView := viewport.New()
	refView.SoftWrap = true
	infoView := viewport.New()
	infoView.SoftWrap = true
	historyView := viewport.New()
	historyView.SoftWrap = true
	keysSheetView := viewport.New()
	keysSheetView.SoftWrap = true

	var reactions []string
	var teamOrder []string
	var summaryEndpoint, summaryAPIKey, summaryModel, summaryPrompt string
	var aiSearchPrompt string
	var aiSearchMaxSteps int
	var aiSearchTimeout time.Duration
	var embedClient *embed.Client
	var embedModel string
	var embedDim int
	embedAuto := false
	markReadDelay := defaultMarkReadDelay
	groupWindow := defaultGroupWindow
	collapseRows := defaultCollapseRows
	var collapseShowCfg *int
	showCustomStatus := true
	showDateSeparators := true
	showSQL := false
	feedShowMuted := false
	var combinedCfg []*combinedChannel
	var hideRulesCfg []hideRule
	var localTeamsCfg []*localTeam
	mouseEnabled := true
	attachOnDrop := true
	imageClick := "preview"
	navModifier := navModifierFromConfig(cfg)
	vimNav := vimNavGlobal
	emojiMode := "auto"
	animateEmoji := true
	animatePreview := true
	thumbMode := "off" // mirrors config: opt-in, so an upgrade doesn't change how images render
	// Text previews default on, unlike the image thumbnails above: they need no
	// terminal capability, so there is no class of terminal they can misbehave on.
	filePreviewMode := "auto"
	animateInline := true
	nativeAnim := false
	var giphyAPIKey string
	giphyRendition := "fixed_height"             // mirrors config.defaultGiphyRendition
	downloadDir := expandUserPath("~/Downloads") // mirrors config.defaultDownloadDir
	var jiraCfg jira.Config
	var jiraProjects []string
	var gitlabCfg gitlab.Config
	var githubCfg github.Config
	// Opt-out, not opt-in: absent means on. See config.UpdateCheckEnabled.
	updateCheck := true
	var serverURL string
	var kaomojiOptions []string
	if cfg != nil {
		serverURL = cfg.ServerURL
		vimNav = parseVimNav(cfg.Keybindings.VimNav)
		reactions = append([]string(nil), cfg.Reactions...)
		teamOrder = append([]string(nil), cfg.TeamOrder...)
		summaryEndpoint = cfg.Summary.Endpoint
		summaryAPIKey = cfg.Summary.APIKey
		summaryModel = cfg.Summary.Model
		summaryPrompt = cfg.Summary.Prompt
		aiSearchPrompt = cfg.AISearch.Prompt
		aiSearchMaxSteps = cfg.AISearch.MaxSteps
		aiSearchTimeout = time.Duration(cfg.AISearch.TimeoutMinutes) * time.Minute
		if ec := cfg.Embeddings; ec.Endpoint != "" && ec.Model != "" {
			embedClient = embed.New(ec.Endpoint, ec.APIKey, ec.Model, ec.Dim)
			embedModel = ec.Model
			embedDim = ec.Dim
			embedAuto = ec.AutoIndex == nil || *ec.AutoIndex
		}
		if cfg.MarkReadDelaySeconds != nil {
			markReadDelay = time.Duration(*cfg.MarkReadDelaySeconds) * time.Second
		}
		if cfg.GroupMessageSeconds != nil {
			groupWindow = time.Duration(*cfg.GroupMessageSeconds) * time.Second
		}
		if cfg.CollapseLongMessages != nil {
			collapseRows = *cfg.CollapseLongMessages
		}
		if cfg.CollapsePreviewLines != nil {
			collapseShowCfg = cfg.CollapsePreviewLines
		}
		if cfg.CustomStatus != nil {
			showCustomStatus = *cfg.CustomStatus
		}
		if cfg.DateSeparators != nil {
			showDateSeparators = *cfg.DateSeparators
		}
		if cfg.SQLTab != nil {
			showSQL = *cfg.SQLTab
		}
		if cfg.FeedShowMuted != nil {
			feedShowMuted = *cfg.FeedShowMuted
		}
		combinedCfg = newCombinedChannels(cfg.CombinedChannels)
		hideRulesCfg, _ = compileHideRules(cfg.HideMessages) // reported by CheckHideMessages
		localTeamsCfg = newLocalTeams(cfg.LocalTeams)
		if cfg.Mouse != nil {
			mouseEnabled = *cfg.Mouse
		}
		if cfg.AttachOnDrop != nil {
			attachOnDrop = *cfg.AttachOnDrop
		}
		if cfg.ImageClick != "" {
			imageClick = cfg.ImageClick
		}
		switch imageClick {
		case "preview", "open", "download", "off":
		default:
			imageClick = "preview"
		}
		if cfg.EmojiImages != "" {
			emojiMode = cfg.EmojiImages
		}
		if cfg.ImageThumbnails != "" {
			thumbMode = cfg.ImageThumbnails
		}
		if cfg.FilePreviews != "" {
			filePreviewMode = cfg.FilePreviews
		}
		if cfg.CodeTheme != "" {
			setCodeTheme(cfg.CodeTheme)
		}
		if cfg.Animations.CustomEmoji != nil {
			animateEmoji = *cfg.Animations.CustomEmoji
		}
		if cfg.Animations.ImagePreview != nil {
			animatePreview = *cfg.Animations.ImagePreview
		}
		if cfg.Animations.InlineImages != nil {
			animateInline = *cfg.Animations.InlineImages
		}
		nativeAnim = cfg.Animations.NativeAnimation
		giphyAPIKey = cfg.Giphy.APIKey
		if cfg.Giphy.Rendition != "" {
			giphyRendition = cfg.Giphy.Rendition
		}
		if cfg.DownloadDir != "" {
			downloadDir = expandUserPath(cfg.DownloadDir)
		}
		jiraProjects = append([]string(nil), cfg.Jira.Projects...)
		jiraCfg = jira.Config{
			BaseURL:          cfg.Jira.BaseURL,
			Email:            cfg.Jira.Email,
			APIToken:         cfg.Jira.APIToken,
			Projects:         cfg.Jira.Projects,
			StoryPointsField: cfg.Jira.StoryPointsField,
		}
		gitlabCfg = gitlab.Config{
			BaseURL: cfg.GitLab.BaseURL,
			Token:   cfg.GitLab.Token,
		}
		githubCfg = github.Config{
			BaseURL: cfg.GitHub.BaseURL,
			Token:   cfg.GitHub.Token,
		}
		kaomojiOptions = append(kaomojiOptions, cfg.KaomojiOptions...)
		updateCheck = cfg.UpdateCheckEnabled()
	}
	// The GIPHY_API_KEY env var overrides the config key (handy for keeping a
	// secret out of the YAML file).
	if env := os.Getenv("GIPHY_API_KEY"); env != "" {
		giphyAPIKey = env
	}
	// JIRA_API_TOKEN overrides the config token, same rationale — keep the
	// secret out of the YAML file.
	if env := os.Getenv("JIRA_API_TOKEN"); env != "" {
		jiraCfg.APIToken = env
	}
	jiraClient := jira.New(jiraCfg)
	// GitLab token resolution: config token, else GITLAB_TOKEN, else the token
	// an existing `glab auth login` stored for this host — so the panel works
	// out of the box for a glab user without copying the secret into config.
	if env := os.Getenv("GITLAB_TOKEN"); env != "" {
		gitlabCfg.Token = env
	}
	if gitlabCfg.Token == "" {
		if h := hostFromURL(gitlabCfg.BaseURL); h != "" {
			gitlabCfg.Token = gitlab.TokenFromGlab(h)
		}
	}
	// GitHub: shared ResolveToken (env → config → gh CLI → optional OAuth).
	ghHost := hostFromURL(githubCfg.BaseURL)
	if ghHost == "" {
		ghHost = hostFromURL(github.DefaultBaseURL)
	}
	githubCfg.Token, _ = github.ResolveToken(githubCfg.Token, ghHost)
	// The provider set, in a fixed order — a reference remembers its forge by
	// index, so this order is the one refs are resolved against.
	forges := []forge.Provider{gitlab.New(gitlabCfg), github.New(githubCfg)}
	// LanguageTool grammar/spell check for the composer is opt-in; a nil client
	// keeps every grammar code path inert (grammarEnabled reports false).
	var ltClient *languagetool.Client
	if cfg != nil && cfg.LanguageToolEnabled() {
		picky := cfg.LanguageTool.Picky != nil && *cfg.LanguageTool.Picky
		ltClient = languagetool.New(cfg.LanguageTool.ServerURL, cfg.LanguageTool.Language, picky, grammarTimeout)
	}
	// Unless the sidebar nav uses the ctrl modifier itself, ctrl+←/→ never
	// reach the global dispatch, so let them word-jump in the composer (the
	// textarea otherwise only binds alt+←/→ for that — ctrl+arrows would do
	// nothing). Keep the alt+ defaults too.
	if prefix, _ := navMod(navModifier); prefix != "ctrl+" {
		ta.KeyMap.WordBackward = key.NewBinding(
			key.WithKeys("alt+left", "alt+b", "ctrl+left"),
			key.WithHelp("ctrl+←", "word backward"),
		)
		ta.KeyMap.WordForward = key.NewBinding(
			key.WithKeys("alt+right", "alt+f", "ctrl+right"),
			key.WithHelp("ctrl+→", "word forward"),
		)
	}
	// The background indexer runs only when there's a store to write to, a
	// client to call, and the user hasn't disabled it. A down server is fine —
	// the loop just backs off (see embedindex.go).
	embedderEnabled := st != nil && embedClient != nil && embedAuto

	// Build the keymap from defaults + any bindings overrides. CheckKeybindings
	// already vetted these at startup; on the off chance we're reached with a
	// bad override, fall back to defaults so the app still runs.
	km, kmErr := keyMapForConfig(cfg)
	if kmErr != nil {
		km = newKeyMap(navModifier)
	}

	// Shift-arrow selection in the composer, from the (rebindable) actions —
	// the editor does the extending, the keymap decides on which keys. Skipped
	// when the sidebar nav is itself on shift+arrows: those never reach the
	// composer, so binding them here would only advertise a key that does
	// nothing.
	if prefix, enabled := navMod(navModifier); !enabled || prefix != "shift+" {
		ta.KeyMap.SelectLeft = km.SelectLeft
		ta.KeyMap.SelectRight = km.SelectRight
		ta.KeyMap.SelectUp = km.SelectUp
		ta.KeyMap.SelectDown = km.SelectDown
	} else {
		ta.KeyMap.SelectLeft = key.Binding{}
		ta.KeyMap.SelectRight = key.Binding{}
		ta.KeyMap.SelectUp = key.Binding{}
		ta.KeyMap.SelectDown = key.Binding{}
	}

	// A folded message shows roughly two-thirds of its threshold height by
	// default, so the preview is generous enough to recognise the message while
	// still saving most of the screen; collapse_preview_lines overrides that.
	// The footer names the live expand/collapse key.
	collapseShow := collapseRows * 2 / 3
	if collapseShowCfg != nil {
		collapseShow = *collapseShowCfg
	}
	if collapseShow < 1 {
		collapseShow = 1
	}
	// A preview taller than the fold threshold would never fold anything, so
	// cap it (only meaningful while collapsing is enabled).
	if collapseRows > 0 && collapseShow > collapseRows {
		collapseShow = collapseRows
	}
	collapseKey := "z"
	if ks := km.Collapse.Keys(); len(ks) > 0 {
		collapseKey = prettyKey(ks[0])
	}

	return Model{
		client:             client,
		serverURL:          serverURL,
		updateCheck:        updateCheck,
		ctx:                context.Background(),
		channels:           map[string][]*model.Channel{},
		drafts:             map[string]string{},
		userNames:          map[string]string{},
		deactivatedUsers:   map[string]bool{},
		serverCmds:         map[string][]serverCommand{},
		serverCmdsReq:      map[string]bool{},
		statuses:           map[string]string{},
		customStatuses:     map[string]model.CustomStatus{},
		showCustomStatus:   showCustomStatus,
		showDateSeparators: showDateSeparators,
		mouseEnabled:       mouseEnabled,
		imageClick:         imageClick,
		launchEnv:          newLaunchEnv(cfg, mouseEnabled),
		tel:                newUITelemetry(),
		attachOnDrop:       attachOnDrop,
		focus:              focusMessages,
		// Start the effects mid-sweep, so the first frame drawn for a post that is
		// already on screen shows the gradient rather than the band's exited edge.
		effectsAnim:         effectsAnimState{phase: effectStaticPhase},
		msgsView:            msgsView,
		threadView:          threadView,
		refView:             refView,
		infoView:            infoView,
		infoIdx:             -1,
		infoHoverIdx:        -1,
		jiraClient:          jiraClient,
		jiraProjects:        jiraProjects,
		forges:              forges,
		changeStatus:        newChangeStatusManager(),
		historyView:         &historyView,
		keysSheetView:       &keysSheetView,
		vcache:              &viewCache{},
		filter:              ti,
		switcher:            &sw,
		reactionSearch:      &rs,
		openStats:           stats,
		groupNames:          GroupNames(),
		emojiUsage:          emojiUsage,
		mentionUsage:        mentionUsage,
		kaomojiUsage:        kaomojiUsage,
		store:               st,
		lastActiveTeamID:    la.teamID(),
		lastActiveChannelID: la.channelID(),
		lastChannelByTeam:   lastByTeam,
		input:               ta,
		unread:              map[string]int{},
		mentions:            map[string]int{},
		uploadCancel:        map[string]context.CancelFunc{},
		loading:             true,
		status:              "loading…",
		splash:              newSplashState(serverURL),
		keys:                km,
		vimNav:              vimNav,
		help:                h,
		search:              newSearchState(st != nil),
		feed:                newFeedState(feedShowMuted),
		combined:            combinedCfg,
		hideRules:           hideRulesCfg,
		localTeams:          localTeamsCfg,
		showSQL:             showSQL,
		sql:                 newSQLState(st != nil),
		ltClient:            ltClient,
		grammar:             newGrammarState(),
		reactionEmojis:      reactions,
		kaomojiOptions:      kaomojiOptions,
		teamOrder:           teamOrder,
		summaryEndpoint:     summaryEndpoint,
		summaryAPIKey:       summaryAPIKey,
		summaryModel:        summaryModel,
		summaryPrompt:       summaryPrompt,
		summary:             newSummaryState(),
		aiSearchPrompt:      aiSearchPrompt,
		aiSearchMaxSteps:    aiSearchMaxSteps,
		aiSearchTimeout:     aiSearchTimeout,
		aiSearch:            newAISearchState(),
		embedClient:         embedClient,
		embedModel:          embedModel,
		embedDim:            embedDim,
		embedBatch:          semindex.DefaultBatch,
		embedder:            embedderState{enabled: embedderEnabled},
		markReadDelay:       markReadDelay,
		groupWindow:         groupWindow,
		collapseRows:        collapseRows,
		collapseShow:        collapseShow,
		collapseKeyHint:     collapseKey,
		emojiImg:            newEmojiImages(emojiMode, animateEmoji),
		inlineImg:           newInlineImages(thumbMode),
		filePrev:            newFilePreviews(filePreviewMode),
		animatePreview:      animatePreview,
		animateInline:       animateInline,
		nativeAnim:          nativeAnim,
		giphyAPIKey:         giphyAPIKey,
		giphyRendition:      giphyRendition,
		downloadDir:         downloadDir,
	}
}

// defaultMarkReadDelay mirrors config.defaultMarkReadDelaySeconds and is the
// fallback dwell used when no config is supplied (e.g. in tests).
const defaultMarkReadDelay = 5 * time.Second

// defaultGroupWindow mirrors config.defaultGroupMessageSeconds and is the
// fallback message-grouping window used when no config is supplied (e.g. in
// tests).
const defaultGroupWindow = 120 * time.Second

// defaultCollapseRows mirrors config.defaultCollapseLongMessages and is the
// fallback fold threshold used when no config is supplied (e.g. in tests).
const defaultCollapseRows = 12

// statusPollInterval is how often DM partner presence is re-fetched in a
// single batched request — the same cadence the official Mattermost web
// client uses. Live status_change WS events update presence between polls;
// the poll is the backstop for events that never arrive.
const statusPollInterval = 60 * time.Second

// ShortHelp returns the bindings shown on the footer's single-line help.
// The selection depends on which pane has focus so the prompt always
// matches the keys that will work right now.
//
// Modal states (and the channel filter) take their line straight from the
// context ladder's claims: a modal owns every key, so the layer that declares
// what it swallows is also the honest source for what to advertise. The
// reading panes stay curated — focus:messages alone claims two dozen keys, far
// more than one line holds — with `?` and the "> Keys" sheet behind them.
//
// Pointer receiver: Model is large and this runs on every render (see
// PERF_NOTES.md); *Model satisfies help.KeyMap, and renderFooter passes one.
func (m *Model) ShortHelp() []key.Binding {
	k := m.keys
	if m.inModal() || m.filterMode {
		if bs := m.claimedShortHelp(); len(bs) > 0 {
			return bs
		}
	}
	switch {
	case m.popupOpenInComposer():
		// An autocomplete popup (@mention, :emoji, /command, ```language, or an
		// effect) owns the list keys and tab/enter while it is up.
		return []key.Binding{k.InputUp, k.InputDown, popupAcceptKey, popupDismissKey, k.CommandPicker}
	case m.focus == focusInput:
		return []key.Binding{k.Send, k.NewLine, k.Paste, k.Undo, k.ClearInput, k.LeaveInput, k.Tab, k.CommandPicker}
	case m.focus == focusMessages:
		// Concise footer: the primary actions only (the old 23-binding line
		// ellipsized after ~6). The two ways out of it — `?` for the expanded
		// help and f1 for the palette — come before the situational keys, so a
		// narrow terminal truncates the extras rather than the discovery keys.
		return []key.Binding{k.Compose, k.OpenThread, k.SearchHere, k.Filter, k.Help, k.CommandPicker, k.ChannelInfo, k.React, k.NavTeam}
	case m.focus == focusThread:
		// ReplyInThread comes first after Compose: inside a thread it is the one
		// key that does something the pane can't otherwise express — answer
		// *this* message rather than the thread (see nestedreply.go) — so it has
		// to be on screen, not only in the cheatsheet. GotoParent rides along
		// next to it as the way back up.
		return []key.Binding{k.Compose, k.ReplyInThread, k.GotoParent, k.CloseThread, k.SearchHere, k.Help, k.CommandPicker, k.React, k.NavTeam}
	case m.focus == focusRef:
		return []key.Binding{k.Up, k.Down, k.OpenAttach, k.Refresh, k.OpenRef, k.Help, k.NavTeam}
	case m.focus == focusInfo && m.infoMode == infoModeMedia:
		return []key.Binding{k.Up, k.Down, k.OpenAttach, k.Preview, k.Download, k.ChannelInfo, k.Help}
	case m.focus == focusInfo:
		// k.ChannelInfo doubles as the close key, mirroring the ref pane's OpenRef.
		return []key.Binding{k.Up, k.Down, k.OpenChannel, k.ChannelInfo, k.Help, k.NavTeam}
	case m.focus == focusAttachments:
		return []key.Binding{k.Left, k.Right, k.Preview, k.OpenAttach, k.AttachRemove, k.Tab, k.Help, k.NavTeam, k.Quit}
	case m.focus == focusTeams:
		return []key.Binding{k.Tab, k.LoadTeam, k.MoveTeamLeft, k.MoveTeamRight, k.SearchHere, k.Help, k.NavTeam, k.Switcher, k.CommandPicker, k.Quit}
	case m.focus == focusSearch:
		// The hit list hangs off a text input, so ↑/↓ + ctrl+p/ctrl+n move it —
		// never the reading panes' k/j, which type into the query. `?` and q
		// type here too, so the footer can't offer help / quit.
		return []key.Binding{k.InputUp, k.InputDown, k.ApplyOpen, k.CancelEdit, k.Tab, k.Paste, k.NavTeam, k.CommandPicker}
	case m.focus == focusFeed:
		return []key.Binding{k.Up, k.Down, k.OpenChannel, k.MarkRead, k.Help, k.FeedReply, k.Refresh, k.FeedMuted, k.Tab, k.NavTeam, k.Quit}
	case m.focus == focusSQL:
		// A query is text: like the search box, this pane swallows ? and q.
		return []key.Binding{k.Send, k.NewLine, k.Paste, k.Tab, k.NavTeam, k.CommandPicker}
	case m.focus == focusSQLResults:
		return []key.Binding{k.Up, k.Down, k.OpenAttach, k.Preview, k.Download, k.Help, k.CopyMD, k.Tab, k.Quit}
	}
	return []key.Binding{k.Tab, k.NavTeam, k.Switcher, k.CommandPicker, k.Search, k.SearchHere, k.Help, k.Quit}
}

// The composer autocomplete popups match these literally (see handleInputKey);
// built once because ShortHelp runs on every render.
var (
	popupAcceptKey  = hardwired("accept", "tab", "enter")
	popupDismissKey = hardwired("dismiss", "esc")
)

// claimedShortHelp builds the one-line footer for whichever modal / filter
// layer owns the keyboard: the claims of the topmost active terminal context,
// deduped by description (↑ is listed once even though the layer answers to
// both the reading and the input-list variants).
func (m *Model) claimedShortHelp() []key.Binding {
	reach := reachableContexts(m)
	if len(reach) == 0 {
		return nil
	}
	top := reach[len(reach)-1]
	if !top.terminal {
		return nil
	}
	var out []key.Binding
	seen := map[string]bool{}
	for _, b := range top.claims(m) {
		if len(b.Keys()) == 0 || seen[b.Help().Desc] {
			continue
		}
		seen[b.Help().Desc] = true
		out = append(out, b)
	}
	return out
}

// helpColumnRows caps how tall one column of the expanded help gets. A layer
// with more bindings than this flows into further columns instead of growing
// the footer down over the transcript.
const helpColumnRows = 6

// FullHelp returns the bindings grouped into columns for the expanded help
// view (toggled with `?`). The columns are read off the context ladder for the
// *current* state — the pane or modal that owns the keyboard first, then the
// globals above it — so the expanded footer lists exactly the keys that work
// right now and can't drift from the handlers the way a hand-written table
// does. The "> Keys" sheet remains the complete, scrollable list.
func (m *Model) FullHelp() [][]key.Binding {
	reach := reachableContexts(m)
	var cols [][]key.Binding
	var col []key.Binding
	seen := map[string]bool{}
	// Reversed: reachableContexts is highest-precedence first (the globals),
	// but the focused pane's own keys are what the reader wants leftmost.
	for i := len(reach) - 1; i >= 0; i-- {
		for _, b := range reach[i].claims(m) {
			if len(b.Keys()) == 0 {
				continue
			}
			id := b.Help().Key + "\x00" + b.Help().Desc
			if seen[id] {
				continue
			}
			seen[id] = true
			col = append(col, b)
			if len(col) == helpColumnRows {
				cols, col = append(cols, col), nil
			}
		}
		if len(col) > 0 { // don't run two layers together in one column
			cols, col = append(cols, col), nil
		}
	}
	return cols
}

func (m Model) Init() tea.Cmd {
	// RequestBackgroundColor drives the light/dark half of the palette: the
	// hover bars, chip fills and jump pill are tints, and a tint only works if
	// it moves away from the page background (see theme.go). The reply lands as
	// a tea.BackgroundColorMsg; a terminal that never answers keeps the dark
	// assumption.
	cmds := []tea.Cmd{
		m.fetchMe(), m.connectWS(), m.startEmbedder(), tea.RequestBackgroundColor,
		splashTickCmd(), splashTimeoutCmd(),
	}
	if c := m.checkUpdateCmd(); c != nil {
		cmds = append(cmds, c)
	}
	if c := m.emojiProbeCmd(); c != nil {
		cmds = append(cmds, c)
	} else {
		// No probe will run (images configured off, or tmux), so the graphics
		// question is already settled for the launch event.
		m.noteLaunchGraphics()
	}
	// Bounds how long app_started waits for the facts that arrive late; nil when
	// telemetry is off.
	if c := m.launchDeadlineCmd(); c != nil {
		cmds = append(cmds, c)
	}
	return tea.Batch(cmds...)
}

// emojiProbeTimeout bounds how long we wait before *provisionally* treating
// images as unsupported (falling back to literal :name: text). A late OK reply
// still wins and enables the feature (see setProbeOK) — macOS Ghostty can answer
// the startup query well after a second during first-launch warmup — so this is
// only the point at which we stop assuming support, not a hard cutoff. Kept
// generous so a supported terminal doesn't flash text emoji before its reply.
const emojiProbeTimeout = 3 * time.Second

// emojiProbeCmd kicks off custom-emoji image support detection: a Kitty
// graphics query plus a timeout fallback. Returns nil (leaving the manager
// disabled) when images are configured off, or under tmux where the probe
// reply is unreliable and passthrough is fragile. The truecolor half of the
// gate is learned separately from tea.ColorProfileMsg.
//
// It also asks for the terminal's cell size in pixels (see requestCellSize) —
// the same gate (Kitty-capable, non-tmux) is exactly when the image-preview
// modal can open and wants it. The reply lands as a uv.CellSizeEvent.
func (m Model) emojiProbeCmd() tea.Cmd {
	if m.emojiImg == nil {
		return nil
	}
	// Probe when *either* image feature wants it: inline thumbnails share this one
	// probe, so `emoji_images: off` with `image_thumbnails: auto` must still ask.
	if m.emojiImg.mode != "auto" && !m.inlineImg.enabled() {
		return nil
	}
	if os.Getenv("TMUX") != "" {
		m.emojiImg.markUnsupported()
		return nil
	}
	return tea.Batch(
		tea.Raw(kittyProbe()),
		tea.Raw(requestCellSize()),
		tea.Tick(emojiProbeTimeout, func(time.Time) tea.Msg { return emojiProbeTimeoutMsg{} }),
	)
}

func (m Model) connectWS() tea.Cmd {
	return func() tea.Msg {
		ws, err := m.client.DialWS()
		if err != nil {
			return wsClosedMsg{err: err}
		}
		return wsConnectedMsg{ws: ws}
	}
}

// resyncAfterReconnect re-checks server state after the WebSocket comes back
// up. Nothing replays the events that fired while we were deaf, so everything
// driven purely by live events has silently missed whatever landed in the gap:
// the unread/mention badges (bumped per `posted` event) undercount, the open
// transcript is short of posts, and the tab strip and sidebar are missing any
// team or channel we were added to meanwhile.
//
// Refetching the team and channel lists is what closes that last one. They are
// the only paths that learn of a membership change other than startup and the
// live user_added / added_to_team handlers, and a laptop asleep through the add
// hears neither: the channel — and every message in it — stayed invisible until
// a restart. Teams come along because a channel in a team with no tab is as
// invisible as no channel at all.
//
// Refetching the channel members rebuilds unread/mentions/muted and the
// LastViewedAt read boundary from server truth, so counts that went *down*
// while we were away (channels read on another client) are corrected too. The
// open channel gets the same fetchRecent + syncChannelDeletions reconcile a
// warm open performs, which merges missed posts into the visible slice and
// surfaces messages deleted meanwhile — and re-marks it viewed, since the user
// is looking at it.
func (m *Model) resyncAfterReconnect() []tea.Cmd {
	var cmds []tea.Cmd
	if m.me != nil {
		cmds = append(cmds,
			m.fetchTeams(m.me.Id, true),
			m.fetchAllChannels(m.me.Id, true),
			m.fetchChannelMembers(m.me.Id),
		)
	}
	if id := m.openChannelID; isCombinedID(id) {
		cmds = append(cmds, m.fetchRecentCombined(id), m.syncCombinedDeletions(id))
	} else if id != "" {
		cmds = append(cmds, m.fetchRecent(id))
		// Snapshot the deletion watermark here on the UI goroutine, before
		// fetchRecent's persists can push it past a missed deletion — same
		// ordering requirement as the warm-open path in openChannelLoadCmd.
		if m.store != nil {
			deletionSince, _ := m.store.MaxUpdateAt(id)
			if c := m.syncChannelDeletions(id, deletionSince); c != nil {
				cmds = append(cmds, c)
			}
		}
	}
	return cmds
}

func (m Model) fetchChannelMembers(userID string) tea.Cmd {
	return func() tea.Msg {
		ms, err := m.client.ChannelMembers(m.ctx, userID)
		if err != nil {
			return errMsg{err}
		}
		return membersLoadedMsg{members: ms}
	}
}

// markChannelViewed marks the given channel as read on the server. The
// response is ignored — local counters are reset by the caller via
// applyUnread / postsLoadedMsg.
func (m Model) markChannelViewed(channelID string) tea.Cmd {
	if m.me == nil {
		return nil
	}
	if isCombinedID(channelID) {
		return m.markChannelsViewed(m.combinedMemberIDs(channelID))
	}
	userID := m.me.Id
	return func() tea.Msg {
		_ = m.client.ViewChannel(m.ctx, userID, channelID)
		return nil
	}
}

// markChannelsViewed marks every channel in ids read on the server from a
// single command. One command, one goroutine: markChannelViewed's value
// receiver copies the whole Model into its closure, so a mark-all that called
// it per channel would box the model once per unread channel (see the
// value-receiver note in CLAUDE.md). Errors are ignored for the same reason
// they are there — the local counters are already cleared by the caller.
func (m *Model) markChannelsViewed(ids []string) tea.Cmd {
	if m.me == nil || len(ids) == 0 {
		return nil
	}
	userID, client, ctx := m.me.Id, m.client, m.ctx
	ids = append([]string(nil), ids...)
	return func() tea.Msg {
		for _, id := range ids {
			_ = client.ViewChannel(ctx, userID, id)
		}
		return nil
	}
}

// liveMarkRead is the mark-read decision for a message that just arrived in the
// channel already on screen: read it only once the open channel's dwell has
// elapsed (while it's still pending the queued markViewedMsg covers this post
// too) and only while the terminal has focus — a message that lands in front of
// a buried window hasn't been seen, and marking it read would tell the server,
// the other clients and the listen daemon's read-check otherwise. Focus
// returning catches up (see applyTerminalFocus).
func (m *Model) liveMarkRead(channelID string) tea.Cmd {
	if !m.viewSettled || !m.terminalFocused() || m.markReadHeld(channelID) {
		return nil
	}
	return m.markChannelViewed(channelID)
}

// clearUnread drops every local trace of channelID being unread: both badge
// counters and its feed bubble. The local half of markChannelViewed — the two
// go together, or the feed keeps showing what the server now calls read.
func (m *Model) clearUnread(channelID string) {
	for _, id := range m.combinedMemberIDs(channelID) {
		m.clearUnread(id)
	}
	delete(m.unread, channelID)
	delete(m.mentions, channelID)
	m.removeFeedEntry(channelID)
}

// scheduleMarkViewed defers marking channelID read until it has been open
// for m.markReadDelay, so a quick peek doesn't clear unread. It returns a
// tick carrying the current viewGen; the markViewedMsg handler only acts if
// that generation (and the open channel) still match when it fires. A
// non-positive delay means "immediately" — clear the badges now and mark
// read without a tick (the original behaviour, opt-in via config 0).
//
// Nothing is marked read while the terminal is blurred: `matterbox open` from
// a notification can switch the channel of a TUI you aren't looking at, and
// bumping LastViewedAt then would tell every other client (and the listen
// daemon's read-check) you'd read a message you never saw. Focus returning
// re-arms this — see applyTerminalFocus.
func (m *Model) scheduleMarkViewed(channelID string) tea.Cmd {
	if !m.terminalFocused() || m.markReadHeld(channelID) {
		return nil
	}
	if m.markReadDelay <= 0 {
		m.clearUnread(channelID)
		m.viewSettled = true
		return m.markChannelViewed(channelID)
	}
	gen := m.viewGen
	return tea.Tick(m.markReadDelay, func(time.Time) tea.Msg {
		return markViewedMsg{channelID: channelID, gen: gen}
	})
}

// applyUnreadFromMembers seeds m.unread / m.mentions from the
// server-side channel-member state. Only runs once both channels and
// members have arrived; the channel being read is skipped so an
// in-progress fetchPosts that beat us here keeps its zero badge.
func (m *Model) applyUnreadFromMembers() {
	if !m.channelsLoaded || !m.membersLoaded {
		return
	}
	chByID := map[string]*model.Channel{}
	for _, list := range m.channels {
		for _, c := range list {
			chByID[c.Id] = c
		}
	}
	// The conversation being read keeps its zero badge: it was cleared when
	// opened, and the server's counters can still lag the ViewChannel we sent.
	// That exemption reaches exactly as far as the mark-read does. A channel
	// m.openChannelID still points at while a full-window tab (Feed, Search,
	// SQL) covers it was never marked read, and neither was anything that
	// arrived while the terminal was blurred — for those the server's count is
	// not lagging us, it is the only record, so it wins. Before anything is
	// open (startup, where members can land ahead of the first fetchPosts) the
	// cursor stands in for the channel about to be opened.
	current := ""
	if m.terminalFocused() {
		switch {
		case m.openChannelID == "":
			if vis := m.visibleChannels(); m.channelIdx < len(vis) {
				current = vis[m.channelIdx].Id
			}
		case m.isCurrentChannel(m.openChannelID):
			current = m.openChannelID
		}
	}
	for _, mb := range m.members {
		// A combined channel being read covers its member DMs.
		if mb.ChannelId == current || (current == m.openChannelID && m.openCovers(mb.ChannelId)) {
			delete(m.unread, mb.ChannelId)
			delete(m.mentions, mb.ChannelId)
			continue
		}
		ch, ok := chByID[mb.ChannelId]
		if !ok {
			continue
		}
		// Combine root and all-posts counters (see mm.UnreadCounts): the
		// root family alone misses thread replies, which hid channels whose
		// only unread was a reply — matterbox shows replies inline, so
		// those are genuinely unread here.
		unread, mentions := mm.UnreadCounts(ch, &mb.ChannelMember)
		if unread > 0 {
			m.unread[mb.ChannelId] = unread
		} else {
			delete(m.unread, mb.ChannelId)
		}
		if mentions > 0 {
			m.mentions[mb.ChannelId] = mentions
		} else {
			delete(m.mentions, mb.ChannelId)
		}
	}
}

// fetchFileInfos resolves attachments for a post that arrived without
// populated metadata (typically via WebSocket).
func (m Model) fetchFileInfos(postID string) tea.Cmd {
	return func() tea.Msg {
		infos, err := m.client.FileInfosForPost(m.ctx, postID)
		if err != nil {
			return errMsg{err}
		}
		return fileInfosLoadedMsg{postID: postID, infos: infos}
	}
}

// openable represents anything `o` can open from the selected post:
// either an uploaded file (download to cache, then open the local path
// via the OS handler) or a direct URL (open it as-is, letting the
// desktop dispatch to the browser).
type openable struct {
	name string
	file *model.FileInfo // download via API and open locally
	url  string          // hand directly to the OS default handler
}

// collectOpenables enumerates everything in a post that `o` can act on:
// uploaded attachments first (in metadata order), then inline
// ![alt](url) images, [text](url) links, and bare URLs (in message
// order). URLs are deduped by target so an image and the link it
// desugars to — or a bare URL repeated as a markdown link — only show
// up once.
func collectOpenables(p *model.Post) []openable {
	var out []openable
	seen := map[string]bool{}
	add := func(name, url string) {
		if url == "" || seen[url] {
			return
		}
		seen[url] = true
		if name == "" {
			name = url
		}
		out = append(out, openable{name: name, url: url})
	}
	if p.Metadata != nil {
		for _, f := range p.Metadata.Files {
			out = append(out, openable{name: f.Name, file: f})
		}
	}
	// Inline images: ![alt](url).
	for _, sub := range mdImageRe.FindAllStringSubmatch(p.Message, -1) {
		add(sub[1], sub[2])
	}
	// Markdown links: [text](url). The image form ![alt](url) also matches
	// here (the leading "!" isn't part of the pattern), but its target is
	// already in `seen`, so the duplicate is dropped.
	for _, sub := range mdLinkRe.FindAllStringSubmatch(p.Message, -1) {
		add(sub[1], sub[2])
	}
	// Bare URLs not already captured as an image/link target. Trailing
	// sentence punctuation (and markdown's closing paren) is trimmed so we
	// open the URL, not the URL plus a stray ")".
	for _, raw := range mdURLRe.FindAllString(p.Message, -1) {
		clean, _ := trimTrailingURLPunct(raw)
		add("", clean)
	}
	return out
}

// openOpenable opens either a downloaded file or a URL via the OS handler.
func (m Model) openOpenable(o openable) tea.Cmd {
	return func() tea.Msg {
		target := o.url
		if o.file != nil {
			path, err := m.cachedFilePath(o.file)
			if err != nil {
				return attachmentOpenedMsg{name: o.name, err: err}
			}
			if _, statErr := os.Stat(path); statErr != nil {
				data, err := m.client.DownloadFile(m.ctx, o.file.Id)
				if err != nil {
					return attachmentOpenedMsg{name: o.name, err: err}
				}
				if err := os.WriteFile(path, data, 0o644); err != nil {
					return attachmentOpenedMsg{name: o.name, err: err}
				}
			}
			target = path
		}
		// The launcher forks and returns immediately; we don't wait for the
		// viewer process to exit.
		if err := opener.Open(target); err != nil {
			return attachmentOpenedMsg{name: o.name, err: err}
		}
		return attachmentOpenedMsg{name: o.name}
	}
}

// cachedFilePath returns the on-disk location for a downloaded
// attachment, creating the cache directory if needed. Files are keyed
// by ID so the same upload doesn't get re-downloaded. The name is run
// through downloadName because callers write to this path: a hostile
// upload named "../../../.zshenv" would otherwise land outside the cache.
func (m Model) cachedFilePath(f *model.FileInfo) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cache, "matterbox", "files")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	// The id prefix keys the cache, but only a validated id is safe to put in a
	// path; anything else is hashed down to a fixed-shape key.
	key := safeFileID(f.Id)
	if key == "" {
		sum := sha256.Sum256([]byte(f.Id))
		key = hex.EncodeToString(sum[:])
	}
	return filepath.Join(dir, fmt.Sprintf("%s_%s", key, downloadName(f))), nil
}

func (m Model) copyPostMarkdown(p *model.Post) tea.Cmd {
	m.recordActed(m.actedRecord("copy_markdown", p, "key"))
	return m.copyText(p.Message, "markdown")
}

// copyText writes text to the system clipboard, reporting what was copied
// (e.g. "markdown", "code block") so the status line can name it.
func (m Model) copyText(text, what string) tea.Cmd {
	return func() tea.Msg {
		if err := clipboard.WriteAll(text); err != nil {
			return errMsg{err}
		}
		return copyClipboardMsg{what: what}
	}
}

type copyClipboardMsg struct{ what string }

// statusFlashDuration is how long a transient confirmation ("opened X",
// "copied X") lingers in the footer before clearing itself. Mouse-driven
// actions — clicking a link to open it — never press a key afterward, and only
// key handlers clear m.status, so without a self-expiring path the toast would
// stay in the footer indefinitely.
const statusFlashDuration = 4 * time.Second

// statusFlashClearMsg clears a self-expiring status, but only if m.status is
// still the exact text that scheduled it — a newer status (or a key handler's
// clear) owns the slot by then and must not be wiped by an older toast's timer.
type statusFlashClearMsg struct{ text string }

// flashStatus shows a transient confirmation that clears itself after
// statusFlashDuration. Use it for toasts ("opened X", "copied X"); persistent
// state ("loading messages…") sets m.status directly so it stays until the
// thing it describes finishes.
func (m *Model) flashStatus(text string) tea.Cmd {
	m.status = text
	return tea.Tick(statusFlashDuration, func(time.Time) tea.Msg {
		return statusFlashClearMsg{text: text}
	})
}

func (m Model) sendMessage(channelID, rootID, text string, fileIDs []string) tea.Cmd {
	// The surface is read here, in the Update goroutine, rather than inside the
	// closure: by the time the send returns the thread may have been closed.
	surface := "composer"
	if m.threadOpen {
		surface = "thread"
	}
	return func() tea.Msg {
		started := time.Now()
		p, err := m.client.Send(m.ctx, channelID, rootID, text, fileIDs)
		if err != nil {
			telemetry.Friction("send_failed")
			// A send that fails is the one failure the user is unambiguously
			// waiting on, so it is also the most useful reliability signal
			// there is: the error text is scrubbed on the way out.
			telemetry.OperationFailed(telemetry.Failure{
				Where:       "api.posts",
				Class:       telemetry.ClassifyError(err),
				UserVisible: true,
				Err:         err,
			})
			return errMsg{err}
		}
		// Anonymous telemetry, if the user opted in: the shape of the message,
		// never a word of it. See messageShape.
		shape := messageShape(text, surface, rootID, len(fileIDs), time.Since(started))
		telemetry.MessageSent(shape)
		// The two matterbox-only composing features, counted so they appear in
		// the snapshot's adoption picture next to everything else.
		if shape.HasEffect {
			telemetry.Feature("text_effects")
		}
		if shape.IsNestedReply {
			telemetry.Feature("nested_reply")
		}
		return postSentMsg{channelID: channelID, post: p}
	}
}

// messageShape describes a sent message for telemetry: how long it was, how
// many lines and mentions it had, whether it carried a code block or a link.
// None of the text goes anywhere — the length is bucketed and everything else
// is a count or a flag, because what people write is theirs and how they
// compose is what tells us where composer effort belongs.
//
// is_nested_reply and has_effect are read off the invisible payload channel the
// body carries (see internal/hidden), by asking whether the marker is present —
// not by decoding it. They are the two matterbox-only composing features, so
// nobody else's usage data can say whether they were worth building; the length
// is measured on the visible text, so an invisible payload can't inflate it.
func messageShape(text, surface, rootID string, files int, took time.Duration) telemetry.Sent {
	visible := hidden.Strip(text)
	return telemetry.Sent{
		Surface:       surface,
		IsReply:       rootID != "",
		IsNestedReply: replyto.Carries(text),
		HasEffect:     hasEffectPayload(text),
		Length:        len([]rune(visible)),
		Lines:         strings.Count(visible, "\n") + 1,
		Attachments:   files,
		Mentions:      strings.Count(visible, "@"),
		HasCodeBlock:  strings.Contains(visible, "```"),
		HasLink:       strings.Contains(visible, "http://") || strings.Contains(visible, "https://"),
		// The same shortcode pattern the renderer resolves against, so
		// has_emoji means "matterbox would have drawn an emoji here".
		HasEmoji: emojiShortcodeRe.MatchString(visible),
		SendMs:   took.Milliseconds(),
	}
}

// fetchThread loads every post in the thread rooted at rootID, in
// chronological order, and resolves any unseen sender usernames.
func (m Model) fetchThread(rootID string) tea.Cmd {
	known := snapshotNames(m.userNames)
	return func() tea.Msg {
		pl, err := m.client.Thread(m.ctx, rootID)
		if err != nil {
			return errMsg{err}
		}
		ordered := orderedThread(pl, rootID)
		users, err := m.resolveSenderNames(known, ordered)
		if err != nil {
			return errMsg{err}
		}
		return threadLoadedMsg{rootID: rootID, posts: ordered, users: users}
	}
}

// orderedThread linearises the thread PostList into [root, …replies]
// sorted by CreateAt. The Mattermost API returns the posts as a map +
// Order slice, but Order is newest-first; we want oldest-first with the
// root pinned to the top.
//
// Then nestSortThread lifts each reply under the message it answers, so the pane
// renders a tree rather than a flat run (see nestedreply.go). Send order is what
// it sorts *within* — siblings keep it — and a thread with nothing nested comes
// back exactly as it went in. This runs in the fetch goroutine, off the render
// path, which is why the renderer can treat pane order as given.
func orderedThread(pl *model.PostList, rootID string) []*model.Post {
	if pl == nil {
		return nil
	}
	var root *model.Post
	replies := make([]*model.Post, 0, len(pl.Posts))
	for _, p := range pl.Posts {
		if p == nil {
			continue
		}
		if p.Id == rootID {
			root = p
			continue
		}
		replies = append(replies, p)
	}
	sort.SliceStable(replies, func(i, j int) bool {
		return replies[i].CreateAt < replies[j].CreateAt
	})
	out := make([]*model.Post, 0, len(replies)+1)
	if root != nil {
		out = append(out, root)
	}
	out = append(out, replies...)
	return nestSortThread(out)
}

// appendOptimistic adds a placeholder post for the user's own outgoing
// message so it shows immediately. The next refetch (post-send response
// or WS-driven) will replace it with the canonical server version.
// When rootID is non-empty, the stub is also appended to threadPosts so
// the thread sidebar updates instantly.
func (m *Model) appendOptimistic(channelID, rootID, text string, fileIDs []string) {
	if m.me == nil {
		return
	}
	m.userNames[m.me.Id] = m.me.Username
	stub := &model.Post{
		UserId:    m.me.Id,
		ChannelId: channelID,
		RootId:    rootID,
		Message:   text,
		FileIds:   fileIDs,
		CreateAt:  time.Now().UnixMilli(),
	}
	// Show in the main feed only when the target channel is what the
	// user is currently looking at — replying to a thread from another
	// channel shouldn't pollute the open channel's transcript.
	if m.isCurrentChannel(channelID) {
		m.posts = append(m.posts, stub)
	}
	if rootID != "" && m.threadOpen && m.threadRootID == rootID {
		// Sorted in, not appended: a nested reply belongs under the message it
		// answers the moment it appears, so the optimistic copy sits exactly
		// where the server's copy will (see nestSortThread).
		m.threadPosts = nestSortThread(append(m.threadPosts, stub))
		m.threadIdx = len(m.threadPosts) - 1
		for i, p := range m.threadPosts {
			if p == stub {
				m.threadIdx = i
				break
			}
		}
	}
}

// waitWSEvent yields a tea.Cmd that blocks until the next WebSocket
// event arrives, then returns it as a wsEventMsg. The caller is
// responsible for re-scheduling this cmd after handling the event.
//
// It also watches PingTimeoutChannel. A *silent* connection drop (half-open
// TCP after a sleep/Wi-Fi switch/NAT timeout, where no FIN/RST reaches us)
// never errors the reader's NextReader — which has no read deadline — so
// EventChannel never closes and this would otherwise block forever, leaving
// the UI stuck with a dead socket until restart. The Mattermost client's ping
// watchdog signals such a death on PingTimeoutChannel (~65s with no server
// ping). We Close() the dead socket to unblock its reader goroutine, then
// emit wsClosedMsg so the normal backoff → connectWS reconnect path runs.
func waitWSEvent(ws *model.WebSocketClient) tea.Cmd {
	return func() tea.Msg {
		select {
		case ev, ok := <-ws.EventChannel:
			if !ok {
				return wsClosedMsg{}
			}
			return wsEventMsg{ev: ev}
		case <-ws.PingTimeoutChannel:
			ws.Close()
			return wsClosedMsg{err: fmt.Errorf("ping timeout"), pingTimeout: true}
		}
	}
}

func (m Model) fetchMe() tea.Cmd {
	return func() tea.Msg {
		u, err := m.client.Me(m.ctx)
		if err != nil {
			return errMsg{err}
		}
		return meLoadedMsg{u}
	}
}

// fetchTeams gets every team the user is a member of. resync flags the result
// as a mid-session refresh (see teamsLoadedMsg.resync); the startup load passes
// false.
func (m Model) fetchTeams(userID string, resync bool) tea.Cmd {
	return func() tea.Msg {
		t, err := m.client.Teams(m.ctx, userID)
		if err != nil {
			return errMsg{err}
		}
		sort.SliceStable(t, func(i, j int) bool {
			return displayTeam(t[i]) < displayTeam(t[j])
		})
		return teamsLoadedMsg{teams: t, resync: resync}
	}
}

// fetchAllChannels gets every channel for the user (across teams + DMs) and
// pre-resolves the usernames needed for DM display names. resync flags the
// result as a mid-session refresh (see channelsLoadedMsg.resync); the startup
// load passes false.
func (m Model) fetchAllChannels(userID string, resync bool) tea.Cmd {
	return func() tea.Msg {
		chs, err := m.client.AllChannels(m.ctx, userID)
		if err != nil {
			return errMsg{err}
		}

		// Collect user IDs we need to resolve to render DMs.
		need := map[string]struct{}{}
		for _, c := range chs {
			if c.Type != model.ChannelTypeDirect {
				continue
			}
			for _, id := range strings.Split(c.Name, "__") {
				if id != "" && id != userID {
					need[id] = struct{}{}
				}
			}
		}
		names := map[string]string{}
		custom := map[string]model.CustomStatus{}
		deactivated := map[string]bool{}
		if len(need) > 0 {
			ids := make([]string, 0, len(need))
			for id := range need {
				ids = append(ids, id)
			}
			us, err := m.client.UsersByIDs(m.ctx, ids)
			if err != nil {
				return errMsg{err}
			}
			for _, u := range us {
				names[u.Id] = u.Username
				// Custom status and the deactivation flag ride along on the
				// user object we already fetch for DM names — no extra request.
				if cs := u.GetCustomStatus(); cs != nil && (cs.Emoji != "" || cs.Text != "") {
					custom[u.Id] = *cs
				}
				// An entry for every partner, not just the dead ones, so a
				// reactivation clears the flag on resync.
				deactivated[u.Id] = u.DeleteAt != 0
			}
		}
		return channelsLoadedMsg{channels: chs, userNames: names, customStatuses: custom, deactivated: deactivated, resync: resync}
	}
}

// fetchStatuses fetches presence for every DM partner in one batched
// request. Returns nil when there are no DM partners (nothing to poll).
// Errors are swallowed: presence is best-effort, so a failed poll leaves the
// last-known dots in place rather than clobbering the status line.
func (m Model) fetchStatuses() tea.Cmd {
	ids := m.dmPartnerIDs()
	// Include my own id so the footer can show my presence too.
	if m.me != nil {
		ids = append(ids, m.me.Id)
	}
	if len(ids) == 0 {
		return nil
	}
	return func() tea.Msg {
		statuses, err := m.client.UsersStatuses(m.ctx, ids)
		if err != nil {
			return statusesLoadedMsg{}
		}
		return statusesLoadedMsg{statuses: statuses}
	}
}

// orderOldestFirst flips a PostList's newest-first Order into an
// oldest-first slice of posts, skipping any id missing from pl.Posts.
func orderOldestFirst(pl *model.PostList) []*model.Post {
	ordered := make([]*model.Post, 0, len(pl.Order))
	for i := len(pl.Order) - 1; i >= 0; i-- {
		if p, ok := pl.Posts[pl.Order[i]]; ok {
			ordered = append(ordered, p)
		}
	}
	return ordered
}

// resolveSenderNames fetches usernames for any post authors in `posts` not
// already present in `known`, returning them keyed userID → username.
// Shared by the post-fetch commands so each doesn't re-implement the same
// "collect unknown ids → look them up" dance. Returns an empty (non-nil)
// map when every author is already cached.
//
// `known` MUST be a snapshot of m.userNames taken on the UI goroutine
// (snapshotNames) before the calling tea.Cmd's closure was handed off — this
// method runs on a Bubble Tea worker goroutine, so reading the live m.userNames
// here would race the Update loop's writes and panic ("concurrent map read and
// map write"). See issue #2.
func (m Model) resolveSenderNames(known map[string]string, posts []*model.Post) (map[string]string, error) {
	need := map[string]struct{}{}
	for _, p := range posts {
		if _, have := known[p.UserId]; !have {
			need[p.UserId] = struct{}{}
		}
	}
	users := map[string]string{}
	if len(need) == 0 {
		return users, nil
	}
	ids := make([]string, 0, len(need))
	for id := range need {
		ids = append(ids, id)
	}
	us, err := m.client.UsersByIDs(m.ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, u := range us {
		users[u.Id] = u.Username
	}
	return users, nil
}

func (m Model) fetchPosts(channelID string) tea.Cmd {
	known := snapshotNames(m.userNames)
	return func() tea.Msg {
		pl, err := m.client.Posts(m.ctx, channelID, 60)
		if err != nil {
			return errMsg{err}
		}
		ordered := orderOldestFirst(pl)
		users, err := m.resolveSenderNames(known, ordered)
		if err != nil {
			return errMsg{err}
		}
		return postsLoadedMsg{channelID: channelID, posts: ordered, users: users}
	}
}

// resolveUnknownSenders scans everything currently on screen — the feed,
// the open thread, search hits, and DM partners — for user ids we can't
// name yet and, if any, returns a Cmd that fetches their usernames in
// the background. This is what self-heals a "broken username" (a post
// rendered as a truncated raw id): posts painted from the warm cache, or
// arriving over WebSocket without a sender_name, reach the screen before
// their author is resolved. Run from Update after each event; it returns
// nil (cheaply) once everything visible is named. Deduplication is the
// client's job — UsernamesByIDs coalesces repeated lookups for the same
// set via singleflight, so firing this on every event is fine.
func (m *Model) resolveUnknownSenders() tea.Cmd {
	var ids []string
	seen := map[string]struct{}{}
	want := func(uid string) {
		if uid == "" {
			return
		}
		// Membership (not emptiness) is the test: a "" entry is a negative
		// cache for a user the server didn't return, so we don't keep
		// asking. Real names overwrite it if another path learns one.
		if _, known := m.userNames[uid]; known {
			return
		}
		if _, dup := seen[uid]; dup {
			return
		}
		seen[uid] = struct{}{}
		ids = append(ids, uid)
	}
	for _, p := range m.posts {
		if p != nil {
			want(p.UserId)
		}
	}
	for _, p := range m.threadPosts {
		if p != nil {
			want(p.UserId)
		}
	}
	for _, h := range m.search.hits {
		if h.Match != nil {
			want(h.Match.UserId)
		}
		for _, p := range h.Before {
			want(p.UserId)
		}
		for _, p := range h.After {
			want(p.UserId)
		}
	}
	// The saved-messages sheet names authors from any channel, loaded or not.
	if m.savedPosts.active {
		for _, it := range m.savedPosts.items {
			want(it.post.UserId)
		}
	}
	// DM/group-DM partners drive the sidebar labels (@name); a missing one
	// shows as @<truncated-id> until resolved.
	for _, c := range m.channels[dmTeamID] {
		if c.Type != model.ChannelTypeDirect {
			continue
		}
		for _, id := range strings.Split(c.Name, "__") {
			if m.me == nil || id != m.me.Id {
				want(id)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return func() tea.Msg {
		names, err := m.client.UsernamesByIDs(m.ctx, ids)
		if err != nil {
			return usersResolvedMsg{ids: ids, err: err}
		}
		return usersResolvedMsg{ids: ids, users: names}
	}
}

// initialRenderLimit is how many cached posts we paint when reopening a
// channel. Matches fetchPosts' page size so warm and cold paths produce
// visually identical opening views.
const initialRenderLimit = 60

// loadFromStore returns the most recent cached posts for the channel
// (oldest→newest), or nil if the store is unavailable, the read failed,
// or no posts are cached.
func (m Model) loadFromStore(channelID string) []*model.Post {
	if m.store == nil {
		return nil
	}
	// includeDeleted=true so a removed message keeps a persistent tombstone in
	// the transcript across restarts (renderPostLines paints it).
	posts, err := m.store.RecentForChannels(m.postChannelIDs(channelID), initialRenderLimit, true)
	if err != nil {
		return nil
	}
	return posts
}

// olderPageSize is how many older posts we pull from the cache each time
// the user scrolls past the top of what's currently rendered.
const olderPageSize = 60

// loadOlderFromStore returns up to olderPageSize cached posts in
// `channelID` that are strictly older than beforeCreateAt, oldest→newest.
// Returns nil when the store is unavailable, the read fails, or no
// older cached posts exist.
func (m Model) loadOlderFromStore(channelID string, beforeCreateAt int64) []*model.Post {
	if m.store == nil || channelID == "" || beforeCreateAt <= 0 {
		return nil
	}
	posts, err := m.store.BeforeInChannels(m.postChannelIDs(channelID), beforeCreateAt, olderPageSize, true)
	if err != nil {
		return nil
	}
	return posts
}

// loadNewerFromStore mirrors loadOlderFromStore but pages forward in
// time. Used to extend the rendered slice when the user scrolls past
// the last post — most useful after opening a search hit which centred
// the view on an older post.
func (m Model) loadNewerFromStore(channelID string, afterCreateAt int64) []*model.Post {
	if m.store == nil || channelID == "" || afterCreateAt <= 0 {
		return nil
	}
	posts, err := m.store.AfterInChannels(m.postChannelIDs(channelID), afterCreateAt, olderPageSize, true)
	if err != nil {
		return nil
	}
	return posts
}

// maxLoadedPosts bounds how many posts renderMessages keeps live at once.
// Paging past either end of the rendered window (the Up-at-top /
// Down-at-bottom handlers) loads olderPageSize more from the cache and
// trims the same count off the far end, so the window slides instead of
// growing for the whole session. renderMessages is O(loaded posts), so
// capping the slice keeps per-keystroke cost flat no matter how far back
// the user reads; trimmed posts stay in the SQLite store and page back in
// when the user reverses direction.
const maxLoadedPosts = 400

// trimPostWindowTail drops posts off the newest end of m.posts once the
// loaded window exceeds maxLoadedPosts. Called after prepending older
// posts (scrolling up), where the selection sits near the top so the
// trimmed tail is safely off-screen. Never drops the selected post or an
// unpersisted optimistic stub (empty Id) — those can't be recovered from
// the store.
func (m *Model) trimPostWindowTail() {
	for len(m.posts) > maxLoadedPosts {
		last := len(m.posts) - 1
		if last <= m.postIdx || m.posts[last].Id == "" {
			return
		}
		m.posts = m.posts[:last]
	}
}

// trimPostWindowHead drops posts off the oldest end of m.posts once the
// loaded window exceeds maxLoadedPosts, shifting postIdx to keep the
// selection pinned to the same post. Called after appending newer posts
// (scrolling down), where the selection sits near the bottom so the
// trimmed head is safely off-screen.
func (m *Model) trimPostWindowHead() {
	drop := len(m.posts) - maxLoadedPosts
	if drop > m.postIdx {
		drop = m.postIdx // never drop the selected post or past it
	}
	if drop <= 0 {
		return
	}
	// Copy into a fresh slice so the trimmed prefix's backing storage is
	// released rather than retained behind the re-slice.
	m.posts = append([]*model.Post(nil), m.posts[drop:]...)
	m.postIdx -= drop
}

// mergePostsByTime unions two create_at-ascending post slices into one
// ascending slice, deduping by Id. On an Id collision the post from
// `incoming` wins — it's the fresher server copy, carrying any edits or
// reaction/metadata updates. Optimistic stubs (empty Id, an own-send not
// yet confirmed) in `existing` can't be matched by Id, so they're kept at
// the end after every real post, preserving their original order. Unlike a
// plain append this can insert `incoming` posts *between* existing ones,
// which is what heals an interior cache gap when the recent window is
// reconciled with the server on channel open.
func mergePostsByTime(existing, incoming []*model.Post) []*model.Post {
	byID := make(map[string]*model.Post, len(existing)+len(incoming))
	var stubs []*model.Post
	for _, p := range existing {
		if p == nil {
			continue
		}
		if p.Id == "" {
			stubs = append(stubs, p)
			continue
		}
		byID[p.Id] = p
	}
	for _, p := range incoming {
		if p == nil || p.Id == "" {
			continue
		}
		byID[p.Id] = p
	}
	merged := make([]*model.Post, 0, len(byID)+len(stubs))
	for _, p := range byID {
		merged = append(merged, p)
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].CreateAt != merged[j].CreateAt {
			return merged[i].CreateAt < merged[j].CreateAt
		}
		return merged[i].Id < merged[j].Id
	})
	return append(merged, stubs...)
}

// mergeTombstones folds the tombstones already on screen (prev, DeleteAt != 0)
// into a freshly server-fetched slice. A server fetch never returns deleted
// posts, so a plain replace (postsLoadedMsg) would make a removed message's
// "message deleted" marker vanish — e.g. on the post-send refetch. The fetched
// slice stays authoritative for anything it includes; a tombstone is carried
// over only when its Id isn't in the fetch. Optimistic stubs (empty Id) are
// ignored. Result is oldest→newest.
func mergeTombstones(prev, fetched []*model.Post) []*model.Post {
	have := make(map[string]bool, len(fetched))
	for _, p := range fetched {
		if p != nil && p.Id != "" {
			have[p.Id] = true
		}
	}
	merged := make([]*model.Post, len(fetched), len(fetched)+4)
	copy(merged, fetched)
	for _, p := range prev {
		if p != nil && p.Id != "" && p.DeleteAt != 0 && !have[p.Id] {
			merged = append(merged, p)
		}
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].CreateAt != merged[j].CreateAt {
			return merged[i].CreateAt < merged[j].CreateAt
		}
		return merged[i].Id < merged[j].Id
	})
	return merged
}

// fetchPostsAfter pulls every post created after afterPostID in the
// channel. Use this when reopening a channel whose history is already
// in the cache: paint cached → call this → append the gap.
func (m Model) fetchPostsAfter(channelID, afterPostID string) tea.Cmd {
	known := snapshotNames(m.userNames)
	return func() tea.Msg {
		pl, err := m.client.PostsAfter(m.ctx, channelID, afterPostID, 200)
		if err != nil {
			return errMsg{err}
		}
		ordered := orderOldestFirst(pl)
		users, err := m.resolveSenderNames(known, ordered)
		if err != nil {
			return errMsg{err}
		}
		return postsGapFilledMsg{channelID: channelID, posts: ordered, users: users}
	}
}

// reconcilePageSize is how many of the channel's most recent posts the
// warm-open path pulls from the server to reconcile against the cache.
// Anchored at "now" and walking backward, this page is authoritative for
// the recent window regardless of cache state — the property a forward
// PostsAfter(newestCached) lacks once the cache has an interior gap. 200
// matches the old gap-fill's page size, so the per-open fetch ceiling is
// unchanged; it covers a multi-day absence in a typical channel, and any
// deeper gap surfaces when the user scrolls back.
const reconcilePageSize = 200

// fetchRecent pulls the channel's most recent page from the server and
// returns it as a postsGapFilledMsg so the open channel's recent window is
// reconciled (not just appended to) — see the postsGapFilledMsg handler's
// merge. Used on warm open in place of fetchPostsAfter: because it's
// anchored at the newest server post rather than the newest *cached* one,
// it surfaces posts hidden beneath a stale cache high-water mark.
func (m Model) fetchRecent(channelID string) tea.Cmd {
	known := snapshotNames(m.userNames)
	return func() tea.Msg {
		pl, err := m.client.Posts(m.ctx, channelID, reconcilePageSize)
		if err != nil {
			return errMsg{err}
		}
		ordered := orderOldestFirst(pl)
		users, err := m.resolveSenderNames(known, ordered)
		if err != nil {
			return errMsg{err}
		}
		return postsGapFilledMsg{channelID: channelID, posts: ordered, users: users}
	}
}

// syncChannelDeletions reconciles deletions that landed while matterbox was
// away. fetchRecent (GetPostsForChannel) never returns deleted posts, so a
// message removed offline would otherwise stay on screen as if still live.
// PostsSince — keyed on update_at — is the one channel API that *does* return
// deleted posts (with delete_at set); we persist each as a tombstone and report
// them so the open transcript flips without a reopen.
//
// `since` is the store's MaxUpdateAt watermark, snapshotted by the caller on
// the UI goroutine *before* fetchRecent is dispatched. Taking it there (rather
// than re-reading it inside this goroutine) keeps the cursor from being advanced
// by fetchRecent's concurrently-persisted live posts: were the watermark to move
// past a missed deletion's update_at, the PostsSince sweep would skip it. Delete
// then bumps each tombstone's update_at past its delete time so the same
// deletion isn't re-fetched on every open.
func (m Model) syncChannelDeletions(channelID string, since int64) tea.Cmd {
	if m.store == nil || channelID == "" || since <= 0 {
		return nil // no store, or nothing cached → nothing to reconcile against
	}
	st, cl, ctx := m.store, m.client, m.ctx
	return func() tea.Msg {
		pl, err := cl.PostsSince(ctx, channelID, since)
		if err != nil || pl == nil {
			return nil
		}
		// Deleted posts ride in pl.Posts (the map) but not pl.Order, so iterate
		// the map. Persist now, off the UI goroutine; Delete is idempotent for
		// rows already tombstoned.
		var deleted []*model.Post
		for _, p := range pl.Posts {
			if p != nil && p.Id != "" && p.DeleteAt != 0 {
				if err := st.Delete(p); err == nil {
					deleted = append(deleted, p)
				}
			}
		}
		if len(deleted) == 0 {
			return nil
		}
		return deletionsSyncedMsg{channelID: channelID, deleted: deleted}
	}
}

// historyPageSize is how many posts the on-demand history pagers
// (fetchOlder / fetchNewer) pull per server round-trip when the user
// scrolls past the loaded window. Matches olderPageSize so a server page
// and a cache page advance the view by the same amount.
const historyPageSize = olderPageSize

// fetchOlder pulls the page of posts immediately older than beforePostID
// straight from the server and returns it as an olderPostsMsg. Used when
// the user scrolls past the top of the loaded window: unlike the cache
// pager (BeforeInChannel) it can cross an interior hole the cache would
// silently skip, and it keeps working past the oldest cached post into
// history the cache never held. atChannelStart (PrevPostId == "") reports
// the genuine start of the channel, as opposed to merely the cache floor.
func (m Model) fetchOlder(channelID, beforePostID string) tea.Cmd {
	known := snapshotNames(m.userNames)
	return func() tea.Msg {
		pl, err := m.client.PostsBefore(m.ctx, channelID, beforePostID, historyPageSize)
		if err != nil {
			return errMsg{err}
		}
		ordered := orderOldestFirst(pl)
		users, err := m.resolveSenderNames(known, ordered)
		if err != nil {
			return errMsg{err}
		}
		return olderPostsMsg{
			channelID:      channelID,
			posts:          ordered,
			users:          users,
			atChannelStart: pl.PrevPostId == "",
		}
	}
}

// fetchNewer is the forward mirror of fetchOlder: it pulls the page of
// posts immediately newer than afterPostID from the server. Used when the
// user scrolls past the bottom of the loaded window (e.g. reading forward
// from a search hit centred on an old post) so a hole between the loaded
// tail and the live tail gets crossed rather than jumped. atChannelEnd
// (NextPostId == "") reports that the page reaches the channel's newest
// post.
func (m Model) fetchNewer(channelID, afterPostID string) tea.Cmd {
	known := snapshotNames(m.userNames)
	return func() tea.Msg {
		pl, err := m.client.PostsAfter(m.ctx, channelID, afterPostID, historyPageSize)
		if err != nil {
			return errMsg{err}
		}
		ordered := orderOldestFirst(pl)
		users, err := m.resolveSenderNames(known, ordered)
		if err != nil {
			return errMsg{err}
		}
		return newerPostsMsg{
			channelID:    channelID,
			posts:        ordered,
			users:        users,
			atChannelEnd: pl.NextPostId == "",
		}
	}
}

// persistPosts writes the given posts to the store on a worker
// goroutine so a slow disk can't stall the UI. No-op when the store is
// unavailable or the slice is empty.
func (m *Model) persistPosts(posts ...*model.Post) tea.Cmd {
	if m.store == nil || len(posts) == 0 {
		return nil
	}
	st := m.store
	// Drop ephemerals: they exist only in this session's transcript, and a
	// cached one could never be refetched away again — it would haunt search
	// and every warm open of the channel. See ephemeral.go.
	keep := make([]*model.Post, 0, len(posts))
	for _, p := range posts {
		if !isEphemeral(p) {
			keep = append(keep, p)
		}
	}
	// Serialize here, not in the cmd: Update mutates these same posts in place
	// (reactions, file infos) while the worker runs.
	rows, err := store.PostRows(keep)
	if err != nil || len(rows) == 0 {
		return nil
	}
	return func() tea.Msg {
		_ = st.UpsertRows(rows)
		return nil
	}
}

// persistDelete soft-deletes a post in the store, leaving a tombstone. Passing
// the whole post (not just the Id) lets the store seed a tombstone row even when
// the delete races ahead of the post ever being cached. No-op when the store is
// unavailable.
func (m Model) persistDelete(p *model.Post) tea.Cmd {
	if m.store == nil || p == nil || p.Id == "" {
		return nil
	}
	st := m.store
	return func() tea.Msg {
		_ = st.Delete(p)
		return nil
	}
}

// openChannelLoadCmd handles the load side of opening a channel. If the
// store has cached posts it paints them immediately (sets m.posts /
// m.postIdx / renders), clears the status line, and returns a Cmd that
// gap-fills any messages created after the newest cached post. Otherwise
// it clears m.posts, sets the loading status, and returns the standard
// fetchPosts Cmd. Callers tea.Batch the returned Cmd with any unrelated
// work (focus changes, stat bumps, etc.).
// enterChannel performs the bookkeeping that EVERY "open/jump to a channel"
// path must do atomically when the open conversation changes: stash the
// outgoing composer draft / restore the incoming one, repoint openChannelID,
// drop any unread divider carried over from the previous channel, and start a
// fresh mark-read dwell. openChannelID is the routing source of truth — replies
// (composerTarget), the title, live-update and gap-fill merges, and the
// read-mark dwell are all keyed off it — so swapping the visible posts without
// going through here lands replies in the previous channel (see the convroute
// tests). Callers still own loading/placing posts and any focus/scroll changes.
// Returns the draft-swap command to batch into the caller's result.
//
// via names how the conversation was reached, for channel_opened. It is a
// parameter rather than a field somebody sets beforehand because this is the one
// funnel every open goes through: a new entry point cannot be added without the
// compiler asking how it got here, which is the only way `via` stays honest —
// and `via` is the payoff of the whole event, since it ranks the sidebar against
// the switcher against the keyboard jumps against the outside entry points.
func (m *Model) enterChannel(channelID, via string) tea.Cmd {
	m.armChannelOpen(channelID, via)
	// The right-slot panel belongs to its channel: park it on the way out and
	// bring back whatever the incoming channel had open (see panelmemo.go).
	var parkCmd, restoreCmd tea.Cmd
	leaving := channelID != m.openChannelID
	if leaving {
		parkCmd = m.parkPanel(channelID)
	}
	// Stash the outgoing channel's composer draft and restore the incoming one
	// BEFORE repointing openChannelID (swapChannelDraft reads the old id from
	// it). nil for same-channel reopens or when an edit/thread owns the composer.
	draftCmd := m.swapChannelDraft(channelID)
	m.openChannelID = channelID
	// The unread-only sidebar keeps the open channel and drops read ones, so
	// the rows shift the moment the open channel changes: re-point the cursor.
	// Hidden DMs (hide_members, deactivated users) shift them too: callers like
	// switchToChannelHomeTeam index the unfiltered bucket, which still holds them.
	if m.sidebarUnreadOnly || len(m.deactivatedUsers) > 0 || len(m.combined) > 0 {
		m.snapSidebarCursorToOpen()
	}
	// Drop any unread divider carried over from the previous channel; the paths
	// that want one drawn on open re-arm the boundary after this returns.
	m.unreadBoundary = 0
	m.unreadDividerID = ""
	m.unreadDividerResolved = false
	// A hand-made unread only holds while its channel stays open.
	m.markUnreadHold = ""
	// A fresh channel view starts pinned to its newest message — never inheriting
	// the previous channel's mouse free-scroll offset. handleKey already clears
	// this before keyboard nav, but the mouse open paths (tab/sidebar clicks,
	// feed, control socket, permalink fallback) route straight here, so clear it
	// centrally for all of them.
	m.msgScrollFree = false
	m.msgFreeOffset = 0
	// New focus session: start a fresh dwell. The badges are intentionally
	// left intact until the dwell elapses (see scheduleMarkViewed), so a
	// quick peek doesn't clear unread.
	m.viewGen++
	m.viewSettled = false
	if leaving {
		restoreCmd = m.restorePanel(channelID)
	}
	return tea.Batch(parkCmd, draftCmd, restoreCmd)
}

func (m *Model) openChannelLoadCmd(channelID, via string) tea.Cmd {
	if strings.HasPrefix(channelID, localDMIDPrefix) {
		// No DM with this local-team member yet: create it, then open it.
		return m.openLocalDM(channelID)
	}
	draftCmd := m.enterChannel(channelID, via)
	// Freeze the read/unread boundary for this view, then let renderMessages
	// resolve it to a concrete post. Only when the channel actually has unread
	// messages — otherwise reopening an already-read channel would draw a stale
	// divider at the old LastViewedAt. This is the normal-open path; the jump
	// paths land on a specific post and leave the boundary cleared.
	if isCombinedID(channelID) {
		m.unreadBoundary = m.combinedUnreadBoundary(channelID)
	} else if m.unread[channelID] > 0 {
		for _, mb := range m.members {
			if mb.ChannelId == channelID {
				m.unreadBoundary = mb.LastViewedAt
				break
			}
		}
	}
	if cached := m.loadFromStore(channelID); len(cached) > 0 {
		m.noteOpenCache(channelID, len(cached))
		m.posts = cached
		m.postIdx = len(m.posts) - 1
		m.status = ""
		m.loading = false
		// A normal open lands on the bottom: anchor the newest message to the
		// pane's bottom edge explicitly rather than leaning on the default
		// "keep the selection visible" branch, which anchors a newest message
		// taller than the pane to its *top* (leaving the latest lines off-screen).
		// Skip it when a search/permalink jump is pending so that jump keeps
		// control of the scroll position.
		normalOpen := m.pendingJumpPostID == ""
		// If a search hit queued a jump to a specific post and it's in the
		// cached page, position the cursor on it before painting.
		m.jumpToPendingPost()
		if normalOpen {
			m.anchorMsgSelBottom = true
		}
		m.renderMessages()
		// The transcript is on screen out of the cache, before the network has
		// answered: this is the warm open, and it is what render_ms measures.
		m.recordChannelOpened(channelID)
		// Reconcile the recent window against the server rather than only
		// fetching posts *after* the newest cached one. The cache is not
		// guaranteed contiguous: a message posted while matterbox was
		// offline, followed by a newer message caught live over WebSocket,
		// leaves an interior gap *below* the newest cached post — which a
		// forward-only PostsAfter(newestCached) can never see. fetchRecent
		// pulls the channel's latest page (anchored at "now") so the merge
		// fills any such hole. See fetchRecent / the postsGapFilledMsg merge.
		// syncChannelDeletions runs alongside it to surface any messages removed
		// while we were away (fetchRecent can't — the API omits deleted posts).
		// Snapshot the deletion-sync watermark here, before fetchRecent can
		// persist newer live posts and push it past a missed deletion.
		if isCombinedID(channelID) {
			return tea.Batch(draftCmd, m.fetchRecentCombined(channelID), m.syncCombinedDeletions(channelID))
		}
		deletionSince, _ := m.store.MaxUpdateAt(channelID)
		return tea.Batch(draftCmd, m.fetchRecent(channelID), m.syncChannelDeletions(channelID, deletionSince))
	}
	m.posts = nil
	m.status = "loading messages…"
	m.renderMessages()
	if isCombinedID(channelID) {
		if len(m.combinedMemberIDs(channelID)) == 0 {
			m.status = "no DM or channel of this combined channel found"
			return draftCmd
		}
		// Each member's page merges in as it lands (postsGapFilledMsg), so
		// nothing replaces the others the way postsLoadedMsg would.
		return tea.Batch(draftCmd, m.fetchRecentCombined(channelID))
	}
	return tea.Batch(draftCmd, m.fetchPosts(channelID))
}

// virtualTab is a synthetic tab that owns the whole body instead of showing a
// channel list: Feed, Search, SQL. They sit between the DMs tab and the teams,
// in this order; shown gates an optional one (nil means always present).
type virtualTab struct {
	kind  tabKind
	id    string
	name  string
	shown func(*Model) bool
}

var virtualTabs = []virtualTab{
	{kind: tabFeed, id: feedTeamID, name: "Feed"},
	{kind: tabSearch, id: searchTeamID, name: "Search"},
	{kind: tabSQL, id: sqlTeamID, name: "SQL", shown: func(m *Model) bool { return m.showSQL }},
}

func (t virtualTab) present(m *Model) bool { return t.shown == nil || t.shown(m) }

// numVirtualTabs counts the virtual tabs present in this session. tabAt runs on
// the pointer-motion path, so neither builds a slice.
func (m *Model) numVirtualTabs() int {
	n := 0
	for _, t := range virtualTabs {
		if t.present(m) {
			n++
		}
	}
	return n
}

// onVirtualTab reports whether the active tab is a virtual one — no channel
// list, no transcript, no composer.
func (m *Model) onVirtualTab() bool {
	kind, _, _ := m.tabAt(m.teamIdx)
	return kind != tabTeam && kind != tabDM
}

// tabAt resolves a 0-based tab index into its kind and (for teams) the
// team's ID + display name. Tab order is: DMs (if present), the virtual tabs
// (see virtualTabs), teams in their loaded order.
func (m *Model) tabAt(i int) (kind tabKind, id, name string) {
	if m.hasDMs {
		if i == 0 {
			return tabDM, dmTeamID, "DMs"
		}
		i--
	}
	for _, t := range virtualTabs {
		if !t.present(m) {
			continue
		}
		if i == 0 {
			return t.kind, t.id, t.name
		}
		i--
	}
	if teams := m.tabTeams(); i >= 0 && i < len(teams) {
		return tabTeam, teams[i].Id, displayTeam(teams[i])
	}
	return tabTeam, "", ""
}

// currentTeamID returns the team ID corresponding to the focused tab, or
// the synthetic dmTeamID for the virtual DMs tab.
func (m *Model) currentTeamID() string {
	_, id, _ := m.tabAt(m.teamIdx)
	return id
}

// fallbackTeamID returns a real team the user is a member of, preferring
// the currently-focused tab's team. It exists to satisfy server checks
// that demand a genuine team id even when the action originated in a DM /
// group DM (whose channel has no team of its own). Synthetic tab ids
// (DMs, feed, unread, …) are never returned — the current tab is only
// honoured when it maps to an actual entry in m.teams. Empty only when
// the user belongs to no teams at all.
func (m *Model) fallbackTeamID() string {
	cur := m.currentTeamID()
	for _, t := range m.teams {
		if t.Id == cur {
			return cur
		}
	}
	if len(m.teams) > 0 {
		return m.teams[0].Id
	}
	return ""
}

// visibleChannels returns the channels in the current team, filtered: DMs with
// a deactivated account or hidden by a combined channel are dropped (see
// withoutHiddenDMs), the unread-only sidebar (> Sidebar: show unread
// channels) narrows the list to channels with unread activity plus the open
// one — which stays put while it's read, so the conversation you're in never
// vanishes from the list — and the f filter then matches on the label.
func (m *Model) visibleChannels() []*model.Channel {
	return m.sidebarChannels(m.sidebarUnreadOnly)
}

// sidebarChannels is visibleChannels with the unread-only narrowing under the
// caller's control: tab landing (gotoTab, enter on the tab strip) picks the
// remembered channel from the full bucket even while the sidebar is narrowed,
// otherwise a team whose remembered channel is read would land nowhere.
func (m *Model) sidebarChannels(unreadOnly bool) []*model.Channel {
	all := m.tabChannels(m.currentTeamID())
	if len(m.deactivatedUsers) > 0 || len(m.combined) > 0 {
		all = m.withoutHiddenDMs(all)
	}
	if unreadOnly {
		filtered := make([]*model.Channel, 0, len(all))
		for _, c := range all {
			if unread, mentions := m.channelBadges(c); c.Id == m.openChannelID || unread > 0 || mentions > 0 {
				filtered = append(filtered, c)
			}
		}
		all = filtered
	}
	if m.filterValue == "" {
		return all
	}
	needle := strings.ToLower(m.filterValue)
	out := make([]*model.Channel, 0, len(all))
	for _, c := range all {
		if strings.Contains(strings.ToLower(m.channelLabel(c)), needle) {
			out = append(out, c)
		}
	}
	return out
}

// snapSidebarCursorToOpen points the sidebar cursor at the open channel's row
// in the current visible list, or clamps if it isn't there. Needed whenever
// unread-only mode re-derives the list: toggling it, and on channel open (the
// previous open channel drops out once it's read, shifting the rows above the
// cursor). Paths that compute channelIdx from the unfiltered bucket
// (switchToChannelHomeTeam, tab landing) get corrected here too. The other
// way the narrowed list shrinks — another session reading a channel — is
// caught by renderChannelsPane's clamp.
func (m *Model) snapSidebarCursorToOpen() {
	vis := m.visibleChannels()
	for i, c := range vis {
		if c != nil && c.Id == m.openChannelID {
			m.channelIdx = i
			return
		}
	}
	if m.channelIdx >= len(vis) {
		m.channelIdx = len(vis) - 1
	}
	if m.channelIdx < 0 {
		m.channelIdx = 0
	}
}

// unreadChannels gathers every channel (across all buckets, including
// DMs) with a non-zero unread or mention count, sorted with mentions
// first then alphabetically.
func (m *Model) unreadChannels() []*model.Channel {
	var out []*model.Channel
	for _, list := range m.channels {
		for _, c := range list {
			if m.unread[c.Id] > 0 || m.mentions[c.Id] > 0 {
				out = append(out, c)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		mi, mj := m.mentions[out[i].Id] > 0, m.mentions[out[j].Id] > 0
		if mi != mj {
			return mi
		}
		return strings.ToLower(m.channelLabel(out[i])) < strings.ToLower(m.channelLabel(out[j]))
	})
	return out
}

// switchToChannelHomeTeam navigates the team tabs and channel selection
// to put `ch` in its native bucket (its team, or DMs for direct/group
// channels). Used when the user opens a channel from the virtual Feed
// tab (or the switcher / search) so the messages pane stays in sync with
// isCurrentChannel.
func (m *Model) switchToChannelHomeTeam(ch *model.Channel) {
	targetTeamID := m.homeTabOf(ch)
	for i := 0; i <= m.maxTeamIdx(); i++ {
		_, id, _ := m.tabAt(i)
		if id == targetTeamID {
			m.teamIdx = i
			break
		}
	}
	for i, c := range m.tabChannels(targetTeamID) {
		if c.Id == ch.Id {
			m.channelIdx = i
			m.chanOff = 0
			return
		}
	}
}

// isRestorableTeamID reports whether a team ID names a persistent bucket
// whose last-open channel is worth remembering and restoring. The synthetic
// Search/Feed tabs are computed on the fly, so they're excluded; real teams
// and the DMs bucket qualify.
func isRestorableTeamID(id string) bool {
	switch id {
	case "", searchTeamID, feedTeamID:
		return false
	}
	return true
}

// preferredChannelIdx returns the index in vis of the channel last opened in
// the focused team (from lastChannelByTeam), so switching to a team reopens
// where the user left off. Falls back to 0 when there's no remembered
// channel or it's no longer in the visible list.
func (m Model) preferredChannelIdx(vis []*model.Channel) int {
	id := m.lastChannelByTeam[m.currentTeamID()]
	if id == "" {
		return 0
	}
	for i, c := range vis {
		if c.Id == id {
			return i
		}
	}
	return 0
}

// restoreLastActive attempts to set teamIdx and channelIdx from a
// previous session's persisted state. If the saved team or channel no
// longer exists, the indices are left unchanged and the caller's existing
// clamping logic kicks in. Does nothing for the synthetic Unread tab.
func (m *Model) restoreLastActive() {
	if m.lastActiveChannelID == "" || !isRestorableTeamID(m.lastActiveTeamID) {
		return
	}
	for i := 0; i <= m.maxTeamIdx(); i++ {
		_, id, _ := m.tabAt(i)
		if id == m.lastActiveTeamID {
			m.teamIdx = i
			break
		}
	}
	chList := m.tabChannels(m.lastActiveTeamID)
	for i, c := range chList {
		if c.Id == m.lastActiveChannelID {
			m.channelIdx = i
			m.chanOff = 0
			return
		}
	}
}

// threadTeamID returns the TeamId of the thread's channel (empty for DMs),
// looking it up across every bucket. Returns "" if not found.
func (m Model) threadTeamID() string {
	if m.threadChannelID == "" {
		return ""
	}
	for _, list := range m.channels {
		for _, c := range list {
			if c.Id == m.threadChannelID {
				return c.TeamId
			}
		}
	}
	return ""
}

// dmPartnerID returns the *other* user's id in a direct-message channel —
// the participant who isn't the logged-in user. It returns "" for non-DM
// channels and for the note-to-self DM. DM channel names are "userID1__userID2".
func (m *Model) dmPartnerID(c *model.Channel) string {
	if c == nil || c.Type != model.ChannelTypeDirect {
		return ""
	}
	// DM names are exactly "userID1__userID2". strings.Cut avoids the slice
	// allocation strings.Split would make here — this is called several times
	// per visible row on every View (status, custom status, label, presence
	// dot), so the per-call garbage adds up in the render hot path.
	a, b, ok := strings.Cut(c.Name, "__")
	if !ok {
		return ""
	}
	me := ""
	if m.me != nil {
		me = m.me.Id
	}
	if a != "" && a != me {
		return a
	}
	if b != "" && b != me {
		return b
	}
	return ""
}

// dmPartnerIDs returns the deduped set of DM partner user ids across every
// direct-message channel, for the batched presence fetch/poll.
func (m Model) dmPartnerIDs() []string {
	seen := map[string]struct{}{}
	var ids []string
	for _, c := range m.channels[dmTeamID] {
		id := m.dmPartnerID(c)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	return ids
}

// channelLabel renders the per-row label, resolving DM partner usernames.
func (m *Model) channelLabel(c *model.Channel) string {
	switch c.Type {
	case model.ChannelTypeDirect:
		other := m.dmPartnerID(c)
		if other == "" && m.me != nil {
			return "@" + m.me.Username + " (you)"
		}
		if n, ok := m.userNames[other]; ok && n != "" {
			return "@" + safeterm.Line(n)
		}
		if len(other) > 8 {
			return "@" + other[:8]
		}
		return "@?"
	case model.ChannelTypeGroup:
		if name := m.groupName(c); name != "" {
			return "·" + safeterm.Line(name)
		}
		return "·group"
	case model.ChannelTypePrivate:
		return "🔒" + m.channelName(c)
	case combinedChannelType:
		return "⧉" + safeterm.Line(c.DisplayName)
	case localDMType:
		return localDMLabel(c)
	default:
		return "#" + m.channelName(c)
	}
}

// channelName is a team channel's name as shown: the local name a local team
// gives it, else its display name.
func (m *Model) channelName(c *model.Channel) string {
	if a, ok := m.channelAlias[c.Id]; ok {
		return safeterm.Line(a)
	}
	return displayChannel(c)
}

// channelLabelFX is channelLabel with the name's effect spans marked as
// sentinels, for the two renders that show them — the sidebar rows and the
// messages-pane title (resolved statically there; see resolveStaticLine). It
// only differs from channelLabel for a channel whose display name carries an
// effects payload; DMs never do (their labels are usernames).
func (m *Model) channelLabelFX(c *model.Channel) string {
	if _, aliased := m.channelAlias[c.Id]; aliased || c.Type == model.ChannelTypeDirect || !hasEffectPayload(c.DisplayName) {
		return m.channelLabel(c)
	}
	marked := nameEffectSentinels(safeterm.Line(c.DisplayName))
	switch c.Type {
	case model.ChannelTypeGroup:
		return "·" + marked
	case model.ChannelTypePrivate:
		return "🔒" + marked
	default:
		return "#" + marked
	}
}

// teamName resolves a team id to its display name. DMs / group-DMs carry
// an empty TeamId; those (and ids we don't know) return "". Used by
// channelBreadcrumb to prefix a channel with its team.
func (m Model) teamName(teamID string) string {
	if teamID == "" {
		return ""
	}
	for _, t := range m.teams {
		if t.Id == teamID {
			return displayTeam(t)
		}
	}
	return ""
}

// channelBreadcrumb renders a channel with its team prefix, e.g.
// "Engineering › #general". Direct and group messages have no team, so
// they're prefixed with "DMs" ("DMs › @alice"). Falls back to the bare
// channel label when the team can't be resolved (e.g. a channel from a
// team the user has since left but whose posts are still cached).
func (m Model) channelBreadcrumb(c *model.Channel) string {
	label := m.channelLabel(c)
	switch c.Type {
	case model.ChannelTypeDirect, model.ChannelTypeGroup, combinedChannelType:
		return "DMs › " + label
	}
	if name := m.teamName(c.TeamId); name != "" {
		return name + " › " + label
	}
	return label
}

// bucketChannels splits the channels slice into per-team buckets, sorts
// each bucket, and updates m.hasDMs.
func (m *Model) bucketChannels(chs []*model.Channel) {
	m.channels = map[string][]*model.Channel{}
	for _, c := range chs {
		key := c.TeamId
		if c.Type == model.ChannelTypeDirect || c.Type == model.ChannelTypeGroup || key == "" {
			key = dmTeamID
		}
		m.channels[key] = append(m.channels[key], c)
	}
	for k, list := range m.channels {
		list := list
		if k == dmTeamID {
			// DMs sort by most recently chatted in, newest first;
			// fall back to label for channels with no posts yet.
			m.sortDMs(list)
		} else {
			sort.SliceStable(list, func(i, j int) bool {
				return strings.ToLower(m.channelLabel(list[i])) < strings.ToLower(m.channelLabel(list[j]))
			})
		}
		m.channels[k] = list
	}
	m.pinCombinedChannels()
	_, m.hasDMs = m.channels[dmTeamID]
	m.rebuildLocalTeams()
}

// sortTeamBucket re-orders a team's bucket alphabetically by label, matching
// bucketChannels. Called after a freshly-created channel is spliced in so it
// lands in its sorted position rather than at the end of the sidebar.
func (m *Model) sortTeamBucket(teamID string) {
	list := m.channels[teamID]
	sort.SliceStable(list, func(i, j int) bool {
		return strings.ToLower(m.channelLabel(list[i])) < strings.ToLower(m.channelLabel(list[j]))
	})
	m.rebuildLocalTeams()
}

// adoptChannel takes a channel the user has just gained access to — created it,
// or joined it — into the sidebar and opens it. matterbox has no channel_created
// WebSocket handler, so the row won't exist until it's spliced in here. Returns
// the Cmd batch the caller should hand back to bubbletea; the caller owns the
// status line, which openChannelLoadCmd would otherwise overwrite.
func (m *Model) adoptChannel(ch *model.Channel) tea.Cmd {
	if m.findChannel(ch.Id) == nil {
		m.channels[ch.TeamId] = append(m.channels[ch.TeamId], ch)
		m.sortTeamBucket(ch.TeamId) // rebuilds the local teams too
	}
	m.switchToChannelHomeTeam(ch)
	// A live sidebar filter would otherwise hide the row we just jumped to.
	m.filterValue = ""
	m.filter.SetValue("")
	m.focus = focusInput
	// Reached by creating or joining a channel, both of which are command-palette
	// entries — so "palette", not a navigation route.
	return tea.Batch(m.input.Focus(), m.openChannelLoadCmd(ch.Id, "palette"), m.bumpChannelStat(ch.Id))
}

// sortDMBucket re-orders the DM bucket by most recent activity (newest
// first), matching bucketChannels. Called when a live post bumps a DM's
// LastPostAt so the sidebar stays "recently chatted in" within a session.
func (m *Model) sortDMBucket() {
	list := m.channels[dmTeamID]
	if len(list) >= 2 {
		m.sortDMs(list)
	}
	m.rebuildLocalTeams()
}

// touchChannelActivity bumps a channel's LastPostAt to at least ts and, if
// it's a DM/group, re-sorts the DM bucket so the sidebar reflects the most
// recent conversation. No-op if the channel isn't known locally.
func (m *Model) touchChannelActivity(channelID string, ts int64) {
	c := m.findChannel(channelID)
	if c == nil || ts <= c.LastPostAt {
		return
	}
	c.LastPostAt = ts
	if c.Type != model.ChannelTypeDirect && c.Type != model.ChannelTypeGroup && c.TeamId != "" {
		return
	}
	// Re-sorting shifts what sits under the positional cursor, so pin the
	// cursor to the channel it currently points at across the sort.
	var cursorID string
	if vis := m.visibleChannels(); m.channelIdx >= 0 && m.channelIdx < len(vis) {
		cursorID = vis[m.channelIdx].Id
	}
	m.sortDMBucket()
	if cursorID != "" {
		for i, ch := range m.visibleChannels() {
			if ch.Id == cursorID {
				m.channelIdx = i
				break
			}
		}
	}
}

// applyTeamOrder sorts m.teams to match the user's saved team_order:
// listed teams first in their saved order, every other team appended
// alphabetically. A config entry matches a team by display name or by
// its URL name, case-insensitively, so a hand-edited config stays
// forgiving. The team tabs and the ",1".."9" / [N] shortcuts both follow
// m.teams order, so this is the single place that defines it.
func (m *Model) applyTeamOrder() {
	m.sortByTeamOrder(m.teams)
	if len(m.localTeams) > 0 {
		m.teamTabs = slices.Clone(m.teams)
		for _, lt := range m.localTeams {
			m.teamTabs = append(m.teamTabs, lt.team)
		}
		m.sortByTeamOrder(m.teamTabs)
		m.rebuildLocalTeams()
	}
}

// sortByTeamOrder sorts teams by team_order (see applyTeamOrder).
func (m *Model) sortByTeamOrder(teams []*model.Team) {
	if len(teams) < 2 {
		return
	}
	rank := make(map[string]int, len(m.teamOrder))
	for i, name := range m.teamOrder {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" {
			continue
		}
		if _, dup := rank[key]; !dup {
			rank[key] = i
		}
	}
	teamRank := func(t *model.Team) (int, bool) {
		if r, ok := rank[strings.ToLower(displayTeam(t))]; ok {
			return r, true
		}
		if r, ok := rank[strings.ToLower(t.Name)]; ok {
			return r, true
		}
		return 0, false
	}
	sort.SliceStable(teams, func(i, j int) bool {
		ri, oki := teamRank(teams[i])
		rj, okj := teamRank(teams[j])
		if oki != okj {
			return oki // listed teams sort before unlisted ones
		}
		if oki && ri != rj {
			return ri < rj
		}
		return strings.ToLower(displayTeam(teams[i])) < strings.ToLower(displayTeam(teams[j]))
	})
}

// firstTeamTabIdx returns the tab index of the leftmost real team, or -1
// if the user belongs to no teams. Real teams are the trailing tabs (after
// the synthetic DMs/Feed/Search tabs), so this is where the [N] /
// ",N" numbering begins.
func (m *Model) firstTeamTabIdx() int {
	for i := 0; i <= m.maxTeamIdx(); i++ {
		if kind, _, _ := m.tabAt(i); kind == tabTeam {
			return i
		}
	}
	return -1
}

// moveTeam swaps the team under the active tab with its neighbour `dir`
// steps away (dir is -1 for left, +1 for right) within m.teams, keeping
// that team selected. It returns true when a swap happened — i.e. the
// active tab is a team and there is a neighbouring team to swap with (it
// never moves a team into the synthetic-tab region). Callers persist the
// new order on a true result.
func (m *Model) moveTeam(dir int) bool {
	base := m.firstTeamTabIdx()
	if base < 0 {
		return false
	}
	teams := m.tabTeams()
	pos := m.teamIdx - base
	if pos < 0 || pos >= len(teams) {
		return false // active tab is a synthetic tab, not a team
	}
	np := pos + dir
	if np < 0 || np >= len(teams) {
		return false
	}
	teams[pos], teams[np] = teams[np], teams[pos]
	m.teamIdx = base + np
	m.teamOrder = m.currentTeamOrder()
	return true
}

// currentTeamOrder snapshots m.teams' URL names in their current
// left-to-right order, the form persisted to config.yaml. The URL name is
// unique and stable, unlike the display name (which can collide or
// change); applyTeamOrder still accepts either when reading back.
func (m *Model) currentTeamOrder() []string {
	teams := m.tabTeams()
	out := make([]string, 0, len(teams))
	for _, t := range teams {
		out = append(out, teamKey(t))
	}
	return out
}

// teamKey is the stable identifier persisted in team_order: the team's
// URL name, falling back to the display name if (unexpectedly) unset.
func teamKey(t *model.Team) string {
	if t.Name != "" {
		return t.Name
	}
	return displayTeam(t)
}

// persistTeamOrder writes the current team_order to config.yaml on a
// worker goroutine. Best-effort: a failed write only loses the reorder,
// so the error is swallowed (mirrors persistPosts).
func (m Model) persistTeamOrder() tea.Cmd {
	order := append([]string(nil), m.teamOrder...)
	return func() tea.Msg {
		_ = config.SaveTeamOrder(order)
		return nil
	}
}

func displayTeam(t *model.Team) string {
	if t.DisplayName != "" {
		return safeterm.Line(t.DisplayName)
	}
	return safeterm.Line(t.Name)
}

func displayChannel(c *model.Channel) string {
	if c.DisplayName != "" {
		// A renamed channel can carry a text-effects payload in its display
		// name; every plain-text consumer (filter, switcher, breadcrumbs,
		// palette entries) wants only the visible runes. The styled render is
		// channelLabelFX's job.
		return safeterm.Line(hidden.Strip(c.DisplayName))
	}
	return safeterm.Line(c.Name)
}
