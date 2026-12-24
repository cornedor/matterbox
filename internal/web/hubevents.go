package web

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/mm"
	"matterbox/internal/safeterm"
	"matterbox/internal/store"
)

// handle folds one Mattermost event into the state and the message cache, and
// passes it on to the browsers.
func (h *hub) handle(ctx context.Context, ev *model.WebSocketEvent) {
	switch ev.EventType() {
	case model.WebsocketEventPosted:
		h.onPosted(ctx, ev)
	case model.WebsocketEventEphemeralMessage:
		h.onEphemeral(ctx, ev)
	case model.WebsocketEventPostEdited:
		h.onEdited(ctx, ev)
	case model.WebsocketEventPostDeleted:
		h.onDeleted(ctx, ev)
	case model.WebsocketEventReactionAdded, model.WebsocketEventReactionRemoved:
		h.onReaction(ctx, ev)
	case model.WebsocketEventTyping:
		h.onTyping(ctx, ev)
	case model.WebsocketEventStatusChange:
		h.onStatus(ev)
	case model.WebsocketEventUserUpdated:
		h.onUserUpdated(ev)
	case model.WebsocketEventMultipleChannelsViewed:
		h.onViewed(ev)
	case model.WebsocketEventPostUnread:
		h.onPostUnread(ev)
	case model.WebsocketEventChannelMemberUpdated:
		h.onMemberUpdated(ev)
	case model.WebsocketEventChannelUpdated:
		h.onChannelUpdated(ev)
	case model.WebsocketEventChannelDeleted:
		h.drop(dataString(ev, "channel_id"))
	case model.WebsocketEventUserRemoved:
		// The copy sent to the removed user names the channel, the one sent to
		// the channel names the user.
		if dataString(ev, "channel_id") != "" || dataString(ev, "user_id") == h.self().Id {
			h.scheduleReload()
		}
	case model.WebsocketEventUserAdded:
		if dataString(ev, "user_id") == h.self().Id {
			h.scheduleReload()
		}
	case model.WebsocketEventDirectAdded, model.WebsocketEventGroupAdded, model.WebsocketEventAddedToTeam,
		model.WebsocketEventLeaveTeam, model.WebsocketEventChannelRestored, model.WebsocketEventChannelConverted,
		model.WebsocketEventUpdateTeam, model.WebsocketEventDeleteTeam, model.WebsocketEventRestoreTeam:
		h.scheduleReload()
	case model.WebsocketEventOpenDialog:
		h.onDialog(ev)
	case model.WebsocketEventPreferencesChanged:
		h.onPreferences(ev, true)
	case model.WebsocketEventPreferencesDeleted:
		h.onPreferences(ev, false)
	case model.WebsocketEventDraftCreated, model.WebsocketEventDraftUpdated:
		h.onDraft(ev, false)
	case model.WebsocketEventDraftDeleted:
		h.onDraft(ev, true)
	case model.WebsocketEventThreadFollowChanged:
		following, _ := ev.GetData()["state"].(bool)
		h.out.send("follow", map[string]any{"root_id": dataString(ev, "thread_id"), "following": following})
	case model.WebsocketEventEmojiAdded:
		h.s.render.forgetEmoji()
	}
}

func dataString(ev *model.WebSocketEvent, key string) string {
	s, _ := ev.GetData()[key].(string)
	return s
}

// decode reads an event field Mattermost sends as a JSON string (or, from some
// plugins, as the object itself).
func decode[T any](ev *model.WebSocketEvent, key string) (T, bool) {
	var v T
	raw := ev.GetData()[key]
	switch x := raw.(type) {
	case nil:
		return v, false
	case string:
		return v, json.Unmarshal([]byte(x), &v) == nil
	default:
		b, err := json.Marshal(x)
		return v, err == nil && json.Unmarshal(b, &v) == nil
	}
}

func eventPost(ev *model.WebSocketEvent) *model.Post {
	p, ok := decode[*model.Post](ev, "post")
	if !ok || p == nil || p.Id == "" {
		return nil
	}
	return p
}

