package ui

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/mm"
)

// switcherCommand is a > command listed inside the ctrl+k modal when
// the user types ">" as the first character of the query. Each command
// optionally prompts for a single argument before running.
type switcherCommand struct {
	name string
	// tid is the stable id this command is counted under. Separate from name
	// because several names interpolate a channel ("Mute #incidents") and a
	// channel name must never leave the machine — and because a display name is
	// free to be reworded without orphaning the metric behind it. See
	// telemetry.PaletteIDs.
	tid            string
	desc           string
	argPrompt      string // non-empty → switcher swaps to a captive arg input
	argPlaceholder string
	// userArgs makes the arg prompt complete "@a, @b" usernames as you type.
	userArgs bool
	// run is invoked after the argument is collected. arg == "" when the
	// command has no argPrompt. The command may mutate the model via the
	// pointer and return a Cmd for any async work.
	run func(m *Model, arg string) tea.Cmd
}

// builtinCommands returns the registered > commands in display order.
func builtinCommands() []switcherCommand {
	return []switcherCommand{
		{
			name: "Summarize recent messages",
			tid:  "summarize",
			desc: "summarize this channel (or the unread feed) with a local LLM",
			// No argPrompt: the command opens its own duration picker (or, on
			// the Feed tab, summarizes all unread messages straight away).
			run: runSummarize,
		},
		{
			name: "Create channel",
			tid:  "create_channel",
			desc: "make a new public or private channel on one of your teams",
			// No argPrompt: the command opens its own form modal.
			run: runCreateChannel,
		},
		{
			name: "Join a channel",
			tid:  "join_channel",
			desc: "browse the public channels you're not in yet",
			// No argPrompt: the command opens its own browse-and-filter list.
			run: runJoinChannel,
		},
		{
			name:           "Start group DM",
			tid:            "start_group_dm",
			desc:           "open (creating if new) a group DM with the people you name",
			argPrompt:      "users: ",
			argPlaceholder: "type a name  (2–7 people)",
			userArgs:       true,
			run:            runStartGroupDM,
		},
		{
			name: "Keys",
			tid:  "keys",
			desc: "keyboard shortcuts cheatsheet (your effective bindings)",
			run:  runShowKeys,
		},
		{
			name: "Saved messages",
			tid:  "saved_messages",
			desc: "browse your saved messages (enter opens, d unsaves)",
			run:  runOpenSavedMessages,
		},
		{
			name: "Message stats",
			tid:  "message_stats",
			desc: "your most active channels in the last 7 days, from the local cache",
			run:  runMessageStats,
		},
		{
			name: "Copy link to message",
			tid:  "copy_message_link",
			desc: "permalink to the selected message, for pasting elsewhere",
			run:  runCopyMessageLink,
		},
		{
			name: "Copy link to channel",
			tid:  "copy_channel_link",
			desc: "web link to the open channel, for pasting elsewhere",
			run:  runCopyChannelLink,
		},
		{
			name: "Status: online",
			tid:  "status_online",
			desc: "set your presence to online",
			run:  runSetPresence(model.StatusOnline),
		},
		{
			name: "Status: away",
			tid:  "status_away",
			desc: "set your presence to away",
			run:  runSetPresence(model.StatusAway),
		},
		{
			name: "Status: dnd (do not disturb)",
			tid:  "status_dnd",
			desc: "set your presence to do not disturb",
			run:  runSetPresence(model.StatusDnd),
		},
		{
			name: "Status: offline",
			tid:  "status_offline",
			desc: "appear offline to others",
			run:  runSetPresence(model.StatusOffline),
		},
		{
			name:           "Set custom status",
			tid:            "status_custom_set",
			desc:           "emoji + text shown next to your name",
			argPrompt:      "custom status: ",
			argPlaceholder: ":palm_tree: on vacation  (empty clears)",
			run:            runSetCustomStatus,
		},
		{
			name: "Clear custom status",
			tid:  "status_custom_clear",
			desc: "remove your custom status emoji + text",
			run:  runClearCustomStatus,
		},
		{
			name:           "Image click on thumbnail",
			tid:            "image_click",
			desc:           "what a mouse click on an inline thumbnail does (needs image_thumbnails: auto)",
			argPrompt:      "action: ",
			argPlaceholder: "preview | open | download | off",
			run:            runSetImageClick,
		},
		{
			name:           "Index channel",
			tid:            "index_channel",
			desc:           "cache N days of history to the local DB",
			argPrompt:      "days: ",
			argPlaceholder: "30",
			run:            runIndexChannel,
		},
		{
			name:           "Typing animation",
			tid:            "typing_animation",
			desc:           "fake live-typing a message via a stream of edits (socket test)",
			argPrompt:      "message: ",
			argPlaceholder: "hello world",
			run:            runTypingAnimation,
		},
		{
			name: "Gorillas",
			tid:  "gorillas",
			desc: "play the QBasic artillery classic against someone, inside a post",
			run:  runGorillas,
		},
		{
			name: "Gorillas (hotseat)",
			tid:  "gorillas_hotseat",
			desc: "play both sides yourself — the post still streams, so others can watch",
			run:  runGorillasSolo,
		},
		{
			name: "Achtung, die Kurve",
			tid:  "kurve",
			desc: "race snaking curves against up to five others — last one alive wins — inside a post",
			run:  runKurve,
		},
		{
			name: "Achtung, die Kurve (hotseat)",
			tid:  "kurve_hotseat",
			desc: "steer both curves yourself — the post still streams, so others can watch",
			run:  runKurveSolo,
		},
		{
			name: "Rejoin game",
			tid:  "rejoin_game",
			desc: "step back into a Gorillas or Kurve game you closed, as the player you were",
			run:  runRejoin,
		},
		{
			name: "Debug: key inspector",
			tid:  "debug_key_inspector",
			desc: "echo the raw key events the terminal sends (diagnose option/ctrl/shift+arrow)",
			run:  runKeyDebug,
		},
		{
			name: "Debug: Copy message ID",
			tid:  "debug_copy_message_id",
			desc: "copy the ID of the currently selected message to the clipboard",
			run:  runCopyMessageID,
		},
		{
			name: "Debug: Copy channel ID",
			tid:  "debug_copy_channel_id",
			desc: "copy the ID of the currently open channel to the clipboard",
			run:  runCopyChannelID,
		},
	}
}

