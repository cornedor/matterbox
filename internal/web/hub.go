package web

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/hidden"
	"matterbox/internal/mm"
	"matterbox/internal/safeterm"
	"matterbox/internal/ui"
)

const (
	statusPoll     = time.Minute
	reconnectFirst = time.Second
	reconnectMax   = 30 * time.Second
	resyncDebounce = 500 * time.Millisecond
	userBatch      = 200
	authorsWatched = 300 // whose presence is kept current: the latest to have a message on screen
	statusTimeout  = 15 * time.Second
	// A call over a connection that died in a sleep has no end of its own.
	resyncTimeout = 30 * time.Second
	eventTimeout  = 10 * time.Second
)

// hub holds what the TUI's Model holds about the account: teams, channels,
// read state and people. It keeps it current over one upstream WebSocket and
// passes changes on to the browsers.
type hub struct {
	s   *Server
	out *broadcaster

	mu       sync.RWMutex
	me       *model.User
	teams    []*model.Team
	channels map[string]*model.Channel
	members  map[string]*model.ChannelMember
	unread   map[string]int
	mentions map[string]int
	// countedTo is each channel's newest message when unread was last read from
	// the server: a live event up to there is in the count already.
	countedTo map[string]int64
	people    map[string]person
	saved     map[string]bool
	// unknown are ids the server has no user for, so that they are asked once.
	unknown map[string]bool
	// swept are the channels whose deletions were caught up with since the
	// connection was made, since the moment from which they have to be: the newest
	// change in the cache before this server wrote there, then that of the last
	// time.
	swept map[string]bool
	since map[string]int64
	// drafts are those the server has, whole: the page knows only their text.
	drafts map[string]*model.Draft
	// draftMoves numbers the changes of drafts, so that a list that was asked for
	// before one doesn't undo it.
	draftMoves map[string]int
	draftMove  int
	// authors are the people whose messages the browsers show, the latest last.
	authors   []string
	ws        *model.WebSocketClient
	resyncing *time.Timer
	reload    chan struct{} // asks listen to load the channels again

	combined   []combinedChannel
	localTeams []localTeam
	groupNames map[string]string // the user's own, by channel id
}

// person is what the browser shows of a user.
type person struct {
	ID        string        `json:"id"`
	Username  string        `json:"username"`
	Name      string        `json:"name,omitempty"`
	Nickname  string        `json:"nickname,omitempty"`
	Position  string        `json:"position,omitempty"`
	Bot       bool          `json:"bot,omitempty"`
	Inactive  bool          `json:"inactive,omitempty"`
	Status    string        `json:"status,omitempty"`
	Custom    *customStatus `json:"custom,omitempty"`
	PictureAt int64         `json:"picture_at,omitempty"`
}