func (h *hub) cache(posts ...*model.Post) {
	if h.s.store == nil {
		return
	}
	kept := slices.DeleteFunc(slices.Clone(posts), func(p *model.Post) bool { return p.Type == model.PostTypeEphemeral })
	first := map[string]int64{}
	for _, p := range kept {
		if h.cachedTo(p.ChannelId) == 0 {
			first[p.ChannelId] = max(first[p.ChannelId], p.UpdateAt)
		}
	}
	h.mu.Lock()
	for id, at := range first { // nothing was kept of it: from here on it has to be
		h.since[id] = max(h.since[id], at)
	}
	h.mu.Unlock()
	if err := h.s.store.UpsertMany(kept); err != nil {
		h.s.log.Warn("cache messages", "count", len(kept), "error", err)
	}
}

func (h *hub) onPosted(ctx context.Context, ev *model.WebSocketEvent) {
	p := eventPost(ev)
	if p == nil {
		return
	}
	h.fillFiles(ctx, p)
	h.sweep(ctx, p.ChannelId)
	h.cache(p)
	mentioned, _ := decode[[]string](ev, "mentions")

	h.mu.Lock()
	ch := h.channels[p.ChannelId]
	if ch != nil {
		ch.LastPostAt = max(ch.LastPostAt, p.CreateAt)
		if !p.IsSystemMessage() {
			ch.TotalMsgCount++
			if p.RootId == "" {
				ch.TotalMsgCountRoot++
			}
		}
		switch {
		case p.UserId == h.me.Id && p.GetProp("from_webhook") != "true":
			// The server marks a channel read for its own author.
			h.viewed(p.ChannelId)
		case !p.IsSystemMessage() && p.CreateAt > h.countedTo[p.ChannelId]:
			h.unread[p.ChannelId]++
			if slices.Contains(mentioned, h.me.Id) {
				h.mentions[p.ChannelId]++
			}
		}
	}
	h.mu.Unlock()
	if ch == nil {
		h.scheduleReload() // a conversation we don't know yet
	}
	h.out.send("post", map[string]any{
		"post": h.s.view(ctx, p), "mentioned": slices.Contains(mentioned, h.self().Id), "path": h.path(p.ChannelId),
	})
	h.sendState(p.ChannelId)
}

// fillFiles adds the attachments a live post only names by id.
func (h *hub) fillFiles(ctx context.Context, p *model.Post) {
	if len(p.FileIds) == 0 || p.Metadata != nil && len(p.Metadata.Files) > 0 {
		return
	}
	infos, err := h.s.client.FileInfosForPost(ctx, p.Id)
	if err != nil {
		h.s.log.Warn("load attachments", "post", p.Id, "error", err)
		return
	}
	if p.Metadata == nil {
		p.Metadata = &model.PostMetadata{}
	}
	p.Metadata.Files = infos
}

func (h *hub) onEphemeral(ctx context.Context, ev *model.WebSocketEvent) {
	p, ok := decode[*model.Post](ev, "post")
	if !ok || p == nil {
		return
	}
	if b := ev.GetBroadcast(); p.ChannelId == "" && b != nil {
		p.ChannelId = b.ChannelId
	}
	h.out.send("post", map[string]any{"post": h.s.view(ctx, p)})
}

func (h *hub) onEdited(ctx context.Context, ev *model.WebSocketEvent) {
	p := eventPost(ev)
	if p == nil {
		return
	}
	h.fillFiles(ctx, p)
	h.cache(p)
	h.out.send("post_edited", h.s.view(ctx, p))
}

func (h *hub) onDeleted(ctx context.Context, ev *model.WebSocketEvent) {
	p := eventPost(ev)
	if p == nil {
		return
	}
	if p.DeleteAt == 0 {
		p.DeleteAt = model.GetMillis()
	}
	h.dropped(ctx, p)
}

// dropped takes a deleted message out of the cache and off the pages.
func (h *hub) dropped(ctx context.Context, p *model.Post) {
	if h.s.store != nil {
		h.cachedTo(p.ChannelId)
		if err := h.s.store.Delete(p); err != nil {
			h.s.log.Warn("cache deletion", "post", p.Id, "error", err)
		}
	}
	store.StripTombstoneContent(p)
	h.out.send("post_deleted", h.s.view(ctx, p))
}