// runKeyDebug opens the key-inspector popup (see keydebug.go), which echoes the
// decoded key events the terminal delivers — useful for diagnosing why a
// modifier+arrow binding (e.g. nav_modifier: alt) never fires: you can see
// whether option+arrow arrives as "alt+up", as a bare "up", or not at all.
func runKeyDebug(m *Model, _ string) tea.Cmd {
	m.openKeyDebug()
	return nil
}

// runCopyMessageID copies the ID of the currently selected post to the
// system clipboard (see selectedPost for what "selected" means).
func runCopyMessageID(m *Model, _ string) tea.Cmd {
	p := m.selectedPost()
	if p == nil {
		m.status = "no message selected"
		return nil
	}
	return m.copyText(p.Id, "message ID")
}

// runCopyMessageLink copies a shareable permalink to the selected message
// (see selectedPost). Clicking it in another matterbox opens the message
// in-app; anywhere else it opens the web client.
func runCopyMessageLink(m *Model, _ string) tea.Cmd {
	p := m.selectedPost()
	if p == nil {
		m.status = "no message selected"
		return nil
	}
	link := m.messageLink(p)
	if link == "" {
		m.status = "message link: set server_url in your config"
		return nil
	}
	return m.copyText(link, "message link")
}

// runCopyChannelLink copies a web link to the currently open channel.
func runCopyChannelLink(m *Model, _ string) tea.Cmd {
	c := m.findChannel(m.openChannelID)
	if c == nil || isCombined(c) {
		m.status = "no channel open"
		return nil
	}
	link := m.channelLink(c)
	if link == "" {
		m.status = "channel link: set server_url in your config"
		return nil
	}
	return m.copyText(link, "channel link")
}

