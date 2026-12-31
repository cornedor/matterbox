package ui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/config"
)

const reviewText = ":eyes: `bob` requested your review on [x!1](https://git.example.com/x/-/merge_requests/1)"

var reviewRule = config.HideMessageConfig{
	Author:   config.StringList{"@gitlab-bot"},
	Message:  "requested your review",
	Reaction: config.StringList{":white_check_mark:"},
}

func checked(p *model.Post) *model.Post {
	p.Metadata = &model.PostMetadata{Reactions: []*model.Reaction{{UserId: "ubot", PostId: p.Id, EmojiName: "white_check_mark"}}}
	return p
}

func botPost(id string, at int64, msg string) *model.Post {
	return &model.Post{Id: id, ChannelId: "c", UserId: "ubot", CreateAt: at * 1000, Message: msg}
}

func hideModel(t *testing.T, posts ...*model.Post) Model {
	t.Helper()
	m := newTestModel()
	m.me = &model.User{Id: "me"}
	m.userNames = map[string]string{"ubot": "gitlab-bot", "ualice": "alice"}
	rules, err := compileHideRules([]config.HideMessageConfig{reviewRule})
	if err != nil {
		t.Fatal(err)
	}
	m.hideRules = rules
	m.openChannelID = "c"
	m.teamIdx = m.firstTeamTabIdx()
	m.focus = focusMessages
	m.msgsView.SetWidth(100)
	m.msgsView.SetHeight(20)
	m.posts = posts
	m.postIdx = len(posts) - 1
	m.renderMessages()
	return m
}

func selected(m Model) string { return m.posts[m.postIdx].Id }

func TestHideRuleNeedsEveryCondition(t *testing.T) {
	m := hideModel(t)
	alice := checked(botPost("p", 1, reviewText))
	alice.UserId = "ualice"
	for name, tc := range map[string]struct {
		p    *model.Post
		want bool
	}{
		"all three":     {checked(botPost("p", 1, reviewText)), true},
		"no reaction":   {botPost("p", 1, reviewText), false},
		"other text":    {checked(botPost("p", 1, "pipeline failed")), false},
		"other author":  {alice, false},
		"own send stub": {checked(botPost("", 1, reviewText)), false},
	} {
		if got := m.postHidden(tc.p); got != tc.want {
			t.Errorf("%s: hidden = %v, want %v", name, got, tc.want)
		}
	}
}

