package web

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"golang.org/x/sync/errgroup"

	"matterbox/internal/forge"
	"matterbox/internal/game"
	"matterbox/internal/hidden"
	"matterbox/internal/jira"
	"matterbox/internal/replyto"
	"matterbox/internal/safeterm"
	"matterbox/internal/store"
	"matterbox/internal/ui"
)

const (
	pageSize     = 60
	aroundSize   = 30
	savedPerPage = 60
	// walkMax bounds, in pages of indexPageSize, how far pageFrom looks back.
	walkMax = 25
)

func (s *Server) postRoutes() {
	s.api("GET /channels/{id}/posts", s.getPosts)
	s.api("POST /channels/{id}/posts", s.createPost)
	s.api("GET /posts/{id}", s.getPost)
	s.api("PUT /posts/{id}", s.editPost)
	s.api("DELETE /posts/{id}", s.deletePost)
	s.api("GET /posts/{id}/thread", s.getThread)
	s.api("GET /posts/{id}/history", s.getHistory)
	s.api("POST /posts/{id}/reactions", s.react)
	s.api("POST /posts/{id}/pin", s.pin)
	s.api("POST /posts/{id}/save", s.save)
	s.api("POST /posts/{id}/follow", s.follow)
	s.api("POST /posts/{id}/unread", s.markUnread)
	s.api("POST /posts/{id}/action", s.postAction)
	s.api("POST /dialog", s.submitDialog)
	s.api("GET /saved", s.getSaved)
}

// postView is one message as the browser shows it.
type postView struct {
	ID          string           `json:"id"`
	ChannelID   string           `json:"channel_id"`
	RootID      string           `json:"root_id,omitempty"`
	ParentID    string           `json:"parent_id,omitempty"` // the reply this one answers, in a nested thread
	UserID      string           `json:"user_id"`
	User        string           `json:"user"`
	Icon        string           `json:"icon,omitempty"` // a webhook's own avatar
	Bot         bool             `json:"bot,omitempty"`
	CreateAt    int64            `json:"create_at"`
	EditAt      int64            `json:"edit_at,omitempty"`
	DeleteAt    int64            `json:"delete_at,omitempty"`
	Kind        string           `json:"kind,omitempty"` // system, me or ephemeral; "" is a message
	Text        string           `json:"text"`
	Source      string           `json:"source,omitempty"` // as typed, when it differs from text (effects)
	HTML        string           `json:"html"`
	Files       []fileView       `json:"files,omitempty"`
	Reactions   []reactionView   `json:"reactions,omitempty"`
	Attachments []attachmentView `json:"attachments,omitempty"`
	Refs        []refView        `json:"refs,omitempty"`
	Replies     int64            `json:"replies,omitempty"`
	Pinned      bool             `json:"pinned,omitempty"`
	Saved       bool             `json:"saved,omitempty"`
	Priority    string           `json:"priority,omitempty"`
	Previews    []linkPreview    `json:"previews,omitempty"`
	PendingID   string           `json:"pending_id,omitempty"`
}

type reactionView struct {
	Emoji string   `json:"emoji"`
	Glyph string   `json:"glyph,omitempty"`
	Users []string `json:"users"`
	Mine  bool     `json:"mine,omitempty"`
}

type fieldView struct {
	Title string `json:"title"`
	HTML  string `json:"html"`
	Short bool   `json:"short,omitempty"`
}

type attachmentView struct {
	Color      string       `json:"color,omitempty"`
	Pretext    string       `json:"pretext,omitempty"` // HTML, as are Title and Text
	Author     string       `json:"author,omitempty"`
	AuthorLink string       `json:"author_link,omitempty"`
	Title      string       `json:"title,omitempty"`
	TitleLink  string       `json:"title_link,omitempty"`
	Text       string       `json:"text,omitempty"`
	Fields     []fieldView  `json:"fields,omitempty"`
	Image      string       `json:"image,omitempty"`
	Thumb      string       `json:"thumb,omitempty"`
	Footer     string       `json:"footer,omitempty"`
	Actions    []actionView `json:"actions,omitempty"`
}

type actionView struct {
	ID       string       `json:"id"`
	Kind     string       `json:"kind"` // button or select
	Name     string       `json:"name"`
	Style    string       `json:"style,omitempty"`
	Tooltip  string       `json:"tooltip,omitempty"`
	Disabled bool         `json:"disabled,omitempty"`
	Cookie   string       `json:"cookie,omitempty"`
	Options  []optionView `json:"options,omitempty"`
}

type optionView struct {
	Text  string `json:"text"`
	Value string `json:"value"`
}

