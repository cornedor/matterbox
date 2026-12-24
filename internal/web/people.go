package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

const (
	userLimit    = 50
	pictureCache = "private, max-age=86400"
)

func (s *Server) peopleRoutes() {
	s.api("GET /users", s.findUsers)
	s.api("GET /users/{id}", s.getUser)
	s.api("PUT /status", s.putStatus)
	s.api("PUT /custom-status", s.putCustomStatus)
	s.mux.HandleFunc("GET /api/avatar/{id}", s.serveAvatar)
}

// findUsers completes an @mention within a channel, or finds anyone on the
// server when no channel is given.
func (s *Server) findUsers(r *http.Request) (any, error) {
	q := r.URL.Query()
	var users []*model.User
	var err error
	if ch := q.Get("channel"); ch != "" && !strings.HasPrefix(ch, combinedPrefix) {
		users, err = s.client.Autocomplete(r.Context(), s.hub.commandTeam(ch), ch, q.Get("q"), userLimit)
	} else {
		users, err = s.client.SearchUsers(r.Context(), q.Get("q"), userLimit)
	}
	if err != nil {
		return nil, err
	}
	s.hub.remember(users)
	out := []person{}
	for _, u := range users {
		if p, ok := s.hub.person(u.Id); ok && !p.Inactive {
			out = append(out, p)
		}
	}
	return out, nil
}

type profileView struct {
	person
	Email     string `json:"email,omitempty"`
	Timezone  string `json:"timezone,omitempty"`
	LocalTime string `json:"local_time,omitempty"`
	Roles     string `json:"roles,omitempty"`
	CreateAt  int64  `json:"create_at"`
}

// getUser is a user's profile, by id or by username.
func (s *Server) getUser(r *http.Request) (any, error) {
	ctx, id := r.Context(), r.PathValue("id")
	var u *model.User
	if model.IsValidId(id) {
		users, err := s.client.UsersByIDs(ctx, []string{id})
		if err != nil {
			return nil, err
		}
		if len(users) > 0 {
			u = users[0]
		}
	}
	if u == nil {
		var err error
		if u, err = s.client.UserByUsername(ctx, strings.TrimPrefix(id, "@")); err != nil {
			return nil, err
		}
	}
	s.hub.remember([]*model.User{u})
	s.hub.fetchStatuses(ctx, []string{u.Id})
	p, _ := s.hub.person(u.Id)
	v := profileView{person: p, Email: u.Email, CreateAt: u.CreateAt, Timezone: u.GetPreferredTimezone()}
	if strings.Contains(u.Roles, model.SystemAdminRoleId) {
		v.Roles = "System admin"
	}
	if loc, err := time.LoadLocation(v.Timezone); err == nil && v.Timezone != "" {
		v.LocalTime = time.Now().In(loc).Format("15:04")
	}
	return v, nil
}

func (s *Server) putStatus(r *http.Request) (any, error) {
	in, err := body[struct {
		Status string `json:"status"`
	}](r)
	if err != nil {
		return nil, err
	}
	switch in.Status {
	case model.StatusOnline, model.StatusAway, model.StatusDnd, model.StatusOffline:
	default:
		return nil, badRequest("status must be online, away, dnd or offline")
	}
	me := s.hub.self().Id
	if err := s.client.UpdateStatus(r.Context(), me, in.Status); err != nil {
		return nil, err
	}
	s.hub.fetchStatuses(r.Context(), []string{me})
	return nil, nil
}

// putCustomStatus sets the emoji and text beside the user's name; both empty
// clears it.
func (s *Server) putCustomStatus(r *http.Request) (any, error) {
	in, err := body[struct {
		Emoji   string `json:"emoji"`
		Text    string `json:"text"`
		Minutes int    `json:"minutes"` // 0 = until cleared
	}](r)
	if err != nil {
		return nil, err
	}
	ctx, me := r.Context(), s.hub.self().Id
	cs := &model.CustomStatus{Emoji: strings.Trim(in.Emoji, ":"), Text: strings.TrimSpace(in.Text)}
	if in.Minutes > 0 {
		cs.Duration = "date_and_time"
		cs.ExpiresAt = time.Now().Add(time.Duration(in.Minutes) * time.Minute)
	}
	if cs.Emoji == "" && cs.Text == "" {
		err = s.client.ClearCustomStatus(ctx, me)
	} else {
		err = s.client.UpdateCustomStatus(ctx, me, cs)
	}
	if err != nil {
		return nil, err
	}
	users, err := s.client.UsersByIDs(ctx, []string{me})
	if err != nil {
		return nil, err
	}
	s.hub.remember(users)
	p, _ := s.hub.person(me)
	s.hub.out.send("person", p)
	return nil, nil
}

// serveAvatar proxies a profile picture; the browser adds the picture's age to
// the URL, so it may keep it.
func (s *Server) serveAvatar(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	b, err := s.files.get(r.Context(), "avatar:"+id+":"+r.URL.Query().Get("v"), func(ctx context.Context) ([]byte, error) { return s.client.ProfileImage(ctx, id) })
	if err != nil {
		s.refuse(w, r, err)
		return
	}
	s.serveImage(w, r, b)
}

// serveImage writes bytes that must be a bitmap: an SVG would run as a page.
func (s *Server) serveImage(w http.ResponseWriter, r *http.Request, b []byte) {
	ct := http.DetectContentType(b)
	if !strings.HasPrefix(ct, "image/") {
		s.refuse(w, r, httpError{http.StatusUnsupportedMediaType, "not an image"})
		return
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Content-Length", strconv.Itoa(len(b)))
	h.Set("Cache-Control", pictureCache)
	_, _ = w.Write(b)
}