// selectedPost returns the message the selection bar is on: the thread reply
// when the thread pane has focus, the channel post when the message pane
// does, and nil otherwise. It follows focus on purpose — the selection bar is
// drawn only in the pane keys reach (see selBarWanted), so from the composer
// or a synthetic tab there is no visible selection to act on, and commands
// say "no message selected" rather than touch a message the user can't see.
func (m *Model) selectedPost() *model.Post {
	switch m.focus {
	case focusThread:
		if m.threadIdx >= 0 && m.threadIdx < len(m.threadPosts) {
			return m.threadPosts[m.threadIdx]
		}
	case focusMessages:
		if m.postIdx >= 0 && m.postIdx < len(m.posts) {
			return m.posts[m.postIdx]
		}
	}
	return nil
}

// runCopyChannelID copies the ID of the currently open channel to the
// system clipboard. If no channel is open (e.g. Feed/Search tab), it shows
// a status message instead.
func runCopyChannelID(m *Model, _ string) tea.Cmd {
	if m.openChannelID == "" {
		m.status = "no channel open"
		return nil
	}
	return m.copyText(m.openChannelID, "channel ID")
}

// runShowKeys opens the keyboard cheatsheet popup (see cheatsheet.go). The
// switcher has already closed itself, so this just raises the popup.
func runShowKeys(m *Model, _ string) tea.Cmd {
	m.openKeysSheet()
	return nil
}

// groupDMResolvedMsg carries the result of resolving a user list into a DM /
// group-DM channel (ch is nil when err is set). message, when non-empty, is sent
// to the channel after it's opened — used by the /dm slash command's trailing
// text; the ">" palette and info-panel callers leave it empty.
type groupDMResolvedMsg struct {
	ch      *model.Channel
	err     error
	message string
}

// runStartGroupDM resolves the comma-separated @usernames the user typed into
// a DM (one other) or group-DM (2–7 others) channel, creating it on the
// server if it doesn't exist yet. Resolution touches the network, so it runs
// in the returned Cmd; applyGroupDMResolved then switches to the channel.
func runStartGroupDM(m *Model, arg string) tea.Cmd {
	spec := strings.TrimSpace(arg)
	if spec == "" {
		m.status = "group DM: name at least one user (e.g. @alice, @bob)"
		return nil
	}
	if m.me == nil {
		m.status = "group DM: user not loaded yet"
		return nil
	}
	m.status = "opening group DM…"
	client, ctx, meID := m.client, m.ctx, m.me.Id
	return func() tea.Msg {
		ch, err := mm.ResolveRecipients(ctx, client, meID, spec)
		return groupDMResolvedMsg{ch: ch, err: err}
	}
}

// applyGroupDMResolved switches to the channel produced by "Start group DM".
// A freshly-created group DM isn't in the sidebar yet (matterbox has no
// WebSocket handler for channel-added events), so it's inserted into the DM
// bucket before the jump so the row is selectable. The composer takes focus,
// matching the switcher's "jump there and start typing" behaviour.
func (m Model) applyGroupDMResolved(msg groupDMResolvedMsg) (tea.Model, tea.Cmd) {
	m.recordFeature("group_dm", "palette", noLatency, 0, msg.err)
	if msg.err != nil {
		m.status = "group DM: " + msg.err.Error()
		return m, nil
	}
	ch := msg.ch
	if m.findChannel(ch.Id) == nil {
		m.channels[dmTeamID] = append(m.channels[dmTeamID], ch)
		m.hasDMs = true
		m.sortDMBucket()
	}
	m.switchToChannelHomeTeam(ch)
	m.filterValue = ""
	m.filter.SetValue("")
	m.focus = focusInput
	m.status = ""
	// openChannelLoadCmd sets m.openChannelID synchronously, so a trailing /dm
	// message targets the freshly-opened channel.
	cmds := []tea.Cmd{m.input.Focus(), m.openChannelLoadCmd(ch.Id, "dm_jump"), m.bumpChannelStat(ch.Id)}
	if msg.message != "" {
		cmds = append(cmds, m.sendMessage(ch.Id, "", msg.message, nil))
	}
	return m, tea.Batch(cmds...)
}