type linkPreview struct {
	URL   string `json:"url"`
	Site  string `json:"site,omitempty"`
	Title string `json:"title,omitempty"`
	Text  string `json:"text,omitempty"`
	Image string `json:"image,omitempty"`
}

// refView is a Jira issue or a merge request a message names.
type refView struct {
	Kind   string `json:"kind"` // jira or forge
	Key    string `json:"key,omitempty"`
	Forge  int    `json:"forge,omitempty"` // index into Options.Forges
	Repo   string `json:"repo,omitempty"`
	Number int    `json:"number,omitempty"`
	Item   string `json:"item,omitempty"` // pull, issue or ""
	Label  string `json:"label"`
	URL    string `json:"url"`
	Auto   bool   `json:"auto,omitempty"` // its status may be fetched unasked
}

// views builds the views of posts, resolving their authors in one go.
func (s *Server) views(ctx context.Context, posts []*model.Post) []postView {
	s.learnAuthors(ctx, posts)
	out := make([]postView, 0, len(posts))
	for _, p := range posts {
		out = append(out, s.buildView(p))
	}
	return out
}

// localViews are views of what the cache has, which wait no longer than that for
// the server: a name it doesn't know by then comes in a "people" event.
func (s *Server) localViews(ctx context.Context, posts []*model.Post, wait time.Duration) []postView {
	known := make(chan struct{})
	go func() {
		defer close(known)
		s.hub.within(context.WithoutCancel(ctx), resyncTimeout, func(ctx context.Context) { s.learnAuthors(ctx, posts) })
	}()
	if wait > 0 {
		select {
		case <-known:
		case <-time.After(wait):
		}
	}
	out := make([]postView, 0, len(posts))
	for _, p := range posts {
		out = append(out, s.buildView(p))
	}
	return out
}

func (s *Server) view(ctx context.Context, p *model.Post) postView {
	return s.views(ctx, []*model.Post{p})[0]
}

func (s *Server) learnAuthors(ctx context.Context, posts []*model.Post) {
	var ids []string
	for _, p := range posts {
		ids = append(ids, p.UserId)
		if p.Metadata != nil {
			for _, r := range p.Metadata.Reactions {
				ids = append(ids, r.UserId)
			}
		}
	}
	s.hub.learn(ctx, ids)
	s.hub.watch(ctx, posts)
}

func (s *Server) buildView(p *model.Post) postView {
	author, _ := s.hub.person(p.UserId)
	v := postView{
		ID: p.Id, ChannelID: p.ChannelId, RootID: p.RootId, UserID: p.UserId, User: cmp.Or(author.Username, s.hub.username(p.UserId)), Bot: author.Bot,
		CreateAt: p.CreateAt, EditAt: p.EditAt, DeleteAt: p.DeleteAt, Kind: postKind(p), Replies: p.ReplyCount, Pinned: p.IsPinned,
		Saved: s.hub.isSaved(p.Id), PendingID: p.PendingPostId,
	}
	if name, _ := p.GetProp("override_username").(string); name != "" {
		v.User, v.Bot = safeterm.Line(name), true
	}
	if icon, _ := p.GetProp("override_icon_url").(string); strings.HasPrefix(icon, "https://") {
		v.Icon = icon
	}
	if v.DeleteAt != 0 {
		return v
	}
	v.ParentID, _ = replyto.Parse(p.Message)
	raw := p.Message
	if v.Kind == "me" {
		raw = meText(raw)
	}
	v.Text = safeterm.Text(hidden.Strip(raw))
	if src := ui.DecompileEffects(raw); src != raw && src != v.Text {
		v.Source = src
	}
	if _, isGame := hidden.Decode(game.Magic, raw); v.Text == "" && isGame {
		v.Text = "(a game move: open matterbox in a terminal to play)"
		raw = v.Text // it has no text of its own
	}
	v.HTML = s.render.message(cmp.Or(raw, v.Text))
	v.Refs = s.refs(v.Text)
	v.Attachments = s.attachments(p)
	if p.Metadata != nil {
		for _, f := range p.Metadata.Files {
			v.Files = append(v.Files, toFileView(f))
		}
		v.Reactions = s.reactions(p.Metadata.Reactions)
		v.Previews = s.previews(p.Metadata.Embeds)
		if pr := p.Metadata.Priority; pr != nil && pr.Priority != nil {
			v.Priority = *pr.Priority
		}
	}
	return v
}

// meText is what a /me message says without the asterisks the server stores
// around it. Its "message" prop says the same, but an edit leaves the prop as it was.
func meText(message string) string {
	if inner, ok := strings.CutPrefix(message, "*"); ok && len(inner) > 1 && strings.HasSuffix(inner, "*") {
		return inner[:len(inner)-1]
	}
	return message
}

