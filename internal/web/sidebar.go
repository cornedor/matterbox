package web

import (
	"cmp"
	"slices"
	"strings"

	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/config"
	"matterbox/internal/hidden"
	"matterbox/internal/safeterm"
)

// Ids of the rows and tabs that exist only here, spelled as the TUI spells them.
const (
	combinedPrefix  = "combined:"
	localTeamPrefix = "localteam:"
	localDMPrefix   = "localdm:"
	dmTab           = "dm"
)

// channelRef is a "team/channel" from the config.
type channelRef struct{ team, name string }

func parseChannelRef(s string) (channelRef, bool) {
	team, name, ok := strings.Cut(strings.ToLower(strings.TrimSpace(s)), "/")
	return channelRef{team, name}, ok && team != "" && name != ""
}

// combinedChannel is a read-only merged timeline of several conversations
// (combined_channels in the config).
type combinedChannel struct {
	name        string
	members     map[string]bool // usernames, lower case
	channels    []channelRef
	hideMembers bool
}

func (c combinedChannel) id() string { return combinedPrefix + c.name }

func newCombined(cfgs []config.CombinedChannelConfig) []combinedChannel {
	var out []combinedChannel
	for _, cfg := range cfgs {
		c := combinedChannel{name: strings.TrimSpace(cfg.Name), members: usernameSet(cfg.Members), hideMembers: cfg.HideMembers}
		for _, s := range cfg.Channels {
			if ref, ok := parseChannelRef(s); ok {
				c.channels = append(c.channels, ref)
			}
		}
		isDuplicate := slices.ContainsFunc(out, func(o combinedChannel) bool { return o.name == c.name })
		if c.name != "" && !isDuplicate && len(c.members)+len(c.channels) > 0 {
			out = append(out, c)
		}
	}
	return out
}

func usernameSet(names []string) map[string]bool {
	set := map[string]bool{}
	for _, n := range names {
		if n = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(n), "@")); n != "" {
			set[n] = true
		}
	}
	return set
}

// localTeam is a tab of the user's own making (local_teams in the config).
type localTeam struct {
	name     string
	hide     bool
	members  []string
	set      map[string]bool
	channels []channelRef
	aliases  []string
	combined []string
}

func newLocalTeams(cfgs []config.LocalTeamConfig) []localTeam {
	var out []localTeam
	for _, cfg := range cfgs {
		t := localTeam{name: strings.TrimSpace(cfg.Name), hide: cfg.Hide, set: usernameSet(cfg.Members), combined: cfg.Combined}
		for _, m := range cfg.Members {
			if m = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(m), "@")); m != "" && !slices.Contains(t.members, m) {
				t.members = append(t.members, m)
			}
		}
		for _, c := range cfg.Channels {
			if ref, ok := parseChannelRef(c.Channel); ok {
				t.channels = append(t.channels, ref)
				t.aliases = append(t.aliases, strings.TrimSpace(c.Name))
			}
		}
		isDuplicate := slices.ContainsFunc(out, func(o localTeam) bool { return strings.EqualFold(o.name, t.name) })
		if t.name != "" && !isDuplicate {
			out = append(out, t)
		}
	}
	return out
}

// channelView is one sidebar row.
type channelView struct {
	channelState
	Type    string `json:"type"`
	TeamID  string `json:"team_id,omitempty"`
	Name    string `json:"name"`
	Label   string `json:"label"`
	LabelFX string `json:"label_fx,omitempty"` // HTML, when the name carries text effects
	// DisplayName is the channel's own name where Label shows the user's alias.
	DisplayName string `json:"display_name,omitempty"`
	OwnName     string `json:"own_name,omitempty"` // the user's name for a group
	Header      string `json:"header,omitempty"`   // HTML
	Purpose     string `json:"purpose,omitempty"`
	// HeaderText is the header's markdown, for the edit form.
	HeaderText string   `json:"header_text,omitempty"`
	Partner    string   `json:"partner,omitempty"`
	Members    []string `json:"members,omitempty"` // of a combined channel: the channels it merges
	Default    bool     `json:"default,omitempty"` // town square: can't be left or archived
	CreateAt   int64    `json:"create_at,omitempty"`
}