func runIndexChannel(m *Model, arg string) tea.Cmd {
	days, err := strconv.Atoi(strings.TrimSpace(arg))
	if err != nil || days <= 0 {
		m.status = "indexer: needs a positive number of days"
		return nil
	}
	channelID, label := m.indexTargetChannel()
	if channelID == "" {
		m.status = "indexer: no channel selected"
		return nil
	}
	return m.startIndexer(channelID, label, days)
}

// runSetPresence returns a command runner that sets the user's own
// presence. The footer dot is updated optimistically; the server's
// status_change WS event confirms (or corrects) shortly after.
func runSetPresence(status string) func(*Model, string) tea.Cmd {
	return func(m *Model, _ string) tea.Cmd {
		if m.me == nil {
			m.status = "status: user not loaded yet"
			return nil
		}
		m.statuses[m.me.Id] = status
		m.status = "presence → " + status
		id := m.me.Id
		client, ctx := m.client, m.ctx
		return func() tea.Msg {
			if err := client.UpdateStatus(ctx, id, status); err != nil {
				return errMsg{err}
			}
			return nil
		}
	}
}

// parseCustomStatusArg splits an optional leading :shortcode: emoji off
// the custom-status text. No emoji prefix falls back to speech_balloon,
// matching the web app's default.
func parseCustomStatusArg(arg string) (emojiName, text string) {
	if strings.HasPrefix(arg, ":") {
		if end := strings.Index(arg[1:], ":"); end > 0 {
			return arg[1 : end+1], strings.TrimSpace(arg[end+2:])
		}
	}
	return "speech_balloon", arg
}

func runSetCustomStatus(m *Model, arg string) tea.Cmd {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return runClearCustomStatus(m, "")
	}
	if m.me == nil {
		m.status = "status: user not loaded yet"
		return nil
	}
	emojiName, text := parseCustomStatusArg(arg)
	cs := model.CustomStatus{Emoji: emojiName, Text: text}
	m.customStatuses[m.me.Id] = cs
	m.status = "custom status: " + strings.TrimSpace(m.renderEmojiGlyph(emojiName)+" "+text)
	id := m.me.Id
	client, ctx := m.client, m.ctx
	return m.reportFeature("custom_status", "palette", func() tea.Msg {
		if err := client.UpdateCustomStatus(ctx, id, &cs); err != nil {
			return errMsg{err}
		}
		return nil
	})
}

func runClearCustomStatus(m *Model, _ string) tea.Cmd {
	if m.me == nil {
		m.status = "status: user not loaded yet"
		return nil
	}
	delete(m.customStatuses, m.me.Id)
	m.status = "custom status cleared"
	id := m.me.Id
	client, ctx := m.client, m.ctx
	return m.reportFeature("custom_status", "palette", func() tea.Msg {
		if err := client.ClearCustomStatus(ctx, id); err != nil {
			return errMsg{err}
		}
		return nil
	})
}

// muteCommand returns the mute/unmute toggle for the channel that was open
// when the switcher was raised, plus whether one applies (there's nothing to
// mute on the Feed/Search tabs). The label and action flip with the channel's
// current mute state.
func (m Model) muteCommand() (switcherCommand, bool) {
	c := m.findChannel(m.openChannelID)
	if c == nil || isCombined(c) {
		return switcherCommand{}, false
	}
	label := m.channelLabel(c)
	if m.channelMuted(c.Id) {
		return switcherCommand{
			name: "Unmute " + label,
			tid:  "channel_unmute",
			desc: "restore notifications and let it back into the unread feed",
			run:  runSetMuted(c.Id, false),
		}, true
	}
	return switcherCommand{
		name: "Mute " + label,
		tid:  "channel_mute",
		desc: "silence notifications and hide it from the unread feed",
		run:  runSetMuted(c.Id, true),
	}, true
}