func postKind(p *model.Post) string {
	switch {
	case p.Type == model.PostTypeEphemeral:
		return "ephemeral"
	case p.Type == model.PostTypeMe:
		return "me"
	case p.IsSystemMessage():
		return "system"
	}
	return ""
}

func (s *Server) reactions(rs []*model.Reaction) []reactionView {
	var out []reactionView
	me := s.hub.self().Id
	for _, r := range rs {
		i := slices.IndexFunc(out, func(v reactionView) bool { return v.Emoji == r.EmojiName })
		if i < 0 {
			i = len(out)
			out = append(out, reactionView{Emoji: r.EmojiName, Glyph: glyphOf(r.EmojiName)})
		}
		out[i].Users = append(out[i].Users, s.hub.username(r.UserId))
		out[i].Mine = out[i].Mine || r.UserId == me
	}
	return out
}

// webURL is u when a browser may open it from a message, else "".
func webURL(u string) string {
	if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
		return u
	}
	return ""
}

func imageURL(u string) string {
	if strings.HasPrefix(u, "https://") {
		return u
	}
	return ""
}

func (s *Server) attachments(p *model.Post) []attachmentView {
	var out []attachmentView
	for _, a := range p.Attachments() {
		if a == nil {
			continue
		}
		v := attachmentView{
			Color: hexColor(a.Color), Author: safeterm.Line(a.AuthorName), AuthorLink: webURL(a.AuthorLink), TitleLink: webURL(a.TitleLink),
			Pretext: s.render.message(a.Pretext), Title: s.render.inline(a.Title), Text: s.render.message(a.Text),
			Image: imageURL(a.ImageURL), Thumb: imageURL(a.ThumbURL), Footer: safeterm.Line(a.Footer),
		}
		for _, f := range a.Fields {
			if f != nil {
				v.Fields = append(v.Fields, fieldView{Title: safeterm.Line(f.Title), HTML: s.render.message(fieldText(f.Value)), Short: bool(f.Short)})
			}
		}
		for _, act := range a.Actions {
			if act != nil && act.Id != "" {
				v.Actions = append(v.Actions, toActionView(act))
			}
		}
		out = append(out, v)
	}
	return out
}

func fieldText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func toActionView(a *model.PostAction) actionView {
	v := actionView{ID: a.Id, Kind: "button", Name: safeterm.Line(a.Name), Style: a.Style, Tooltip: safeterm.Line(a.Tooltip), Disabled: a.Disabled, Cookie: a.Cookie}
	if a.Type == model.PostActionTypeSelect {
		v.Kind = "select"
		for _, o := range a.Options {
			v.Options = append(v.Options, optionView{Text: safeterm.Line(o.Text), Value: o.Value})
		}
	}
	return v
}

// hexColor keeps an attachment's colour only as #rgb or #rrggbb: it ends up in
// a style.
func hexColor(c string) string {
	digits, ok := strings.CutPrefix(c, "#")
	if !ok || len(digits) != 3 && len(digits) != 6 || strings.Trim(strings.ToLower(digits), "0123456789abcdef") != "" {
		return ""
	}
	return c
}

// previews are the cards of the links in a message. A ticket or merge request
// has its chip, which says more.
func (s *Server) previews(embeds []*model.PostEmbed) []linkPreview {
	var out []linkPreview
	for _, e := range embeds {
		if e == nil || e.Type != model.PostEmbedOpengraph || webURL(e.URL) == "" || e.Data == nil || len(s.refs(e.URL)) > 0 {
			continue
		}
		var og struct {
			SiteName    string `json:"site_name"`
			Title       string `json:"title"`
			Description string `json:"description"`
			Images      []struct {
				URL       string `json:"url"`
				SecureURL string `json:"secure_url"`
			} `json:"images"`
		}
		b, err := json.Marshal(e.Data)
		if err != nil || json.Unmarshal(b, &og) != nil || og.Title == "" {
			continue
		}
		v := linkPreview{URL: e.URL, Site: safeterm.Line(og.SiteName), Title: safeterm.Line(og.Title), Text: safeterm.Text(og.Description)}
		for _, img := range og.Images {
			if v.Image = cmp.Or(imageURL(img.SecureURL), imageURL(img.URL)); v.Image != "" {
				break
			}
		}
		out = append(out, v)
	}
	return out
}