// sweep removes the messages of a channel that were deleted while nobody
// listened, once per connection.
func (h *hub) sweep(ctx context.Context, channelID string) {
	if h.s.store == nil {
		return
	}
	h.mu.Lock()
	isDone := h.swept[channelID]
	h.swept[channelID] = true
	h.mu.Unlock()
	if isDone {
		return
	}
	since := h.cachedTo(channelID)
	if since == 0 {
		return // nothing was kept of it
	}
	go h.within(context.WithoutCancel(ctx), resyncTimeout, func(ctx context.Context) {
		pl, err := h.s.client.PostsSince(ctx, channelID, since)
		if err != nil {
			h.s.log.Warn("catch up with deletions", "channel", channelID, "error", err)
			h.mu.Lock()
			delete(h.swept, channelID)
			h.mu.Unlock()
			return
		}
		for _, p := range pl.Posts {
			since = max(since, p.UpdateAt, p.DeleteAt)
			if p.DeleteAt != 0 && p.OriginalId == "" { // else an earlier text of an edited one
				h.dropped(ctx, p)
			}
		}
		h.mu.Lock()
		h.since[channelID] = since
		h.mu.Unlock()
	})
}

// cachedTo is the moment sweep starts from. It has to be known before anything
// is written to the cache of a channel, for that may be newer than a deletion.
func (h *hub) cachedTo(channelID string) int64 {
	h.mu.RLock()
	since, ok := h.since[channelID]
	h.mu.RUnlock()
	if ok {
		return since
	}
	since, err := h.s.store.MaxUpdateAt(channelID)
	if err != nil {
		h.s.log.Warn("read the cache", "channel", channelID, "error", err)
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if first, ok := h.since[channelID]; ok {
		return first // from before what another call wrote meanwhile
	}
	h.since[channelID] = since
	return since
}

func (h *hub) onReaction(ctx context.Context, ev *model.WebSocketEvent) {
	r, ok := decode[model.Reaction](ev, "reaction")
	if !ok {
		return
	}
	h.learn(ctx, []string{r.UserId})
	added := ev.EventType() == model.WebsocketEventReactionAdded
	h.cacheReaction(&r, added)
	h.out.send("reaction", map[string]any{
		"post_id": r.PostId, "emoji": r.EmojiName, "glyph": glyphOf(r.EmojiName),
		"user": h.username(r.UserId), "mine": r.UserId == h.self().Id, "added": added,
	})
}

func (h *hub) cacheReaction(r *model.Reaction, added bool) {
	if h.s.store == nil {
		return
	}
	p, err := h.s.store.Post(r.PostId)
	if err != nil || p == nil {
		return // not cached, so there is nothing to keep in step
	}
	if p.Metadata == nil {
		p.Metadata = &model.PostMetadata{}
	}
	same := func(x *model.Reaction) bool { return x.UserId == r.UserId && x.EmojiName == r.EmojiName }
	p.Metadata.Reactions = slices.DeleteFunc(p.Metadata.Reactions, same)
	if added {
		p.Metadata.Reactions = append(p.Metadata.Reactions, r)
	}
	h.cache(p)
}

func (h *hub) onTyping(ctx context.Context, ev *model.WebSocketEvent) {
	b, id := ev.GetBroadcast(), dataString(ev, "user_id")
	if b == nil || id == "" || id == h.self().Id {
		return
	}
	h.learn(ctx, []string{id})
	h.out.send("typing", map[string]string{"channel_id": b.ChannelId, "root_id": dataString(ev, "parent_id"), "user": h.username(id)})
}

func (h *hub) onStatus(ev *model.WebSocketEvent) {
	id, st := dataString(ev, "user_id"), dataString(ev, "status")
	h.mu.Lock()
	p, known := h.people[id]
	if known {
		p.Status = st
		h.people[id] = p
	}
	h.mu.Unlock()
	if known {
		h.out.send("statuses", map[string]string{id: st})
	}
}

func (h *hub) onUserUpdated(ev *model.WebSocketEvent) {
	u, ok := decode[*model.User](ev, "user")
	if !ok || u == nil || u.Id == "" {
		return
	}
	h.mu.Lock()
	_, known := h.people[u.Id]
	if u.Id == h.me.Id {
		h.me = u
	}
	p := h.toPerson(u)
	if known {
		h.people[u.Id] = p
	}
	h.mu.Unlock()
	if known {
		h.out.send("person", p)
	}
}

// onViewed notes how far channels were read in another client. A newer message
// than that keeps its badge.
func (h *hub) onViewed(ev *model.WebSocketEvent) {
	times, _ := ev.GetData()["channel_times"].(map[string]any)
	for id, raw := range times {
		at, _ := raw.(float64)
		h.mu.Lock()
		ch, mb := h.channels[id], h.members[id]
		if ch != nil && ch.LastPostAt <= int64(at) {
			h.viewed(id)
		}
		if mb != nil {
			mb.LastViewedAt = max(mb.LastViewedAt, int64(at))
		}
		h.mu.Unlock()
		if ch != nil {
			h.sendState(id)
		}
	}
}

func (h *hub) onPostUnread(ev *model.WebSocketEvent) {
	b := ev.GetBroadcast()
	if b == nil {
		return
	}
	num := func(key string) int64 {
		f, _ := ev.GetData()[key].(float64)
		return int64(f)
	}
	h.mu.Lock()
	ch, mb := h.channels[b.ChannelId], h.members[b.ChannelId]
	if ch == nil || mb == nil {
		h.mu.Unlock()
		return
	}
	mb.MsgCount, mb.MsgCountRoot = num("msg_count"), num("msg_count_root")
	mb.MentionCount, mb.MentionCountRoot = num("mention_count"), num("mention_count_root")
	mb.LastViewedAt = num("last_viewed_at")
	unread, mentions := mm.UnreadCounts(ch, mb)
	// The channel's total can lag the message that was marked; it is unread
	// because someone said so.
	h.unread[ch.Id], h.mentions[ch.Id] = max(unread, 1), mentions
	h.mu.Unlock()
	h.sendState(ch.Id)
}

func (h *hub) onMemberUpdated(ev *model.WebSocketEvent) {
	mb, ok := decode[*model.ChannelMember](ev, "channelMember")
	if !ok || mb == nil || mb.UserId != h.self().Id {
		return
	}
	h.mu.Lock()
	h.members[mb.ChannelId] = mb
	h.mu.Unlock()
	h.sendState(mb.ChannelId)
}

func (h *hub) onChannelUpdated(ev *model.WebSocketEvent) {
	ch, ok := decode[*model.Channel](ev, "channel")
	if !ok || ch == nil {
		return
	}
	h.mu.Lock()
	old := h.channels[ch.Id]
	if old != nil {
		ch.LastPostAt = max(ch.LastPostAt, old.LastPostAt)
		h.channels[ch.Id] = ch
	}
	h.mu.Unlock()
	if old != nil {
		h.out.send("sidebar", h.sidebar())
	}
}

func (h *hub) onDialog(ev *model.WebSocketEvent) {
	req, ok := decode[model.OpenDialogRequest](ev, "dialog")
	if !ok {
		return
	}
	if req.URL == "" {
		req.URL = dataString(ev, "url")
	}
	h.out.send("dialog", h.s.dialogView(req))
}

func (h *hub) onPreferences(ev *model.WebSocketEvent, added bool) {
	prefs, _ := decode[model.Preferences](ev, "preferences")
	changed := map[string]bool{}
	h.mu.Lock()
	for _, p := range prefs {
		if p.Category != model.PreferenceCategoryFlaggedPost {
			continue
		}
		on := added && p.Value == "true"
		if on {
			h.saved[p.Name] = true
		} else {
			delete(h.saved, p.Name)
		}
		changed[p.Name] = on
	}
	h.mu.Unlock()
	if len(changed) > 0 {
		h.out.send("saved", changed)
	}
}

func (h *hub) onDraft(ev *model.WebSocketEvent, deleted bool) {
	d, ok := decode[model.Draft](ev, "draft")
	if !ok {
		return
	}
	v := draftView{ChannelID: d.ChannelId, RootID: d.RootId, Message: safeterm.Text(d.Message), UpdateAt: d.UpdateAt}
	if deleted {
		v.Message = ""
		h.keepDraft(draftKey(d.ChannelId, d.RootId), nil)
	} else {
		h.keepDraft(draftKey(d.ChannelId, d.RootId), &d)
	}
	h.out.send("draft", v)
}