// feedMutedCommand returns the "show/hide muted channels in the feed" toggle,
// plus whether it applies — it only does on the Feed tab, where it has
// something to change. Mirrors the M key; the label states the direction.
func (m Model) feedMutedCommand() (switcherCommand, bool) {
	if !m.onFeedTab() {
		return switcherCommand{}, false
	}
	if m.feed.showMuted {
		return switcherCommand{
			name: "Feed: hide muted channels",
			tid:  "feed_hide_muted",
			desc: "drop muted channels back out of the unread feed",
			run: func(m *Model, _ string) tea.Cmd {
				m.recordFeedAction("toggle_muted", "palette")
				return m.toggleFeedMuted()
			},
		}, true
	}
	return switcherCommand{
		name: "Feed: show muted channels",
		tid:  "feed_show_muted",
		desc: "include unread messages from muted channels in the feed",
		run: func(m *Model, _ string) tea.Cmd {
			m.recordFeedAction("toggle_muted", "palette")
			return m.toggleFeedMuted()
		},
	}, true
}

// feedMarkAllCommand returns the "mark every unread channel in the feed read"
// action, plus whether it applies — it only does on the Feed tab with bubbles
// on it. Mirrors the A key and the title row's button; the label carries the
// count so the palette says how much it is about to clear.
func (m Model) feedMarkAllCommand() (switcherCommand, bool) {
	if !m.onFeedTab() || len(m.feed.entries) == 0 {
		return switcherCommand{}, false
	}
	return switcherCommand{
		name: "Feed: mark all read (" + plural(len(m.feed.entries), "channel", "channels") + ")",
		tid:  "feed_mark_all_read",
		desc: "clear the unread state of every channel the feed is showing",
		run: func(m *Model, _ string) tea.Cmd {
			m.recordFeedAction("mark_all_read", "palette")
			return m.markAllFeedRead()
		},
	}, true
}

// runSetMuted returns a runner that mutes/unmutes the given channel for the
// current user. The cached member flips optimistically so the feed filter and
// the command label update immediately; the server patch follows async.
func runSetMuted(channelID string, muted bool) func(*Model, string) tea.Cmd {
	return func(m *Model, _ string) tea.Cmd {
		if m.me == nil {
			m.status = "mute: user not loaded yet"
			return nil
		}
		m.setChannelMutedLocal(channelID, muted)
		label := channelID
		if c := m.findChannel(channelID); c != nil {
			label = m.channelLabel(c)
		}
		if muted {
			m.status = "muted " + label
		} else {
			m.status = "unmuted " + label
		}
		userID := m.me.Id
		client, ctx := m.client, m.ctx
		return func() tea.Msg {
			if err := client.SetChannelMuted(ctx, userID, channelID, muted); err != nil {
				return errMsg{err}
			}
			return nil
		}
	}
}

// setChannelMutedLocal flips the cached member's mute state so the feed filter
// (channelMuted) and the command label reflect the change before the server
// confirms. No-op when the channel has no cached member row.
func (m *Model) setChannelMutedLocal(channelID string, muted bool) {
	level := model.ChannelMarkUnreadAll
	if muted {
		level = model.ChannelMarkUnreadMention
	}
	for i := range m.members {
		if m.members[i].ChannelId != channelID {
			continue
		}
		if m.members[i].NotifyProps == nil {
			m.members[i].NotifyProps = model.StringMap{}
		}
		m.members[i].NotifyProps[model.MarkUnreadNotifyProp] = level
		// Keep the derived muted set (channelMuted's O(1) source) in step with
		// the member we just flipped.
		if m.mutedChannels == nil {
			m.mutedChannels = map[string]bool{}
		}
		if muted {
			m.mutedChannels[channelID] = true
		} else {
			delete(m.mutedChannels, channelID)
		}
		return
	}
}

// inCommandMode reports whether the switcher value has the > prefix.
func (m Model) inCommandMode() bool {
	return strings.HasPrefix(m.switcher.Value(), ">")
}