func (s *Server) refs(text string) []refView {
	var out []refView
	if j := s.now().Jira; j != nil && j.Enabled() {
		for _, r := range jira.Refs(text, j.BaseURL(), s.now().cfg.Jira.Projects) {
			out = append(out, refView{Kind: "jira", Key: r.Key, Label: r.Key, URL: j.BrowseURL(r.Key), Auto: true})
		}
	}
	for i, f := range s.now().Forges {
		if !f.Enabled() {
			continue
		}
		for _, r := range f.Refs(text) {
			out = append(out, refView{Kind: "forge", Forge: i, Repo: r.Repo, Number: r.Number, Item: r.Kind, Label: forge.Label(f, r.Repo, r.Number), URL: f.WebURL(r.Repo, r.Number), Auto: f.AutoFetch()})
		}
	}
	return out
}

// oldestFirst turns Mattermost's newest-first list around.
func oldestFirst(pl *model.PostList) []*model.Post {
	if pl == nil {
		return nil
	}
	// Mattermost leaves the reply count out of a channel's messages. What it
	// sends along of their threads does tell.
	replies := map[string]int64{}
	for _, p := range pl.Posts {
		if p.RootId != "" && p.DeleteAt == 0 {
			replies[p.RootId]++
		}
	}
	out := make([]*model.Post, 0, len(pl.Order))
	for _, id := range slices.Backward(pl.Order) {
		if p := pl.Posts[id]; p != nil {
			p.ReplyCount = max(p.ReplyCount, replies[id])
			out = append(out, p)
		}
	}
	return out
}

type pageView struct {
	Posts      []postView `json:"posts"`
	MoreBefore bool       `json:"more_before"`
	MoreAfter  bool       `json:"more_after"`
	LastViewed int64      `json:"last_viewed"`
	Cached     bool       `json:"cached,omitempty"`
}

// getPosts is a page of a channel, oldest first: the newest messages, those
// before or after a message, or those around one. With cached=1 it answers from
// the local cache, for an instant first paint.
func (s *Server) getPosts(r *http.Request) (any, error) {
	ctx, q := r.Context(), r.URL.Query()
	ids := s.hub.sources(r.PathValue("id"))
	if len(ids) == 0 {
		return nil, notFound("this combined channel has no conversations yet")
	}
	if q.Get("cached") != "" {
		return s.cachedPage(ctx, ids)
	}
	page := pageView{LastViewed: s.oldestUnread(ids)}
	var posts []*model.Post
	var err error
	switch {
	case q.Get("around") != "" && len(ids) > 1:
		posts, page.MoreBefore, page.MoreAfter, err = s.mergedAround(ctx, ids, q.Get("around"))
	case q.Get("around") != "":
		posts, page.MoreBefore, page.MoreAfter, err = s.postsAround(ctx, ids[0], q.Get("around"))
	case len(ids) > 1:
		at, _ := strconv.ParseInt(q.Get("at"), 10, 64)
		posts, page.MoreBefore, page.MoreAfter, err = s.mergedPage(ctx, ids, mergedCursor{
			anchors: parseAnchors(cmp.Or(q.Get("before"), q.Get("after"))), at: at, isNewer: q.Get("after") != "",
		})
	default:
		posts, page.MoreBefore, page.MoreAfter, err = s.channelPage(ctx, ids[0], q.Get("before"), q.Get("after"))
	}
	if err != nil {
		return nil, err
	}
	if q.Get("around") == "" && q.Get("before") == "" && q.Get("after") == "" {
		for _, id := range ids {
			s.hub.sweep(ctx, id)
		}
	}
	s.hub.cache(posts...)
	page.Posts = s.views(ctx, visiblePosts(posts))
	return page, nil
}

// visiblePosts drops what a fresh page shouldn't show: deleted messages stay
// visible only as tombstones of what was on screen.
func visiblePosts(posts []*model.Post) []*model.Post {
	return slices.DeleteFunc(posts, func(p *model.Post) bool { return p.DeleteAt != 0 })
}

func (s *Server) cachedPage(ctx context.Context, ids []string) (any, error) {
	page := pageView{Cached: true, MoreBefore: true, LastViewed: s.oldestUnread(ids), Posts: []postView{}}
	if s.store == nil {
		return page, nil
	}
	posts, err := s.store.RecentForChannels(ids, pageSize, false)
	if err != nil {
		return nil, err
	}
	page.Posts = s.localViews(ctx, posts, 0) // the page from the server comes right after
	return page, nil
}

// oldestUnread is the read boundary the "new messages" line is drawn at.
func (s *Server) oldestUnread(ids []string) int64 {
	var at int64
	for _, id := range ids {
		if v := s.hub.lastViewed(id); at == 0 || v < at {
			at = v
		}
	}
	return at
}