type customStatus struct {
	Emoji     string    `json:"emoji"`
	Glyph     string    `json:"glyph,omitempty"`
	Text      string    `json:"text"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
}

func newHub(s *Server) *hub {
	return &hub{
		s: s, out: newBroadcaster(), channels: map[string]*model.Channel{}, members: map[string]*model.ChannelMember{},
		unread: map[string]int{}, mentions: map[string]int{}, people: map[string]person{}, saved: map[string]bool{},
		unknown: map[string]bool{}, swept: map[string]bool{}, since: map[string]int64{},
		drafts: map[string]*model.Draft{}, draftMoves: map[string]int{},
		reload:   make(chan struct{}, 1),
		combined: newCombined(s.now().cfg.CombinedChannels), localTeams: newLocalTeams(s.now().cfg.LocalTeams),
		groupNames: ui.GroupNames(),
	}
}

// load reads the account from the server; the first call signs in.
func (h *hub) load(ctx context.Context) error {
	c := h.s.client
	me, err := c.Me(ctx)
	if err != nil {
		return err
	}
	teams, err := c.Teams(ctx, me.Id)
	if err != nil {
		return err
	}
	channels, err := c.AllChannels(ctx, me.Id)
	if err != nil {
		return err
	}
	members, err := c.ChannelMembers(ctx, me.Id)
	if err != nil {
		return err
	}
	saved, savedErr := c.SavedPostIDs(ctx, me.Id)
	if savedErr != nil {
		h.s.log.Warn("load saved messages", "error", savedErr)
	}

	h.mu.Lock()
	h.me, h.teams = me, teams
	h.people[me.Id] = h.toPerson(me)
	h.channels = make(map[string]*model.Channel, len(channels))
	for _, ch := range channels {
		if ch.DeleteAt == 0 {
			h.channels[ch.Id] = ch
		}
	}
	h.members = make(map[string]*model.ChannelMember, len(members))
	h.unread, h.mentions, h.countedTo = map[string]int{}, map[string]int{}, map[string]int64{}
	for i := range members {
		mb := &members[i].ChannelMember
		h.members[mb.ChannelId] = mb
		if ch := h.channels[mb.ChannelId]; ch != nil {
			h.unread[ch.Id], h.mentions[ch.Id] = mm.UnreadCounts(ch, mb)
			h.countedTo[ch.Id] = ch.LastPostAt
		}
	}
	if savedErr == nil {
		h.saved = make(map[string]bool, len(saved))
		for _, id := range saved {
			h.saved[id] = true
		}
	}
	partners := h.partnerIDs()
	h.mu.Unlock()

	h.learn(ctx, partners)
	h.pollStatuses(ctx)
	return nil
}

func (h *hub) toPerson(u *model.User) person {
	p := person{
		ID: u.Id, Username: safeterm.Line(u.Username), Name: safeterm.Line(u.GetFullName()), Nickname: safeterm.Line(u.Nickname),
		Position: safeterm.Line(u.Position), Bot: u.IsBot, Inactive: u.DeleteAt != 0, PictureAt: u.LastPictureUpdate,
		Status: h.people[u.Id].Status,
	}
	if cs := u.GetCustomStatus(); cs != nil && (cs.Emoji != "" || cs.Text != "") && (cs.ExpiresAt.IsZero() || cs.ExpiresAt.After(time.Now())) {
		p.Custom = &customStatus{Emoji: cs.Emoji, Glyph: glyphOf(cs.Emoji), Text: safeterm.Line(cs.Text), ExpiresAt: cs.ExpiresAt}
	}
	return p
}

// partnerID is the other user of a direct channel, "" for any other channel
// and for the note to self.
func (h *hub) partnerID(ch *model.Channel) string {
	if ch.Type != model.ChannelTypeDirect {
		return ""
	}
	a, b, _ := strings.Cut(ch.Name, "__")
	if a == h.me.Id {
		a = b
	}
	if a == h.me.Id {
		return ""
	}
	return a
}

func (h *hub) partnerIDs() []string {
	var ids []string
	for _, ch := range h.channels {
		if id := h.partnerID(ch); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// learn makes sure the given users are known, fetching the ones that are not.
func (h *hub) learn(ctx context.Context, ids []string) {
	h.mu.RLock()
	missing := map[string]bool{}
	for _, id := range ids {
		if _, known := h.people[id]; !known && id != "" && !h.unknown[id] {
			missing[id] = true
		}
	}
	h.mu.RUnlock()
	h.fetchPeople(ctx, slices.Collect(maps.Keys(missing)))
}

func (h *hub) fetchPeople(ctx context.Context, ids []string) {
	for batch := range slices.Chunk(ids, userBatch) {
		users, err := h.s.client.UsersByIDs(ctx, batch)
		if err != nil {
			h.s.log.Warn("resolve users", "error", err)
			return
		}
		h.remember(users)
		h.mu.Lock()
		for _, id := range batch {
			if _, known := h.people[id]; !known {
				h.unknown[id] = true
			}
		}
		h.mu.Unlock()
		if len(users) > 0 {
			h.sendPeople(users)
		}
	}
}

// sendPeople tells the browsers about users they have not heard of.
func (h *hub) sendPeople(users []*model.User) {
	h.mu.RLock()
	list := make([]person, 0, len(users))
	for _, u := range users {
		list = append(list, h.people[u.Id])
	}
	h.mu.RUnlock()
	h.out.send("people", list)
}

// watched are the authors whose presence is kept current.
func (h *hub) watched() []person {
	h.mu.RLock()
	defer h.mu.RUnlock()
	list := make([]person, 0, len(h.authors))
	for _, id := range h.authors {
		list = append(list, h.people[id])
	}
	return list
}

// watch keeps the presence of the authors of messages on screen current. That
// of new ones is fetched aside, so the messages don't wait for it.
func (h *hub) watch(ctx context.Context, posts []*model.Post) {
	h.mu.Lock()
	var fresh []string
	for _, p := range posts {
		id := p.UserId
		if _, known := h.people[id]; !known {
			continue
		}
		if i := slices.Index(h.authors, id); i >= 0 {
			h.authors = slices.Delete(h.authors, i, i+1)
		} else {
			fresh = append(fresh, id)
		}
		h.authors = append(h.authors, id)
	}
	h.authors = h.authors[max(0, len(h.authors)-authorsWatched):]
	h.mu.Unlock()
	if len(fresh) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), statusTimeout)
		defer cancel()
		h.fetchStatuses(ctx, fresh)
	}()
}

func (h *hub) remember(users []*model.User) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, u := range users {
		h.people[u.Id] = h.toPerson(u)
	}
}

func (h *hub) person(id string) (person, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	p, ok := h.people[id]
	return p, ok
}

// username is a user's name, or the start of their id while unknown.
func (h *hub) username(id string) string {
	if p, ok := h.person(id); ok {
		return p.Username
	}
	return id[:min(len(id), 8)]
}

func (h *hub) self() *model.User {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.me
}

// channel is a copy of a channel the user is in.
func (h *hub) channel(id string) (*model.Channel, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ch, ok := h.channels[id]
	if !ok {
		return nil, false
	}
	c := *ch // live events change the original
	return &c, true
}

func (h *hub) lastViewed(channelID string) int64 {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if mb := h.members[channelID]; mb != nil {
		return mb.LastViewedAt
	}
	return 0
}

func (h *hub) isSaved(postID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.saved[postID]
}

func (h *hub) isConnected() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.ws != nil
}

// commandTeam is the team a slash command or autocomplete runs under: the
// channel's own, or for a DM the first team.
func (h *hub) commandTeam(channelID string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if ch := h.channels[channelID]; ch != nil && ch.TeamId != "" {
		return ch.TeamId
	}
	if len(h.teams) > 0 {
		return h.teams[0].Id
	}
	return ""
}

func isMuted(mb *model.ChannelMember) bool {
	return mb != nil && mb.NotifyProps[model.MarkUnreadNotifyProp] == model.ChannelMarkUnreadMention
}

// label is a channel's name in the UI; the type's icon is the browser's.
func (h *hub) label(ch *model.Channel) string {
	switch ch.Type {
	case model.ChannelTypeDirect:
		id := h.partnerID(ch)
		if id == "" {
			return h.me.Username + " (you)"
		}
		return cmp.Or(h.people[id].Username, id[:min(len(id), 8)])
	case model.ChannelTypeGroup:
		return cmp.Or(safeterm.Line(ui.GroupName(ch, h.me.Username, h.groupNames)), "group")
	default:
		return safeterm.Line(hidden.Strip(cmp.Or(ch.DisplayName, ch.Name)))
	}
}

// readGroupNames takes over the names given in the terminal since.
func (h *hub) readGroupNames() {
	names := ui.GroupNames()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.groupNames = names
}

// path is the channel's place for a transcript or a search hit: "Team / channel".
func (h *hub) path(channelID string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ch := h.channels[channelID]
	if ch == nil {
		return "(unknown channel)"
	}
	if ch.TeamId == "" {
		return "@" + h.label(ch)
	}
	for _, t := range h.teams {
		if t.Id == ch.TeamId {
			return safeterm.Line(t.DisplayName) + " / " + h.label(ch)
		}
	}
	return h.label(ch)
}

// run keeps the upstream connection open until ctx ends.
func (h *hub) run(ctx context.Context) {
	go h.pollLoop(ctx)
	wait := reconnectFirst
	for ctx.Err() == nil {
		ws, err := h.s.client.DialWS()
		if err == nil {
			// The server only replays a short gap, so read the state again. At the
			// start too: a message may have come since New loaded the account.
			if err = h.resync(ctx); err != nil {
				ws.Close()
			}
		}
		if err != nil {
			h.s.log.Warn("connect live updates", "error", err)
			h.s.client.ForgetConnections()
			sleep(ctx, wait)
			wait = min(wait*2, reconnectMax)
			continue
		}
		wait = reconnectFirst
		h.setWS(ws)
		h.listen(ctx, ws)
		h.setWS(nil)
		ws.Close()
		sleep(ctx, wait)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (h *hub) setWS(ws *model.WebSocketClient) {
	h.mu.Lock()
	h.ws = ws
	h.mu.Unlock()
	h.out.send("connection", map[string]bool{"connected": ws != nil})
}

func (h *hub) listen(ctx context.Context, ws *model.WebSocketClient) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-ws.PingTimeoutChannel:
			return
		case ev, open := <-ws.EventChannel:
			if !open {
				return
			}
			h.s.client.NoteWSEvent(ev)
			h.within(ctx, eventTimeout, func(ctx context.Context) { h.handle(ctx, ev) })
		case <-h.reload:
			var err error
			h.within(ctx, resyncTimeout, func(ctx context.Context) { err = h.load(ctx) })
			if err != nil {
				h.s.log.Warn("reload channels", "error", err)
				continue
			}
			h.out.send("sidebar", h.sidebar())
		}
	}
}

func (h *hub) within(ctx context.Context, d time.Duration, fn func(context.Context)) {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	fn(ctx)
}

// resync reads the account again and tells the browsers to reload.
func (h *hub) resync(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, resyncTimeout)
	defer cancel()
	if err := h.load(ctx); err != nil {
		return err
	}
	h.mu.Lock()
	clear(h.unknown)
	clear(h.swept)
	known := append(h.partnerIDs(), h.authors...)
	h.mu.Unlock()
	// A new name or status went by unheard. Nobody has to wait for that.
	go h.within(context.WithoutCancel(ctx), resyncTimeout, func(ctx context.Context) {
		slices.Sort(known)
		h.fetchPeople(ctx, slices.Compact(known))
	})
	h.out.send("sidebar", h.sidebar())
	h.out.send("resync", nil)
	return nil
}

// scheduleReload folds a burst of membership events into one reload. listen does
// it, between two events, so no message is counted into maps about to go.
func (h *hub) scheduleReload() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.resyncing != nil {
		h.resyncing.Stop()
	}
	h.resyncing = time.AfterFunc(resyncDebounce, func() {
		select {
		case h.reload <- struct{}{}:
		default: // one is waiting already
		}
	})
}

func (h *hub) pollLoop(ctx context.Context) {
	t := time.NewTicker(statusPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if h.out.hasSubscribers() {
				h.pollStatuses(ctx)
			}
		}
	}
}

// pollStatuses refreshes the presence of the DM partners, the authors on screen
// and me: servers only push status_change for a user's own sessions.
func (h *hub) pollStatuses(ctx context.Context) {
	h.mu.RLock()
	ids := append(append(h.partnerIDs(), h.authors...), h.me.Id)
	h.mu.RUnlock()
	slices.Sort(ids)
	ids = slices.Compact(ids)
	h.fetchStatuses(ctx, ids)
}

func (h *hub) fetchStatuses(ctx context.Context, ids []string) {
	got := map[string]string{}
	for batch := range slices.Chunk(ids, userBatch) {
		part, err := h.s.client.UsersStatuses(ctx, batch)
		if err != nil {
			h.s.log.Warn("load statuses", "error", err)
			return
		}
		maps.Copy(got, part)
	}
	changed := map[string]string{}
	h.mu.Lock()
	for id, st := range got {
		if p, ok := h.people[id]; ok && p.Status != st {
			p.Status = st
			h.people[id] = p
			changed[id] = st
		}
	}
	h.mu.Unlock()
	if len(changed) > 0 {
		h.out.send("statuses", changed)
	}
}

// channelState is the part of a channel that changes with every message.
type channelState struct {
	ID         string `json:"id"`
	Unread     int    `json:"unread"`
	Mentions   int    `json:"mentions"`
	Muted      bool   `json:"muted"`
	LastPostAt int64  `json:"last_post_at"`
	LastViewed int64  `json:"last_viewed"`
}

func (h *hub) state(id string) channelState {
	st := channelState{ID: id, Unread: h.unread[id], Mentions: h.mentions[id], Muted: isMuted(h.members[id])}
	if ch := h.channels[id]; ch != nil {
		st.LastPostAt = ch.LastPostAt
	}
	if mb := h.members[id]; mb != nil {
		st.LastViewed = mb.LastViewedAt
	}
	return st
}

func (h *hub) sendState(id string) {
	h.mu.RLock()
	st := h.state(id)
	h.mu.RUnlock()
	h.out.send("channel", st)
}

// markRead views a channel on the server and clears its badge.
func (h *hub) markRead(ctx context.Context, id string) error {
	if err := h.s.client.ViewChannel(ctx, h.self().Id, id); err != nil {
		return err
	}
	h.clearUnread(id)
	return nil
}

func (h *hub) clearUnread(id string) {
	h.mu.Lock()
	h.viewed(id)
	h.mu.Unlock()
	h.sendState(id)
}

// viewed notes that a channel was read up to its last message. The caller holds
// the lock.
func (h *hub) viewed(id string) {
	delete(h.unread, id)
	delete(h.mentions, id)
	ch, mb := h.channels[id], h.members[id]
	if ch == nil || mb == nil {
		return
	}
	mb.LastViewedAt = max(mb.LastViewedAt, ch.LastPostAt)
	mb.MsgCount, mb.MsgCountRoot = ch.TotalMsgCount, ch.TotalMsgCountRoot
	mb.MentionCount, mb.MentionCountRoot = 0, 0
}

// adopt takes a channel the user just gained into the sidebar.
func (h *hub) adopt(ctx context.Context, ch *model.Channel) {
	h.mu.Lock()
	h.channels[ch.Id] = ch
	if h.members[ch.Id] == nil {
		h.members[ch.Id] = &model.ChannelMember{ChannelId: ch.Id, UserId: h.me.Id, LastViewedAt: time.Now().UnixMilli(), NotifyProps: model.GetDefaultChannelNotifyProps()}
	}
	partner := h.partnerID(ch)
	h.mu.Unlock()
	h.learn(ctx, []string{partner})
	h.out.send("sidebar", h.sidebar())
}

func (h *hub) drop(id string) {
	h.mu.Lock()
	_, had := h.channels[id]
	delete(h.channels, id)
	delete(h.unread, id)
	delete(h.mentions, id)
	h.mu.Unlock()
	if had {
		h.out.send("sidebar", h.sidebar())
	}
}