// inCommandArgMode reports whether the switcher is awaiting a captive
// argument for a previously-selected command.
func (m Model) inCommandArgMode() bool {
	return m.switcherCmdPending != nil
}

// commandQuery returns the filter substring after ">" (trimmed of
// surrounding whitespace).
func (m Model) commandQuery() string {
	v := m.switcher.Value()
	if !strings.HasPrefix(v, ">") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(v, ">"))
}

// allCommands is the full ordered command list for the current context: the
// static builtins plus any channel-specific commands (the mute toggle, adding
// members, editing/archiving/leaving the channel) that only apply when a
// channel is open. Those are clustered next to Summarize at the top, since they
// all act on the currently-open channel.
func (m Model) allCommands() []switcherCommand {
	base := builtinCommands()
	var contextual []switcherCommand
	if mute, ok := m.muteCommand(); ok {
		contextual = append(contextual, mute)
	}
	if pins, ok := m.pinCommands(); ok {
		contextual = append(contextual, pins...)
		contextual = append(contextual, m.saveCommand())
	}
	if follow, ok := m.followThreadCommand(); ok {
		contextual = append(contextual, follow)
	}
	if tmpl, ok := m.templateCommands(); ok {
		contextual = append(contextual, tmpl...)
	}
	if kao, ok := m.kaomojiCommand(); ok {
		contextual = append(contextual, kao)
	}
	if unread, ok := m.markUnreadCommand(); ok {
		contextual = append(contextual, unread)
	}
	if prof, ok := m.viewProfileCommand(); ok {
		contextual = append(contextual, prof)
	}
	if sidebar, ok := m.sidebarUnreadCommand(); ok {
		contextual = append(contextual, sidebar, m.toggleSidebarCommand())
	}
	if feedMarkAll, ok := m.feedMarkAllCommand(); ok {
		contextual = append(contextual, feedMarkAll)
	}
	if feedMuted, ok := m.feedMutedCommand(); ok {
		contextual = append(contextual, feedMuted)
	}
	if add, ok := m.addMembersCommand(); ok {
		contextual = append(contextual, add)
	}
	if edits, ok := m.editChannelCommands(); ok {
		contextual = append(contextual, edits...)
	}
	if name, ok := m.groupNameCommand(); ok {
		contextual = append(contextual, name)
	}
	if actions, ok := m.channelActionCommands(); ok {
		contextual = append(contextual, actions...)
	}
	if len(contextual) == 0 {
		return base
	}
	out := make([]switcherCommand, 0, len(base)+len(contextual))
	if len(base) > 0 {
		out = append(out, base[0]) // Summarize stays first
	}
	out = append(out, contextual...)
	if len(base) > 1 {
		out = append(out, base[1:]...)
	}
	return out
}

// commandResults returns commands matching the current query, in their
// registered order. Empty query lists everything.
func (m Model) commandResults() []switcherCommand {
	all := m.allCommands()
	q := strings.ToLower(m.commandQuery())
	if q == "" {
		return all
	}
	out := make([]switcherCommand, 0, len(all))
	for _, c := range all {
		if strings.Contains(strings.ToLower(c.name), q) {
			out = append(out, c)
		}
	}
	return out
}

// sidebarUnreadCommand returns the unread-only sidebar toggle, plus whether
// it applies — it only does on a team/DM tab, where the channel list exists.
// The label states the direction, like the feed's muted toggle.
func (m *Model) sidebarUnreadCommand() (switcherCommand, bool) {
	if m.onVirtualTab() {
		return switcherCommand{}, false
	}
	if m.sidebarUnreadOnly {
		return switcherCommand{
			name: "Sidebar: show all channels",
			tid:  "sidebar_all_channels",
			desc: "return the sidebar to the full channel list",
			run:  func(m *Model, _ string) tea.Cmd { return m.setSidebarUnreadOnly(false) },
		}, true
	}
	return switcherCommand{
		name: "Sidebar: show unread channels",
		tid:  "sidebar_unread_channels",
		desc: "narrow the sidebar to channels with unread activity (plus the open one)",
		run:  func(m *Model, _ string) tea.Cmd { return m.setSidebarUnreadOnly(true) },
	}, true
}