func (s *Server) channelPage(ctx context.Context, id, before, after string) (posts []*model.Post, moreBefore, moreAfter bool, err error) {
	var pl *model.PostList
	switch {
	case before != "":
		pl, err = s.client.PostsBefore(ctx, id, before, pageSize)
	case after != "":
		pl, err = s.client.PostsAfter(ctx, id, after, pageSize)
	default:
		pl, err = s.client.Posts(ctx, id, pageSize)
	}
	if err != nil {
		return nil, false, false, err
	}
	return oldestFirst(pl), pl.PrevPostId != "", pl.NextPostId != "", nil
}

func (s *Server) postsAround(ctx context.Context, channelID, postID string) (posts []*model.Post, moreBefore, moreAfter bool, err error) {
	var p *model.Post
	var before, after *model.PostList
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() (err error) { p, err = s.client.Post(gctx, postID); return err })
	g.Go(func() (err error) {
		before, err = s.client.PostsBefore(gctx, channelID, postID, aroundSize)
		return err
	})
	g.Go(func() (err error) { after, err = s.client.PostsAfter(gctx, channelID, postID, aroundSize); return err })
	if err := g.Wait(); err != nil {
		return nil, false, false, err
	}
	posts = append(append(oldestFirst(before), p), oldestFirst(after)...)
	return posts, before.PrevPostId != "", after.NextPostId != "", nil
}

// mergedCursor is where a page of a combined channel starts: one anchor message
// per conversation and, for a conversation with nothing on screen, the time (at)
// of the outermost message that is. An empty cursor asks for the latest page.
type mergedCursor struct {
	anchors map[string]string
	at      int64
	isNewer bool
}

