package demo

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

const (
	pollBot      = "matterpoll"
	typingTime   = 1500 * time.Millisecond
	chatterEvery = 45 * time.Second
)

// execute runs the demo's slash commands.
func (s *Server) execute(r *http.Request) (any, error) {
	in := read[model.CommandArgs](r)
	name, args, _ := strings.Cut(strings.TrimPrefix(in.Command, "/"), " ")
	answer := func(text string) (any, error) {
		return &model.CommandResponse{ResponseType: model.CommandResponseTypeEphemeral, Text: text}, nil
	}
	switch name {
	case "me":
		p := &model.Post{UserId: s.me, ChannelId: in.ChannelId, Type: model.PostTypeMe, Message: "*" + args + "*"}
		p.AddProp("message", args)
		s.addPost(p)
		return answer("")
	case "away":
		s.statuses[s.me] = model.StatusAway
		s.emit(model.WebsocketEventStatusChange, "", map[string]any{"user_id": s.me, "status": model.StatusAway})
		return answer("You are now away")
	case "poll":
		parts := strings.Split(strings.Trim(args, `"`), `" "`)
		if len(parts) < 3 {
			return answer(`Usage: /poll "Question" "Answer 1" "Answer 2"`)
		}
		s.addPoll(in.ChannelId, parts[0], parts[1:])
		return answer("")
	case "standup":
		s.emit(model.WebsocketEventOpenDialog, "", map[string]any{"dialog": s.standup()})
		return answer("")
	}
	return nil, apiError{http.StatusNotFound, fmt.Sprintf("Command with a trigger of '/%s' not found.", name)}
}

func (s *Server) addPoll(channel, question string, answers []string) *model.Post {
	p := &model.Post{UserId: s.user(pollBot), ChannelId: channel}
	p.AddProp("poll", map[string]any{"question": question, "answers": answers, "votes": map[string]string{}})
	s.drawPoll(p)
	return s.addPost(p)
}

func (s *Server) drawPoll(p *model.Post) {
	poll := p.GetProp("poll").(map[string]any)
	votes := poll["votes"].(map[string]string)
	var actions []*model.PostAction
	for i, a := range poll["answers"].([]string) {
		n := 0
		for _, v := range votes {
			if v == a {
				n++
			}
		}
		actions = append(actions, &model.PostAction{Id: fmt.Sprintf("vote%d", i), Type: model.PostActionTypeButton, Name: fmt.Sprintf("%s (%d)", a, n)})
	}
	actions = append(actions,
		&model.PostAction{Id: "end", Type: model.PostActionTypeButton, Name: "End poll", Style: "danger"},
		&model.PostAction{Id: "remind", Type: model.PostActionTypeSelect, Name: "Remind me…", Options: []*model.PostActionOptions{{Text: "In an hour", Value: "1h"}, {Text: "Tomorrow", Value: "1d"}}},
	)
	p.AddProp("attachments", []*model.MessageAttachment{{
		Color: "#4a90d9", AuthorName: "Matterpoll", Title: poll["question"].(string), Text: fmt.Sprintf("**Total votes**: %d", len(votes)), Actions: actions,
	}})
}

// act handles a press on a poll's button.
func (s *Server) act(r *http.Request, p *model.Post) (any, error) {
	poll, ok := p.GetProp("poll").(map[string]any)
	if !ok {
		return nil, errMissing
	}
	action := r.PathValue("action")
	var n int
	switch {
	case action == "end":
		s.emit(model.WebsocketEventOpenDialog, "", map[string]any{"dialog": &model.OpenDialogRequest{
			URL: "/demo/poll/end", Dialog: model.Dialog{CallbackId: "end", State: p.Id, Title: "End poll", IntroductionText: "The poll closes and everybody sees the **result**.", SubmitLabel: "End poll"},
		}})
	case action == "remind":
		s.whisper(p.ChannelId, "I will remind you.")
	default:
		answers := poll["answers"].([]string)
		if _, err := fmt.Sscanf(action, "vote%d", &n); err != nil || n >= len(answers) {
			return nil, errMissing
		}
		poll["votes"].(map[string]string)[s.me] = answers[n]
		s.drawPoll(p)
		s.emitPost(model.WebsocketEventPostEdited, p, nil)
		s.whisper(p.ChannelId, "Your vote has been counted.")
	}
	return nil, nil
}