// setSidebarUnreadOnly flips the sidebar mode and re-points the cursor at the
// open channel — its row moves as the list is filtered or restored.
func (m *Model) setSidebarUnreadOnly(on bool) tea.Cmd {
	m.sidebarUnreadOnly = on
	m.chanOff = 0
	m.snapSidebarCursorToOpen()
	if on {
		m.status = "sidebar: unread channels only"
	} else {
		m.status = "sidebar: all channels"
	}
	return nil
}

// toggleSidebarCommand is the palette's twin of the toggle_sidebar key. Offered
// alongside sidebarUnreadCommand, so only where there is a sidebar.
func (m *Model) toggleSidebarCommand() switcherCommand {
	desc := "hide the channel list"
	if m.sidebarHidden {
		desc = "show the channel list"
	}
	if k := helpKey(m.keys.ToggleSidebar); k != "" {
		desc += " (" + k + ")"
	}
	return switcherCommand{
		name: "Toggle sidebar",
		tid:  "sidebar_toggle",
		desc: desc,
		run:  func(m *Model, _ string) tea.Cmd { return m.setSidebarHidden(!m.sidebarHidden) },
	}
}

// sidebarWidth is the columns the sidebar takes up on a channel view: none
// while it is hidden.
func (m *Model) sidebarWidth() int {
	if m.sidebarHidden {
		return 0
	}
	return channelsWidth
}

// setSidebarHidden shows or hides the sidebar and re-flows the panes into the
// width that leaves. Hiding drops a filter in progress: its input is part of
// the sidebar, and would otherwise keep taking keys unseen.
func (m *Model) setSidebarHidden(hidden bool) tea.Cmd {
	m.sidebarHidden = hidden
	if hidden && (m.filterMode || m.filterValue != "") {
		m.filterMode = false
		m.filterValue = ""
		m.filter.SetValue("")
		m.filter.Blur()
		m.chanOff = 0
		m.snapSidebarCursorToOpen()
	}
	m.clearTextSel() // its line numbers belong to the old wrap width
	m.resizeMessagesViewport()
	return nil
}

// indexTargetChannel returns the channel ID and label of the currently-
// focused channel (i.e. the one open when ctrl+k was pressed).
func (m Model) indexTargetChannel() (string, string) {
	c := m.findChannel(m.openChannelID)
	if c == nil || isCombined(c) {
		return "", ""
	}
	return c.Id, m.channelLabel(c)
}

// enterCommandArgMode transitions the switcher from the command list to
// a captive arg-prompt for the selected command. Caller is responsible
// for resetting switcherIdx.
func (m *Model) enterCommandArgMode(cmd switcherCommand) {
	cp := cmd // capture local copy so the pointer stays stable
	m.switcherCmdPending = &cp
	m.switcher.SetValue("")
	m.switcher.Prompt = cmd.argPrompt
	m.switcher.Placeholder = cmd.argPlaceholder
	m.switcherIdx = 0
}

// leaveCommandArgMode returns from the arg-prompt back to the command
// list, restoring the ">" prefix so the same modal shows the commands.
func (m *Model) leaveCommandArgMode() {
	m.switcherCmdPending = nil
	m.switcher.Prompt = ""
	m.switcher.Placeholder = "switch to channel or > for commands…"
	m.switcher.SetValue(">")
	m.switcherIdx = 0
}

// syncSwitcherPrompt keeps the textinput's prompt in sync with the
// current mode so the visible characters are exactly what the user
// typed (no double-"> " when in command mode).
func (m *Model) syncSwitcherPrompt() {
	if m.switcherCmdPending != nil {
		return // captive arg-prompt owns the prompt
	}
	if strings.HasPrefix(m.switcher.Value(), ">") {
		m.switcher.Prompt = ""
	} else {
		m.switcher.Prompt = "> "
	}
}