func TestCheckHideMessages(t *testing.T) {
	for name, c := range map[string]config.HideMessageConfig{
		"no conditions": {},
		"blank author":  {Author: config.StringList{"@"}},
		"bad regexp":    {Message: "("},
	} {
		if CheckHideMessages(&config.Config{HideMessages: []config.HideMessageConfig{c}}) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := CheckHideMessages(&config.Config{HideMessages: []config.HideMessageConfig{reviewRule}}); err != nil {
		t.Errorf("valid rule rejected: %v", err)
	}
}

// The check arriving live takes the message off screen and the selection moves
// to a message that is still there.
func TestReactionHidesOpenMessage(t *testing.T) {
	m := hideModel(t, botPost("a", 1, "first"), botPost("b", 2, reviewText))
	if !strings.Contains(m.msgsView.View(), "requested your review") {
		t.Fatal("unchecked review request should be shown")
	}
	raw, _ := json.Marshal(model.Reaction{UserId: "ubot", PostId: "b", EmojiName: "white_check_mark"})
	ev := model.NewWebSocketEvent(model.WebsocketEventReactionAdded, "", "c", "", nil, "")
	ev.Add("reaction", string(raw))
	m.applyReactionEvent(ev, true)
	if v := m.msgsView.View(); strings.Contains(v, "requested your review") || !strings.Contains(v, "first") {
		t.Errorf("after the check, view = %q", v)
	}
	if selected(m) != "a" {
		t.Errorf("selected %q, want a", selected(m))
	}
	m.applyReactionEvent(ev, false)
	if !strings.Contains(m.msgsView.View(), "requested your review") {
		t.Error("removing the check should bring the message back")
	}
}

func TestArrowsSkipHidden(t *testing.T) {
	m := hideModel(t,
		botPost("a", 1, "first"),
		checked(botPost("h1", 2, reviewText)),
		checked(botPost("h2", 3, reviewText)),
		botPost("b", 4, "second"),
		checked(botPost("h3", 5, reviewText)),
	)
	if selected(m) != "b" {
		t.Fatalf("opened on %q, want the newest shown post b", selected(m))
	}
	if !m.selAtTail() {
		t.Error("b is the newest shown post, so the selection is at the tail")
	}
	next, _ := m.handleMessagesKey(tea.KeyPressMsg{Code: tea.KeyUp})
	m = next.(Model)
	if selected(m) != "a" {
		t.Errorf("up: %q, want a", selected(m))
	}
	next, _ = m.handleMessagesKey(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	if selected(m) != "b" {
		t.Errorf("down: %q, want b", selected(m))
	}
	// Nothing shown below b: down leaves for the composer, as at the live tail.
	next, _ = m.handleMessagesKey(tea.KeyPressMsg{Code: tea.KeyDown})
	if got := next.(Model).focus; got != focusInput {
		t.Errorf("down past the last shown post: focus %v, want the composer", got)
	}
}

// Up on the first shown post pages older history in even when hidden posts sit
// above it, and a page that is hidden entirely still moves the paging cursor.
func TestUpPagesPastHiddenPosts(t *testing.T) {
	old := botPost("old", 1, "ancient")
	h0 := checked(botPost("h0", 2, reviewText))
	m := hideModel(t, checked(botPost("h1", 3, reviewText)), botPost("a", 4, "first"))
	m.store = openSeededStore(t, old, h0)
	next, _ := m.handleMessagesKey(tea.KeyPressMsg{Code: tea.KeyUp})
	m = next.(Model)
	if m.posts[0].Id != "old" || selected(m) != "old" {
		t.Errorf("head %q selected %q, want old for both", m.posts[0].Id, selected(m))
	}
}

func TestJumpRevealsHiddenPost(t *testing.T) {
	m := hideModel(t, botPost("a", 1, "first"), checked(botPost("h", 2, reviewText)), botPost("b", 3, "last"))
	m.pendingJumpPostID = "h"
	m.jumpToPendingPost()
	if selected(m) != "h" || !strings.Contains(m.msgsView.View(), "requested your review") {
		t.Errorf("selected %q; a jump must show its target", selected(m))
	}
}

// A permalink or pin whose post is already in the loaded window takes the short
// path that only moves the selection.
func TestJumpWithinWindowRevealsHiddenPost(t *testing.T) {
	m := hideModel(t, botPost("a", 1, "first"), checked(botPost("h", 2, reviewText)), botPost("b", 3, "last"))
	next, _ := m.jumpToChannelPost("c", "h")
	m = next.(Model)
	if selected(m) != "h" || !strings.Contains(m.msgsView.View(), "requested your review") {
		t.Errorf("selected %q; a jump must show its target", selected(m))
	}
}

func TestDividerMovesOffHiddenAnchor(t *testing.T) {
	m := hideModel(t, botPost("a", 1, "first"), checked(botPost("h", 2, reviewText)), botPost("b", 3, "last"))
	plain := m.msgRowStarts[3]
	m.unreadDividerID = "h"
	m.renderMessages()
	if got := m.msgRowStarts[3]; got != plain+1 {
		t.Errorf("rows with divider = %d, want %d", got, plain+1)
	}
	if m.msgRowStarts[1] != m.msgRowStarts[2] {
		t.Error("the hidden post takes up rows")
	}
}

func TestEverythingHidden(t *testing.T) {
	m := hideModel(t, checked(botPost("h", 1, reviewText)))
	if !strings.Contains(m.msgsView.View(), "hide_messages") {
		t.Errorf("view = %q, want the placeholder", m.msgsView.View())
	}
}

func TestFeedLeavesHiddenOut(t *testing.T) {
	m := hideModel(t)
	next, _ := m.applyFeedResults(feedLoadedMsg{seq: m.feed.seq, entries: []feedEntry{
		{channelID: "c", unread: []*model.Post{checked(botPost("h", 1, reviewText)), botPost("r", 2, reviewText)}},
		{channelID: "d", unread: []*model.Post{checked(botPost("h2", 1, reviewText))}},
	}})
	m = next.(Model)
	if len(m.feed.entries) != 1 || len(m.feed.entries[0].unread) != 1 || m.feed.entries[0].unread[0].Id != "r" {
		t.Fatalf("feed = %+v, want only r", m.feed.entries)
	}
	m.feedHideOnReaction(&model.Reaction{UserId: "ubot", PostId: "r", EmojiName: "white_check_mark"})
	if len(m.feed.entries) != 0 {
		t.Errorf("feed = %+v, want empty once r is checked", m.feed.entries)
	}
}

func BenchmarkRenderMessagesHide(b *testing.B) {
	for _, rules := range []int{0, 1} {
		b.Run(fmt.Sprintf("rules=%d", rules), func(b *testing.B) {
			m := newTestModel()
			m.userNames = map[string]string{"ubot": "gitlab-bot"}
			m.msgsView.SetWidth(100)
			m.msgsView.SetHeight(40)
			if rules > 0 {
				// Message-only: the regexp runs on every post.
				m.hideRules, _ = compileHideRules([]config.HideMessageConfig{{Message: "(?i)never (matches|this)"}})
			}
			for i := range maxLoadedPosts {
				m.posts = append(m.posts, botPost(fmt.Sprintf("p%d", i), int64(i), reviewText))
			}
			m.renderMessages()
			for b.Loop() {
				m.renderMessages()
			}
		})
	}
}