// whisper shows a message to the user alone.
func (s *Server) whisper(channel, text string) {
	s.emitPost(model.WebsocketEventEphemeralMessage, &model.Post{
		Id: model.NewId(), UserId: s.user(pollBot), ChannelId: channel, Type: model.PostTypeEphemeral, Message: text, CreateAt: s.now(),
	}, nil)
}

func (s *Server) standup() *model.OpenDialogRequest {
	return &model.OpenDialogRequest{URL: "/demo/standup", Dialog: model.Dialog{
		CallbackId: "standup", Title: "Stand-up", IntroductionText: "What is everybody up to today?", SubmitLabel: "Post it",
		Elements: []model.DialogElement{
			{Name: "today", DisplayName: "Today", Type: "textarea", Placeholder: "What are you working on?", MaxLength: 500},
			{Name: "mood", DisplayName: "Mood", Type: "select", Options: []*model.PostActionOptions{{Text: "Sunny", Value: "sunny"}, {Text: "Cloudy", Value: "cloudy"}}},
			{Name: "blocked", DisplayName: "Blocked", Type: "bool", Placeholder: "I am waiting for somebody", Optional: true},
		},
	}}
}

func (s *Server) submitDialog(r *http.Request) (any, error) {
	in := read[model.SubmitDialogRequest](r)
	switch in.CallbackId {
	case "end":
		if p := s.posts[in.State]; p != nil {
			p.AddProp("attachments", []*model.MessageAttachment{{Color: "#4a90d9", Title: "The poll has ended", Text: "Thank you for voting."}})
			s.emitPost(model.WebsocketEventPostEdited, p, nil)
		}
	case "standup":
		today, _ := in.Submission["today"].(string)
		if strings.TrimSpace(today) == "" {
			return &model.SubmitDialogResponse{Errors: map[string]string{"today": "Tell us something."}}, nil
		}
		s.addPost(&model.Post{UserId: s.me, ChannelId: in.ChannelId, Message: "**Stand-up**: " + today})
	}
	return &model.SubmitDialogResponse{}, nil
}

func (s *Server) user(name string) string {
	for id, u := range s.users {
		if u.Username == name {
			return id
		}
	}
	return ""
}

var (
	answers = []string{"On it!", "Good point, let me look at that.", "Ha, exactly what I was thinking :smile:", "Can we talk about this after lunch?", "Done. Could you check it once more?", "\\o/ :tada:"}
	chatter = []string{"The new berth planner is live on staging, have a look when you can.", "Who has the key of the meeting room?", "Coffee machine works again :coffee:", "Reminder: the harbour tour starts at 15:00.", "Nice numbers this week, everybody."}
)

// answerLater lets the other side of a direct message type and reply.
func (s *Server) answerLater(p *model.Post) {
	ch := s.channels[p.ChannelId]
	if !s.opt.Live || ch.Type != model.ChannelTypeDirect {
		return
	}
	for id := range s.members[ch.Id] {
		if id != s.me {
			go s.say(ch.Id, id, p.RootId, answers[rand.IntN(len(answers))])
		}
	}
}

func (s *Server) wait(d time.Duration) bool {
	select {
	case <-s.stop:
		return false
	case <-time.After(d):
		return true
	}
}

// say shows user typing for a moment, then posts text.
func (s *Server) say(channel, user, root, text string) {
	if !s.wait(typingTime / 2) {
		return
	}
	s.mu.Lock()
	s.emit(model.WebsocketEventTyping, channel, map[string]any{"user_id": user, "parent_id": root})
	s.mu.Unlock()
	if !s.wait(typingTime) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.channels[channel] != nil {
		s.addPost(&model.Post{UserId: user, ChannelId: channel, RootId: root, Message: text})
	}
}

func (s *Server) live() {
	for i := 0; s.wait(chatterEvery); i++ {
		s.mu.Lock()
		var channels []string
		for id, ch := range s.channels {
			if ch.Type == model.ChannelTypeOpen && s.members[id][s.me] != nil {
				channels = append(channels, id)
			}
		}
		slices.Sort(channels)
		channel := channels[i%len(channels)]
		var speaker string
		for id := range s.members[channel] {
			if id != s.me && !s.users[id].IsBot {
				speaker = id
			}
		}
		s.mu.Unlock()
		if speaker != "" {
			s.say(channel, speaker, "", chatter[i%len(chatter)])
		}
	}
}