// tabView is one tab of the top bar with its channels in display order.
type tabView struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"` // team, dm or local
	Slug     string   `json:"slug,omitempty"`
	Channels []string `json:"channels"`
}

type sidebarView struct {
	Tabs     []tabView              `json:"tabs"`
	Channels map[string]channelView `json:"channels"`
	People   map[string]person      `json:"people"`
}

// sidebar is the layout with the channel headers rendered, which must not
// happen under the lock.
func (h *hub) sidebar() sidebarView {
	v := h.layout()
	for id, cv := range v.Channels {
		cv.Header = h.s.render.inline(cv.HeaderText)
		v.Channels[id] = cv
	}
	return v
}

// layout lays the channels out over the tabs: the direct messages, then the
// teams, real and local.
func (h *hub) layout() sidebarView {
	h.mu.RLock()
	defer h.mu.RUnlock()
	v := sidebarView{Channels: map[string]channelView{}, People: map[string]person{h.me.Id: h.people[h.me.Id]}}
	byTeam := map[string][]string{}
	for id, ch := range h.channels {
		cv := h.channelView(ch)
		if cv.Partner != "" {
			v.People[cv.Partner] = h.people[cv.Partner]
		}
		v.Channels[id] = cv
		byTeam[ch.TeamId] = append(byTeam[ch.TeamId], id)
	}
	hidden := map[string]bool{}
	var combinedIDs []string
	for _, c := range h.combined {
		members := h.combinedMembers(c)
		v.Channels[c.id()] = channelView{channelState: channelState{ID: c.id()}, Type: "combined", Name: c.name, Label: safeterm.Line(c.name), Members: members}
		combinedIDs = append(combinedIDs, c.id())
		if c.hideMembers {
			for _, id := range members {
				hidden[id] = hidden[id] || v.Channels[id].TeamID == ""
			}
		}
	}
	for _, t := range h.localTeams {
		ids := h.localTeamChannels(t, v.Channels)
		v.Tabs = append(v.Tabs, tabView{ID: localTeamPrefix + t.name, Name: safeterm.Line(t.name), Kind: "local", Slug: t.name, Channels: ids})
		if t.hide {
			for _, id := range ids {
				hidden[id] = true
			}
		}
	}
	shown := func(ids []string) []string {
		return slices.DeleteFunc(ids, func(id string) bool { return hidden[id] })
	}
	for _, t := range h.teams {
		ids := shown(byTeam[t.Id])
		slices.SortFunc(ids, func(a, b string) int {
			return cmp.Or(strings.Compare(strings.ToLower(v.Channels[a].Label), strings.ToLower(v.Channels[b].Label)), strings.Compare(a, b))
		})
		v.Tabs = append(v.Tabs, tabView{ID: t.Id, Name: safeterm.Line(cmp.Or(t.DisplayName, t.Name)), Kind: "team", Slug: t.Name, Channels: orEmpty(ids)})
	}
	h.sortTabs(v.Tabs)
	dms := shown(byTeam[""])
	sortByActivity(dms, v.Channels)
	// First, so a long row of teams never pushes it out of view.
	v.Tabs = slices.Insert(v.Tabs, 0, tabView{ID: dmTab, Name: "Direct messages", Kind: "dm", Channels: orEmpty(append(shown(combinedIDs), dms...))})
	return v
}

// sortTabs applies the config's team_order, which lists team URL or display
// names, real and local alike; the rest follow by name.
func (h *hub) sortTabs(tabs []tabView) {
	rank := map[string]int{}
	for i, name := range h.s.now().cfg.TeamOrder {
		if name = strings.ToLower(strings.TrimSpace(name)); rank[name] == 0 {
			rank[name] = i + 1
		}
	}
	last := len(h.s.now().cfg.TeamOrder) + 1
	of := func(t tabView) int { return cmp.Or(rank[strings.ToLower(t.Name)], rank[strings.ToLower(t.Slug)], last) }
	slices.SortStableFunc(tabs, func(a, b tabView) int {
		return cmp.Or(cmp.Compare(of(a), of(b)), strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)))
	})
}

