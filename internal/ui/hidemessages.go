package ui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/config"
)

// Hidden messages (hide_messages in config.yaml) are left out of the transcript
// and the unread feed: a bot's "requested your review" once it carries the
// check that says it's handled. Purely local — nothing is sent to the server,
// and the post stays in the cache and in search.
//
// A hidden post stays in m.posts and renders as zero rows. The slice's ends are
// the cursors history paging fetches from, so dropping posts from it would leave
// scroll-up refetching the same page forever once a whole page is hidden.

// hideRule is one compiled hide_messages entry. Every condition set on it must
// hold; an empty one matches anything.
type hideRule struct {
	authors   []string
	message   *regexp.Regexp
	reactions []string
}

func compileHideRules(cfgs []config.HideMessageConfig) ([]hideRule, error) {
	var out []hideRule
	for i, c := range cfgs {
		var r hideRule
		for _, a := range c.Author {
			if a = strings.TrimPrefix(strings.TrimSpace(a), "@"); a != "" {
				r.authors = append(r.authors, a)
			}
		}
		for _, e := range c.Reaction {
			if e = strings.Trim(strings.TrimSpace(e), ":"); e != "" {
				r.reactions = append(r.reactions, e)
			}
		}
		if c.Message != "" {
			re, err := regexp.Compile(c.Message)
			if err != nil {
				return nil, fmt.Errorf("entry %d: message: %w", i+1, err)
			}
			r.message = re
		}
		if len(r.authors) == 0 && len(r.reactions) == 0 && r.message == nil {
			return nil, fmt.Errorf("entry %d: needs at least one of author, message or reaction (it would hide everything)", i+1)
		}
		out = append(out, r)
	}
	return out, nil
}

// CheckHideMessages reports a hide_messages entry that can't work, so the app
// refuses to start on it instead of silently not hiding (see CheckKeybindings).
func CheckHideMessages(cfg *config.Config) error {
	if cfg == nil {
		return nil
	}
	_, err := compileHideRules(cfg.HideMessages)
	return err
}

// matches runs on every loaded post per render, so the regexp goes last.
func (r *hideRule) matches(p *model.Post, author string) bool {
	if len(r.authors) > 0 && !slices.ContainsFunc(r.authors, func(a string) bool { return strings.EqualFold(a, author) }) {
		return false
	}
	if len(r.reactions) > 0 {
		if p.Metadata == nil || !slices.ContainsFunc(p.Metadata.Reactions, func(x *model.Reaction) bool {
			return x != nil && slices.Contains(r.reactions, x.EmojiName)
		}) {
			return false
		}
	}
	return r.message == nil || r.message.MatchString(p.Message)
}

// postHidden reports whether hide_messages keeps p off the screen. An
// unconfirmed own send (no Id yet) never is, nor is the post a search hit or
// permalink jumped to: you asked for that one by name.
func (m *Model) postHidden(p *model.Post) bool {
	if len(m.hideRules) == 0 || p == nil || p.Id == "" || p.Id == m.hideRevealID {
		return false
	}
	author := m.userNames[p.UserId]
	for i := range m.hideRules {
		if m.hideRules[i].matches(p, author) {
			return true
		}
	}
	return false
}

// nextVisiblePost returns the index of the nearest shown post from i in
// direction dir (-1 up, +1 down), not counting i itself, or -1.
func (m *Model) nextVisiblePost(i, dir int) int {
	for i += dir; i >= 0 && i < len(m.posts); i += dir {
		if !m.postHidden(m.posts[i]) {
			return i
		}
	}
	return -1
}

// selAtTail reports whether the selection is on the newest shown post of the
// loaded window.
func (m *Model) selAtTail() bool { return m.nextVisiblePost(m.postIdx, 1) < 0 }

// settleSelection moves a selection that landed on a hidden post to a shown
// one: onwards in the direction it was travelling since the last render, else
// back the other way. With every loaded post hidden it stays put.
func (m *Model) settleSelection() {
	if len(m.hideRules) == 0 || m.postIdx < 0 || m.postIdx >= len(m.posts) || !m.postHidden(m.posts[m.postIdx]) {
		return
	}
	dir := -1
	if from := m.postIndexByID(m.msgsRenderSel); from >= 0 && from <= m.postIdx {
		dir = 1
	}
	for _, d := range []int{dir, -dir} {
		if i := m.nextVisiblePost(m.postIdx, d); i >= 0 {
			m.postIdx = i
			return
		}
	}
}

// dropHiddenFromFeed filters a feed build, dropping channels whose every unread
// message is hidden.
func (m *Model) dropHiddenFromFeed(entries []feedEntry) []feedEntry {
	if len(m.hideRules) == 0 {
		return entries
	}
	out := entries[:0]
	for _, e := range entries {
		had := len(e.unread) > 0
		e.unread = slices.DeleteFunc(e.unread, m.postHidden)
		e.context = slices.DeleteFunc(e.context, m.postHidden)
		if had && len(e.unread) == 0 {
			continue
		}
		out = append(out, e)
	}
	return out
}

// feedHideOnReaction drops a feed message that a live reaction just made match
// a hide rule. The feed holds its own copies of posts, which addLocalReaction
// doesn't reach.
func (m *Model) feedHideOnReaction(r *model.Reaction) {
	if len(m.hideRules) == 0 {
		return
	}
	lists := [][]*model.Post{m.feed.pending}
	for _, e := range m.feed.entries {
		lists = append(lists, e.unread)
	}
	for _, list := range lists {
		for _, p := range list {
			if p.Id != r.PostId {
				continue
			}
			probe := p.Clone()
			if probe.Metadata == nil {
				probe.Metadata = &model.PostMetadata{}
			} else {
				md := *probe.Metadata
				probe.Metadata = &md
			}
			probe.Metadata.Reactions = append(slices.Clone(probe.Metadata.Reactions), r)
			if m.postHidden(probe) {
				m.feedRemovePost(p.Id)
			}
			return
		}
	}
}