// mergedPage is a page of a combined channel. It is cut where the shortest
// conversation's page ends, so nothing is skipped between two pages.
func (s *Server) mergedPage(ctx context.Context, ids []string, cur mergedCursor) (posts []*model.Post, moreBefore, moreAfter bool, err error) {
	var cut int64
	hasMore := false
	type part struct {
		posts []*model.Post
		more  bool
	}
	parts := make([]part, len(ids))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(upstreamCalls)
	for i, id := range ids {
		g.Go(func() (err error) {
			parts[i].posts, parts[i].more, err = s.mergedMember(gctx, id, cur)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, false, false, err
	}
	for _, p := range parts {
		page, more := p.posts, p.more
		if more && len(page) > 0 {
			hasMore = true
			if edge := page[0].CreateAt; !cur.isNewer {
				cut = max(cut, edge)
			} else if edge = page[len(page)-1].CreateAt; cut == 0 || edge < cut {
				cut = edge
			}
		}
		posts = append(posts, page...)
	}
	if cut != 0 {
		posts = slices.DeleteFunc(posts, func(p *model.Post) bool {
			return cur.isNewer && p.CreateAt > cut || !cur.isNewer && p.CreateAt < cut
		})
	}
	slices.SortStableFunc(posts, func(a, b *model.Post) int { return cmp.Compare(a.CreateAt, b.CreateAt) })
	return posts, !cur.isNewer && hasMore, cur.isNewer && hasMore, nil
}

// mergedMember is one conversation's part of a merged page.
func (s *Server) mergedMember(ctx context.Context, id string, cur mergedCursor) (posts []*model.Post, more bool, err error) {
	anchor := cur.anchors[id]
	if anchor == "" && cur.at != 0 {
		return s.pageFrom(ctx, id, cur.at, cur.isNewer)
	}
	if cur.isNewer {
		posts, _, more, err = s.channelPage(ctx, id, "", anchor)
	} else {
		posts, more, _, err = s.channelPage(ctx, id, anchor, "")
	}
	return posts, more, err
}

// pageFrom is a page of a channel before or after a moment. The server pages by
// message only, so it walks back from the latest one.
func (s *Server) pageFrom(ctx context.Context, id string, at int64, isNewer bool) (posts []*model.Post, more bool, err error) {
	var newer []*model.Post
	before := ""
	for range walkMax {
		var pl *model.PostList
		if before == "" {
			pl, err = s.client.Posts(ctx, id, indexPageSize)
		} else {
			pl, err = s.client.PostsBefore(ctx, id, before, indexPageSize)
		}
		if err != nil {
			return nil, false, err
		}
		page := oldestFirst(pl)
		isLast := pl.PrevPostId == "" || len(page) == 0
		older := page[:countUntil(page, at)]
		if isNewer {
			older = page[:countUntil(page, at+1)]
			newer = slices.Concat(page[len(older):], newer)
		}
		switch {
		case len(older) == 0 && !isLast:
			before = page[0].Id
		case isNewer:
			return newer[:min(len(newer), pageSize)], len(newer) > pageSize, nil
		default:
			from := max(0, len(older)-pageSize)
			return older[from:], from > 0 || !isLast, nil
		}
	}
	s.log.Warn("combined channel: too far back to page to", "channel", id, "at", at)
	return nil, false, nil
}

// countUntil is how many of posts, oldest first, are from before at.
func countUntil(posts []*model.Post, at int64) int {
	n, _ := slices.BinarySearchFunc(posts, at, func(p *model.Post, at int64) int { return cmp.Compare(p.CreateAt, at) })
	return n
}

// mergedAround is a combined channel around one message of one of its
// conversations: what every conversation said up to it, and after.
func (s *Server) mergedAround(ctx context.Context, ids []string, postID string) (posts []*model.Post, moreBefore, moreAfter bool, err error) {
	p, err := s.client.Post(ctx, postID)
	if err != nil {
		return nil, false, false, err
	}
	before, moreBefore, _, err := s.mergedPage(ctx, ids, mergedCursor{at: p.CreateAt + 1})
	if err != nil {
		return nil, false, false, err
	}
	after, _, moreAfter, err := s.mergedPage(ctx, ids, mergedCursor{at: p.CreateAt, isNewer: true})
	return append(before, after...), moreBefore, moreAfter, err
}

func parseAnchors(s string) map[string]string {
	anchors := map[string]string{}
	for pair := range strings.SplitSeq(s, ",") {
		if channel, post, ok := strings.Cut(pair, ":"); ok {
			anchors[channel] = post
		}
	}
	return anchors
}

type newPost struct {
	Message  string   `json:"message"`
	RootID   string   `json:"root_id"`
	ParentID string   `json:"parent_id"`
	FileIDs  []string `json:"file_ids"`
}

func (s *Server) createPost(r *http.Request) (any, error) {
	in, err := body[newPost](r)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Message) == "" && len(in.FileIDs) == 0 {
		return nil, badRequest("the message is empty")
	}
	p, err := s.sendPost(r.Context(), r.PathValue("id"), in, ui.CompileEffects(in.Message))
	if err != nil {
		return nil, err
	}
	return s.view(r.Context(), p), nil
}

// sendPost posts text, already compiled, as the reply in describes.
func (s *Server) sendPost(ctx context.Context, channelID string, in newPost, text string) (*model.Post, error) {
	if strings.HasPrefix(channelID, combinedPrefix) {
		return nil, badRequest("a combined channel is read-only: reply in a thread, or open one of its conversations")
	}
	// A parent only rides a thread reply, and never names the root: RootId says
	// that already.
	if in.RootID != "" && in.ParentID != "" && in.ParentID != in.RootID {
		text = replyto.Attach(text, in.ParentID)
	}
	p, err := s.client.Send(ctx, channelID, in.RootID, text, in.FileIDs)
	if err != nil {
		return nil, err
	}
	s.hub.fillFiles(ctx, p)
	s.hub.cache(p)
	return p, nil
}

func (s *Server) getPost(r *http.Request) (any, error) {
	ctx, id := r.Context(), r.PathValue("id")
	p, err := s.client.Post(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.view(ctx, p), nil
}

func (s *Server) editPost(r *http.Request) (any, error) {
	ctx, id := r.Context(), r.PathValue("id")
	in, err := body[newPost](r)
	if err != nil {
		return nil, err
	}
	old, err := s.client.Post(ctx, id)
	if err != nil {
		return nil, err
	}
	text := ui.CompileEffects(in.Message)
	if postKind(old) == "me" && meText(old.Message) != old.Message {
		text = "*" + text + "*"
	}
	// The browser edits visible text, so what the message answers is kept here.
	if parent, ok := replyto.Parse(old.Message); ok {
		text = replyto.Attach(text, parent)
	}
	p, err := s.client.EditPost(ctx, id, text)
	if err != nil {
		return nil, err
	}
	s.hub.fillFiles(ctx, p)
	s.hub.cache(p)
	return s.view(ctx, p), nil
}

func (s *Server) deletePost(r *http.Request) (any, error) {
	ctx, id := r.Context(), r.PathValue("id")
	if err := s.client.DeletePost(ctx, id); err != nil {
		return nil, err
	}
	if s.store != nil {
		if p, err := s.store.Post(id); err == nil && p != nil {
			s.hub.cachedTo(p.ChannelId)
		}
		if err := s.store.Delete(&model.Post{Id: id, DeleteAt: model.GetMillis()}); err != nil {
			s.log.Warn("cache deletion", "post", id, "error", err)
		}
	}
	return nil, nil
}

type threadView struct {
	RootID    string     `json:"root_id"`
	ChannelID string     `json:"channel_id"`
	Posts     []postView `json:"posts"`
	Following bool       `json:"following"`
	// FollowKnown is false on a server without collapsed threads.
	FollowKnown bool `json:"follow_known"`
}

func (s *Server) getThread(r *http.Request) (any, error) {
	ctx := r.Context()
	pl, err := s.client.Thread(ctx, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	posts := make([]*model.Post, 0, len(pl.Posts))
	for _, p := range pl.Posts {
		posts = append(posts, p)
	}
	slices.SortFunc(posts, func(a, b *model.Post) int {
		return cmp.Or(cmp.Compare(a.CreateAt, b.CreateAt), strings.Compare(a.Id, b.Id))
	})
	if len(posts) == 0 {
		return nil, notFound("this thread is gone")
	}
	s.hub.cache(posts...)
	root := cmp.Or(posts[0].RootId, posts[0].Id)
	v := threadView{RootID: root, ChannelID: posts[0].ChannelId, Posts: s.views(ctx, visiblePosts(posts))}
	following, err := s.client.ThreadFollowing(ctx, s.teamOf(v.ChannelID), root)
	v.Following, v.FollowKnown = following, err == nil
	return v, nil
}

func (s *Server) teamOf(channelID string) string {
	if ch, ok := s.hub.channel(channelID); ok {
		return ch.TeamId
	}
	return ""
}

type revisionView struct {
	At   int64  `json:"at"`
	Text string `json:"text"`
	HTML string `json:"html"`
}

// getHistory lists the versions of an edited message in the local cache, oldest
// first, ending with the current one.
func (s *Server) getHistory(r *http.Request) (any, error) {
	if s.store == nil {
		return nil, unavailable("edit history needs the local message cache")
	}
	id := r.PathValue("id")
	revs, err := s.store.Revisions(id)
	if err != nil {
		return nil, err
	}
	if cur, err := s.store.Post(id); err == nil && cur != nil && (len(revs) == 0 || revs[len(revs)-1].Message != cur.Message) {
		revs = append(revs, cur)
	}
	out := []revisionView{}
	for _, p := range revs {
		out = append(out, revisionView{At: max(p.EditAt, p.CreateAt), Text: safeterm.Text(hidden.Strip(p.Message)), HTML: s.render.message(p.Message)})
	}
	return out, nil
}

type toggle struct {
	On bool `json:"on"`
}

func (s *Server) react(r *http.Request) (any, error) {
	in, err := body[struct {
		Emoji string `json:"emoji"`
		On    bool   `json:"on"`
	}](r)
	if err != nil {
		return nil, err
	}
	name := strings.Trim(in.Emoji, ":")
	if name == "" {
		return nil, badRequest("no emoji given")
	}
	me := s.hub.self().Id
	if in.On {
		return nil, s.client.AddReaction(r.Context(), me, r.PathValue("id"), name)
	}
	return nil, s.client.RemoveReaction(r.Context(), me, r.PathValue("id"), name)
}

func (s *Server) pin(r *http.Request) (any, error) {
	in, err := body[toggle](r)
	if err != nil {
		return nil, err
	}
	if in.On {
		return nil, s.client.PinPost(r.Context(), r.PathValue("id"))
	}
	return nil, s.client.UnpinPost(r.Context(), r.PathValue("id"))
}

func (s *Server) save(r *http.Request) (any, error) {
	in, err := body[toggle](r)
	if err != nil {
		return nil, err
	}
	me, id := s.hub.self().Id, r.PathValue("id")
	if in.On {
		err = s.client.SavePost(r.Context(), me, id)
	} else {
		err = s.client.UnsavePost(r.Context(), me, id)
	}
	if err != nil {
		return nil, err
	}
	s.hub.mu.Lock()
	if in.On {
		s.hub.saved[id] = true
	} else {
		delete(s.hub.saved, id)
	}
	s.hub.mu.Unlock()
	return nil, nil
}

func (s *Server) follow(r *http.Request) (any, error) {
	in, err := body[toggle](r)
	if err != nil {
		return nil, err
	}
	p, err := s.client.Post(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return nil, s.client.SetThreadFollowing(r.Context(), s.teamOf(p.ChannelId), cmp.Or(p.RootId, p.Id), in.On)
}

func (s *Server) markUnread(r *http.Request) (any, error) {
	return nil, s.client.SetPostUnread(r.Context(), s.hub.self().Id, r.PathValue("id"))
}

func (s *Server) postAction(r *http.Request) (any, error) {
	in, err := body[struct {
		ActionID string `json:"action_id"`
		Selected string `json:"selected"`
		Cookie   string `json:"cookie"`
	}](r)
	if err != nil {
		return nil, err
	}
	return nil, s.client.DoPostSelect(r.Context(), r.PathValue("id"), in.ActionID, in.Selected, in.Cookie)
}

func (s *Server) getSaved(r *http.Request) (any, error) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	posts, err := s.client.SavedPosts(r.Context(), s.hub.self().Id, max(page, 0), savedPerPage)
	if err != nil {
		return nil, err
	}
	return map[string]any{"hits": s.located(r.Context(), posts), "more": len(posts) == savedPerPage}, nil
}

// locatedPost is a message shown away from its channel.
type locatedPost struct {
	Post   postView   `json:"post"`
	Path   string     `json:"path"`
	Before []postView `json:"before,omitempty"`
	After  []postView `json:"after,omitempty"`
}

func (s *Server) located(ctx context.Context, posts []*model.Post) []locatedPost {
	out := make([]locatedPost, 0, len(posts))
	for _, v := range s.views(ctx, posts) {
		out = append(out, locatedPost{Post: v, Path: s.hub.path(v.ChannelID)})
	}
	return out
}

func (s *Server) locatedHits(ctx context.Context, hits []store.SearchHit) []locatedPost {
	var all []*model.Post
	for _, h := range hits {
		all = slices.Concat(all, []*model.Post{h.Match}, h.Before, h.After)
	}
	views := s.localViews(ctx, all, namesWait)
	take := func(n int) []postView {
		part := views[:n:n]
		views = views[n:]
		return part
	}
	out := make([]locatedPost, 0, len(hits))
	for _, h := range hits {
		out = append(out, locatedPost{Post: take(1)[0], Path: s.hub.path(h.Match.ChannelId), Before: take(len(h.Before)), After: take(len(h.After))})
	}
	return out
}

type dialogView struct {
	URL         string          `json:"url"`
	CallbackID  string          `json:"callback_id"`
	State       string          `json:"state"`
	Title       string          `json:"title"`
	Intro       string          `json:"intro,omitempty"` // HTML
	Submit      string          `json:"submit"`
	NotifyClose bool            `json:"notify_on_cancel"`
	Elements    []dialogElement `json:"elements"`
}

type dialogElement struct {
	Name        string       `json:"name"`
	Label       string       `json:"label"`
	Type        string       `json:"type"`
	SubType     string       `json:"subtype,omitempty"`
	Default     string       `json:"default,omitempty"`
	Placeholder string       `json:"placeholder,omitempty"`
	Help        string       `json:"help,omitempty"`
	Optional    bool         `json:"optional,omitempty"`
	MinLength   int          `json:"min_length,omitempty"`
	MaxLength   int          `json:"max_length,omitempty"`
	Source      string       `json:"source,omitempty"` // users or channels
	Options     []optionView `json:"options,omitempty"`
}

func (s *Server) dialogView(req model.OpenDialogRequest) dialogView {
	d := req.Dialog
	v := dialogView{
		URL: req.URL, CallbackID: d.CallbackId, State: d.State, Title: safeterm.Line(d.Title), Intro: s.render.message(d.IntroductionText),
		Submit: cmp.Or(safeterm.Line(d.SubmitLabel), "Submit"), NotifyClose: d.NotifyOnCancel, Elements: []dialogElement{},
	}
	for _, e := range d.Elements {
		el := dialogElement{
			Name: e.Name, Label: safeterm.Line(e.DisplayName), Type: e.Type, SubType: e.SubType, Default: e.Default, Placeholder: safeterm.Line(e.Placeholder),
			Help: safeterm.Text(e.HelpText), Optional: e.Optional, MinLength: e.MinLength, MaxLength: e.MaxLength, Source: e.DataSource,
		}
		for _, o := range e.Options {
			el.Options = append(el.Options, optionView{Text: safeterm.Line(o.Text), Value: o.Value})
		}
		v.Elements = append(v.Elements, el)
	}
	return v
}

func (s *Server) submitDialog(r *http.Request) (any, error) {
	in, err := body[model.SubmitDialogRequest](r)
	if err != nil {
		return nil, err
	}
	in.Type, in.UserId, in.TeamId = "dialog_submission", s.hub.self().Id, s.hub.commandTeam(in.ChannelId)
	resp, err := s.client.SubmitDialog(r.Context(), &in)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, nil
	}
	return map[string]any{"error": resp.Error, "errors": resp.Errors}, nil
}

// since is the moment d ago in Mattermost's milliseconds.
func since(d time.Duration) int64 { return time.Now().Add(-d).UnixMilli() }