func orEmpty[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}

func sortByActivity(ids []string, channels map[string]channelView) {
	slices.SortFunc(ids, func(a, b string) int {
		return cmp.Or(cmp.Compare(channels[b].LastPostAt, channels[a].LastPostAt), strings.Compare(channels[a].Label, channels[b].Label))
	})
}

func (h *hub) channelView(ch *model.Channel) channelView {
	cv := channelView{
		channelState: h.state(ch.Id), Type: string(ch.Type), TeamID: ch.TeamId, Name: ch.Name, Label: h.label(ch),
		HeaderText: safeterm.Text(ch.Header), Purpose: safeterm.Text(ch.Purpose),
		Partner: h.partnerID(ch), Default: ch.Name == model.DefaultChannelName, CreateAt: ch.CreateAt, OwnName: h.groupNames[ch.Id],
	}
	if ch.Type != model.ChannelTypeDirect {
		cv.LabelFX = effectHTML(ch.DisplayName)
	}
	return cv
}

func (h *hub) channelByRef(ref channelRef) string {
	for _, t := range h.teams {
		if !strings.EqualFold(t.Name, ref.team) {
			continue
		}
		for id, ch := range h.channels {
			if ch.TeamId == t.Id && strings.EqualFold(ch.Name, ref.name) {
				return id
			}
		}
	}
	return ""
}

func (h *hub) combinedMembers(c combinedChannel) []string {
	ids := []string{}
	for id, ch := range h.channels {
		if partner := h.partnerID(ch); partner != "" && c.members[strings.ToLower(h.people[partner].Username)] {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, ref := range c.channels {
		if id := h.channelByRef(ref); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// sources are the real channels behind an id: a combined channel's members, or
// the channel itself.
func (h *hub) sources(id string) []string {
	name, isCombined := strings.CutPrefix(id, combinedPrefix)
	if !isCombined {
		return []string{id}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, c := range h.combined {
		if c.name == name {
			return h.combinedMembers(c)
		}
	}
	return nil
}

// localTeamChannels lists a local team's rows: combined channels, direct
// messages, team channels, then a placeholder for each member without a DM. It
// adds the placeholders to views and applies the team's channel aliases there.
func (h *hub) localTeamChannels(t localTeam, views map[string]channelView) []string {
	ids := []string{}
	for _, name := range t.combined {
		if id := combinedPrefix + strings.TrimSpace(name); views[id].ID != "" {
			ids = append(ids, id)
		}
	}
	var dms []string
	haveDM := map[string]bool{strings.ToLower(h.me.Username): true}
	for id, ch := range h.channels {
		switch ch.Type {
		case model.ChannelTypeDirect:
			if name := strings.ToLower(h.people[h.partnerID(ch)].Username); name != "" && t.set[name] {
				dms = append(dms, id)
				haveDM[name] = true
			}
		case model.ChannelTypeGroup:
			if h.isGroupOf(ch, t.set) {
				dms = append(dms, id)
			}
		}
	}
	sortByActivity(dms, views)
	ids = append(ids, dms...)
	for i, ref := range t.channels {
		id := h.channelByRef(ref)
		if id == "" {
			continue
		}
		if alias := t.aliases[i]; alias != "" {
			cv := views[id]
			cv.DisplayName = cmp.Or(cv.DisplayName, cv.Label)
			cv.Label, cv.LabelFX = safeterm.Line(alias), ""
			views[id] = cv
		}
		ids = append(ids, id)
	}
	for _, name := range t.members {
		if haveDM[name] {
			continue
		}
		id := localDMPrefix + name
		views[id] = channelView{channelState: channelState{ID: id}, Type: "localdm", Name: name, Label: safeterm.Line(name)}
		ids = append(ids, id)
	}
	return ids
}

// isGroupOf: every other member of the group conversation is in set.
func (h *hub) isGroupOf(ch *model.Channel, set map[string]bool) bool {
	others := 0
	for name := range strings.SplitSeq(hidden.Strip(ch.DisplayName), ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" || strings.EqualFold(name, h.me.Username) {
			continue
		}
		if !set[name] {
			return false
		}
		others++
	}
	return others > 0
}
