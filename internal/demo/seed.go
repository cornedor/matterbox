package demo

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/replyto"
	"matterbox/internal/ui"
)

type line struct {
	who, text string
	reactions string // "emoji:user,user emoji:user"
	files     []string
	replies   []line
}

// harborVideo is twelve seconds of a ship passing a crane, with its time in the corner.
//
//go:embed harbor.webm
var harborVideo []byte

// cards are the links the server knows more about, as Mattermost reads it from their pages.
var cards = map[string]map[string]any{
	"https://github.com/yuin/goldmark": {"site_name": "GitHub", "title": "yuin/goldmark", "description": "A markdown parser written in Go. Easy to extend, standard(CommonMark) compliant, well structured."},
	"https://www.youtube.com/watch?v=aqz-KE-bpKQ": {"site_name": "YouTube", "title": "Big Buck Bunny 60fps 4K - Official Blender Foundation Short Film",
		"images": []map[string]string{{"secure_url": "https://i.ytimg.com/vi/aqz-KE-bpKQ/hqdefault.jpg"}}},
}

// seed fills the server with the fictional Harbor company.
func (s *Server) seed() {
	people := []struct{ username, first, last, position, status string }{
		{"robin", "Robin", "Vale", "Product engineer", model.StatusOnline},
		{"mira", "Mira", "Okafor", "Backend developer", model.StatusOnline},
		{"jonas", "Jonas", "Lind", "Front-end developer", model.StatusAway},
		{"sofia", "Sofia", "Marques", "Designer", model.StatusDnd},
		{"daan", "Daan", "Visser", "Project lead", model.StatusOnline},
		{"aiko", "Aiko", "Tanaka", "Support", model.StatusOffline},
		{"lars", "Lars", "Berg", "Operations", model.StatusOnline},
		{pollBot, "", "", "", model.StatusOnline},
	}
	for _, p := range people {
		u := &model.User{Id: model.NewId(), Username: p.username, FirstName: p.first, LastName: p.last, Position: p.position, Email: p.username + "@harbor.example", CreateAt: 1, Roles: "system_user",
			Props: model.StringMap{}, IsBot: p.username == pollBot, Timezone: model.StringMap{"useAutomaticTimezone": "true", "automaticTimezone": "Europe/Amsterdam"}}
		s.users[u.Id], s.statuses[u.Id] = u, p.status
	}
	s.me = s.user("robin")
	_ = s.users[s.user("sofia")].SetCustomStatus(&model.CustomStatus{Emoji: "headphones", Text: "Deep in the design system"})
	_ = s.users[s.user("lars")].SetCustomStatus(&model.CustomStatus{Emoji: "palm_tree", Text: "On holiday from Friday"})

	harbor := &model.Team{Id: model.NewId(), Name: "harbor", DisplayName: "Harbor", Type: model.TeamOpen}
	crew := &model.Team{Id: model.NewId(), Name: "crew", DisplayName: "Off duty", Type: model.TeamOpen}
	s.teams = []*model.Team{harbor, crew}

	var everybody []string
	for id, u := range s.users {
		if !u.IsBot {
			everybody = append(everybody, id)
		}
	}
	ids := func(names ...string) []string {
		out := []string{s.me}
		for _, n := range names {
			out = append(out, s.user(n))
		}
		return out
	}
	s.seedFiles()

	town := s.addChannel(harbor.Id, model.ChannelTypeOpen, model.DefaultChannelName, "Town Square", "Everything for everybody", everybody...)
	planner := s.addChannel(harbor.Id, model.ChannelTypeOpen, "berth-planner", "Berth planner", "Building the new berth planner", ids("mira", "jonas", "sofia", "daan")...)
	planner.Header = "Staging: https://staging.harbor.example | Board: [Berth planner](https://jira.harbor.example/board/7) :anchor:"
	incidents := s.addChannel(harbor.Id, model.ChannelTypeOpen, "incidents", "Incidents", "One thread per incident", ids("mira", "lars", "aiko")...)
	design := s.addChannel(harbor.Id, model.ChannelTypePrivate, "design-review", "Design review", "Friday, 14:00", ids("sofia", "jonas")...)
	builds := s.addChannel(harbor.Id, model.ChannelTypeOpen, "builds", "Builds", "What the pipeline says", ids("mira", "jonas")...)
	s.addChannel(harbor.Id, model.ChannelTypeOpen, "archive-2019", "Archive 2019", "Old, but not forgotten", s.user("daan"))
	s.addChannel(harbor.Id, model.ChannelTypeOpen, "customer-stories", "Customer stories", "What harbours tell us", s.user("aiko"))
	lunch := s.addChannel(crew.Id, model.ChannelTypeOpen, model.DefaultChannelName, "Off-topic", "Not about work", everybody...)
	music := s.addChannel(crew.Id, model.ChannelTypeOpen, "music", "Music", "What is playing?", ids("jonas", "sofia")...)
	dmMira := s.conversation(model.ChannelTypeDirect, ids("mira"))
	dmDaan := s.conversation(model.ChannelTypeDirect, ids("daan"))
	dmSofia := s.conversation(model.ChannelTypeDirect, ids("sofia"))
	s.conversation(model.ChannelTypeDirect, []string{s.me, s.me})
	group := s.conversation(model.ChannelTypeGroup, ids("jonas", "lars"))

	var history []line
	names := []string{"mira", "jonas", "robin", "daan", "sofia"}
	topics := []string{"the slot grid", "the crane schedule", "the tide table", "the ship card", "the port calls", "the export", "the week view"}
	for i := range 140 {
		history = append(history, line{who: names[i%len(names)], text: fmt.Sprintf("Note %d: a small step on %s.", i+1, topics[i%len(topics)])})
	}
	s.talk(planner.Id, 30*24*time.Hour, 3*24*time.Hour, history)

	s.talk(town.Id, 50*time.Hour, 5*time.Hour, []line{
		{who: "daan", text: "Good morning @channel! The harbour tour is on **Thursday at 15:00**. Boots are recommended :boot:", reactions: "+1:mira,jonas,sofia ship:lars"},
		{who: "aiko", text: "Can I bring a visitor?", replies: []line{{who: "daan", text: "Of course, just tell @lars so there is a helmet."}, {who: "lars", text: "Helmet is ready"}}},
		{who: "lars", text: "| Berth | Ship | Arrives |\n|:--|:--|--:|\n| 4 | *Nordic Star* | 08:30 |\n| 7 | *Maria Celeste* | 11:15 |\n| 9 | **free** | |"},
	})
	s.talk(planner.Id, 28*time.Hour, 50*time.Minute, []line{
		{who: "sofia", text: "New grid for the week view. Two things I'd like to know:\n\n1. Is the contrast good enough outside?\n2. Do we need the ~~second~~ third column?", files: []string{"week-view.png"}, reactions: "heart_eyes:mira,robin art:jonas",
			replies: []line{
				{who: "jonas", text: "Contrast is fine on my phone, in the sun."},
				{who: "robin", text: "Drop the third column, nobody looks at it."},
				{who: "sofia", text: "^1 Great, thank you for testing!"},
				{who: "mira", text: "^2 Agreed. The API doesn't fill it anyway."},
			}},
		{who: "jonas", text: "This is what the slot loader does now:\n\n```go\nfunc (p *Planner) Slots(day time.Time) ([]Slot, error) {\n\tslots, err := p.store.Between(day, day.AddDate(0, 0, 1))\n\tif err != nil {\n\t\treturn nil, fmt.Errorf(\"load slots: %w\", err)\n\t}\n\treturn slots, nil // sorted by berth\n}\n```\n\nInline `code` works as well. See https://go.dev/doc/effective_go for why."},
		{who: "robin", text: "\\rainbow{Looks great!} And it is \\shimmer{fast} too. \\warn{Careful} with the old export though, \\whisper{it bites}."},
		{who: "mira", text: "Planned for this sprint: HARB-128 and HARB-131. The fix for the feed is in harbor/planner!42, please have a look @robin", reactions: "eyes:robin harbor:mira"},
		{who: "daan", text: "> We ship on Friday\n\nLet's make that *Thursday*, then we have a day left. #release"},
		{who: "daan", text: "- [x] Slot grid\n- [ ] Crane schedule\n- [ ] Export"},
	})
	s.addPoll(planner.Id, "Where do we have the team lunch?", []string{"Pier 7", "The Lighthouse", "Fish stand"})
	s.talk(planner.Id, 40*time.Minute, 4*time.Minute, []line{
		{who: "jonas", text: "The crane from the quay, and the manual that came with it.", files: []string{"crane.webm", "crane-manual.pdf"}},
		{who: "mira", text: "How far the arm bends under a load:\n\n$$\\delta = \\frac{F L^3}{3 E I}, \\quad \\sigma_{max} = \\frac{F L}{W}$$\n\nThe parser for the notes is https://github.com/yuin/goldmark"},
		{who: "sofia", text: "The model of the new crane, and the list of ships that came by.", files: []string{"crane.stl", "ships.csv", "notes.md"}},
		{who: "mira", text: "@robin the tide feed is back. Details in ~incidents"},
	})
	s.talk(incidents.Id, 26*time.Hour, 20*time.Minute, []line{
		{who: "lars", text: "**Tide feed stopped at 08:12** :rotating_light:\nThe planner shows yesterday's tides.", reactions: "eyes:mira", replies: []line{
			{who: "mira", text: "Looking. The supplier changed the certificate."},
			{who: "aiko", text: "Two harbours called about it."},
			{who: "mira", text: "Back since 08:24, 12 minutes in total. Fix is in harbor/planner!42 for HARB-128."},
		}},
		{who: "aiko", text: "Both harbours have been called back. Thank you all :pray:"},
	})
	s.talk(design.Id, 70*time.Hour, 24*time.Hour, []line{
		{who: "sofia", text: "Colours for the ship card: #2f6f8f on white, or the other way round?"},
		{who: "jonas", text: "The first one."},
	})
	s.talk(builds.Id, 20*time.Hour, 30*time.Minute, []line{{who: "jonas", text: "The pipeline is slow today."}})
	p := &model.Post{UserId: s.user("jonas"), ChannelId: builds.Id}
	p.AddProp("override_username", "Pipeline")
	p.AddProp("from_webhook", "true")
	p.AddProp("attachments", []*model.MessageAttachment{{
		Color: "#3db887", Pretext: "Build **#1204** passed", AuthorName: "harbor/planner", Title: "main: read the certificate again", TitleLink: "https://git.harbor.example/harbor/planner",
		Text: "All 214 tests passed in 5 minutes.", Fields: []*model.MessageAttachmentField{{Title: "Branch", Value: "main", Short: true}, {Title: "Duration", Value: "5m 12s", Short: true}}, Footer: "Pipeline",
	}})
	s.addPost(p)
	s.talk(lunch.Id, 30*time.Hour, 3*time.Hour, []line{
		{who: "jonas", text: "Look what swam by :eyes:", files: []string{"seal.png"}, reactions: "heart_eyes:sofia,aiko,mira tada:lars"},
		{who: "aiko", text: ":smile: :tada: :harbor:"},
		{who: "sofia", text: "For Friday evening: https://www.youtube.com/watch?v=aqz-KE-bpKQ"},
	})
	s.talk(music.Id, 90*time.Hour, 60*time.Hour, []line{{who: "sofia", text: "Sea shanties all day."}})
	s.talk(dmMira.Id, 27*time.Hour, 12*time.Minute, []line{
		{who: "mira", text: "Hi! Do you have time for a review today?"},
		{who: "robin", text: "Sure, after lunch."},
		{who: "mira", text: "Thanks! It's harbor/planner!42"},
	})
	s.talk(dmDaan.Id, 75*time.Hour, 49*time.Hour, []line{{who: "daan", text: "Could you prepare the demo for Thursday?"}, {who: "robin", text: "On it."}})
	s.talk(dmSofia.Id, 100*time.Hour, 80*time.Hour, []line{{who: "sofia", text: "I sent you the new icons."}, {who: "robin", text: "They look good!"}})
	s.talk(group.Id, 55*time.Hour, 47*time.Hour, []line{{who: "lars", text: "Who drives on Thursday?"}, {who: "jonas", text: "I do."}})

	// What is still to be read: the last messages of a few channels.
	for id, unread := range map[string]int{planner.Id: 2, incidents.Id: 1, dmMira.Id: 1, builds.Id: 1} {
		s.markRead(id, s.me)
		ids, mb := s.order[id], s.members[id][s.me]
		mb.MsgCount -= int64(unread)
		mb.MsgCountRoot -= int64(unread)
		mb.LastViewedAt = s.posts[ids[len(ids)-unread]].CreateAt - 1
	}
	for _, id := range []string{town.Id, design.Id, lunch.Id, music.Id, dmDaan.Id, dmSofia.Id, group.Id} {
		s.markRead(id, s.me)
	}
	s.members[planner.Id][s.me].MentionCount, s.members[planner.Id][s.me].MentionCountRoot = 1, 1
	s.members[dmMira.Id][s.me].MentionCount, s.members[dmMira.Id][s.me].MentionCountRoot = 1, 1
	s.members[music.Id][s.me].NotifyProps[model.MarkUnreadNotifyProp] = model.ChannelMarkUnreadMention
	s.posts[s.order[town.Id][0]].IsPinned = true
	s.saved[s.order[town.Id][0]] = true

	s.drafts[dmDaan.Id] = &model.Draft{UserId: s.me, ChannelId: dmDaan.Id, Message: "The demo is almost ready, I only need", UpdateAt: s.now()}
	five := 5.0
	s.issues[JiraProject+"-128"] = &issue{summary: "The tide feed stops when its certificate changes", kind: "Bug", status: "In Review", priority: "High", assignee: "u-mira", points: &five,
		body:     "The feed keeps the first certificate it reads, so it stops as soon as the supplier replaces it.\n\nExpected: the feed reconnects by itself within a minute.",
		comments: []map[string]any{{"author": map[string]string{"accountId": "u-jonas", "displayName": jiraUsers["u-jonas"]}, "created": "2026-05-12T10:02:00.000+0200", "body": document("Same thing happened in March.")}}}
	s.issues[JiraProject+"-131"] = &issue{summary: "Show the crane schedule in the week view", kind: "Story", status: "To Do", priority: "Medium", body: "One row per crane, below the berths of the week view:",
		files: []attachment{
			{id: "10001", media: "5f0c3a52-8c1e-4d0b-9a57-2f6d1be0c731", name: "week-view.png", data: drawWeek()},
			{id: "10002", media: "c2b7e9d4-13f6-4a8e-b0d5-7e94a6f1c832", name: "cranes.csv", data: []byte("crane,berth,tonnes\nNorth,3,40\nSouth,7,25\n")},
		}}
	s.Forge = newCodeHost()
}

// talk posts lines spread evenly between two moments in the past.
func (s *Server) talk(channel string, from, until time.Duration, lines []line) {
	start, step := time.Now().Add(-from), (from-until)/time.Duration(max(len(lines)-1, 1))
	for i, l := range lines {
		at := start.Add(step * time.Duration(i))
		root := s.seedPost(channel, "", at, l)
		thread := []string{root.Id}
		for j, r := range l.replies {
			// "^2 text" answers the thread's second reply.
			if n, text, ok := strings.Cut(r.text, " "); ok && strings.HasPrefix(n, "^") {
				r.text = replyto.Attach(text, thread[int(n[1]-'0')])
			}
			thread = append(thread, s.seedPost(channel, root.Id, at.Add(time.Duration(j+1)*time.Minute), r).Id)
		}
	}
	// Threads run past the next message; a channel's order is by time.
	slices.SortStableFunc(s.order[channel], func(a, b string) int { return int(s.posts[a].CreateAt - s.posts[b].CreateAt) })
}

func (s *Server) seedPost(channel, root string, at time.Time, l line) *model.Post {
	p := &model.Post{UserId: s.user(l.who), ChannelId: channel, RootId: root, CreateAt: at.UnixMilli(), Message: ui.CompileEffects(l.text)}
	for _, name := range l.files {
		for id, f := range s.files {
			if f.info.Name == name {
				p.FileIds = append(p.FileIds, id)
			}
		}
	}
	s.addPost(p)
	for r := range strings.FieldsSeq(l.reactions) {
		emoji, users, _ := strings.Cut(r, ":")
		for u := range strings.SplitSeq(users, ",") {
			s.react(p, s.user(u), emoji)
		}
	}
	return p
}

func (s *Server) seedFiles() {
	s.addFile("week-view.png", drawWeek())
	s.addFile("seal.png", drawSea())
	s.addFile("crane.stl", crane())
	s.addFile("crane.webm", harborVideo)
	s.addFile("crane-manual.pdf", manual("The quay crane", "It lifts 40 tonnes.", "Its arm reaches berth 7.", "Keep clear of the hook."))
	s.addFile("ships.csv", []byte("ship,length,flag\nNordic Star,182,NO\nMaria Celeste,95,PT\nHollandia,120,NL\n"))
	s.addFile("notes.md", []byte("# Notes\n\n- The crane lifts **40** tonnes\n- Its arm reaches berth 7\n"))
	s.emoji[model.NewId()] = &file{info: &model.FileInfo{Name: "harbor"}, data: drawEmoji()}
}

func encode(img image.Image) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, img) // writing to memory cannot fail
	return buf.Bytes()
}

// manual is a PDF of one page with a title and lines of text.
func manual(title string, lines ...string) []byte {
	page := "BT /F1 28 Tf 60 760 Td (" + title + ") Tj /F1 14 Tf"
	for _, l := range lines {
		page += " 0 -32 Td (" + l + ") Tj"
	}
	page += " ET"
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 5 0 R /Resources << /Font << /F1 4 0 R >> >> >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>", fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(page), page),
	}
	var at []int
	for i, o := range objects {
		at = append(at, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	table := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, n := range at {
		fmt.Fprintf(&buf, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, table)
	return buf.Bytes()
}

func imageSize(data []byte) (w, h int, ok bool) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	return cfg.Width, cfg.Height, err == nil
}

// hue is a colour of even brightness for h in [0, 1).
func hue(h, light float64) color.RGBA {
	part := func(shift float64) uint8 { return uint8(255 * (light + 0.22*math.Cos(2*math.Pi*(h+shift)))) }
	return color.RGBA{part(0), part(-1.0 / 3), part(1.0 / 3), 255}
}

func fill(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			img.SetRGBA(x, y, c)
		}
	}
}

// avatar is a symmetric pattern, its own for every name.
func avatar(name string) []byte {
	const cells, size = 5, 24
	sum := sha256.Sum256([]byte(name))
	bits := binary.BigEndian.Uint64(sum[:])
	fg := hue(float64(bits%360)/360, 0.62)
	img := image.NewRGBA(image.Rect(0, 0, (cells+1)*size, (cells+1)*size))
	fill(img, 0, 0, img.Rect.Dx(), img.Rect.Dy(), hue(float64(bits%360)/360, 0.24))
	for y := range cells {
		for x := range cells {
			if bits>>(9+y*3+min(x, cells-1-x))&1 == 1 {
				fill(img, x*size+size/2, y*size+size/2, (x+1)*size+size/2, (y+1)*size+size/2, fg)
			}
		}
	}
	return encode(img)
}

func drawWeek() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 960, 540))
	fill(img, 0, 0, 960, 540, color.RGBA{244, 247, 249, 255})
	fill(img, 0, 0, 960, 56, color.RGBA{38, 70, 92, 255})
	for row := range 7 {
		y := 76 + row*64
		fill(img, 24, y, 120, y+44, color.RGBA{216, 225, 231, 255})
		for col := range 5 {
			if (row*3+col*2)%4 != 0 {
				x := 140 + col*160
				fill(img, x, y, x+90+(row*col*13)%60, y+44, hue(float64(row)/7, 0.66))
			}
		}
	}
	return encode(img)
}

func drawSea() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 800, 500))
	for y := range 500 {
		for x := range 800 {
			wave := 300 + 18*math.Sin(float64(x)/60) + 8*math.Sin(float64(x)/17)
			c := color.RGBA{uint8(250 - y/4), uint8(200 - y/6), uint8(160 + y/8), 255}
			if float64(y) > wave {
				c = color.RGBA{20, uint8(90 + (500-y)/4), uint8(130 + (500-y)/5), 255}
			}
			dx, dy := float64(x-430), float64(y-290)
			if dx*dx/4900+dy*dy/2500 < 1 && float64(y) < wave+14 {
				c = color.RGBA{70, 74, 84, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return encode(img)
}

func drawEmoji() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	blue := color.RGBA{47, 128, 190, 255}
	for y := range 64 {
		for x := range 64 {
			dx, dy := x-32, y-32
			inHull := y > 36 && y < 50 && x > 10+(y-36) && x < 54-(y-36)
			inSail := y > 12 && y <= 34 && x > 32 && x < 32+(y-12)
			switch {
			case inHull || inSail || x == 30 && y > 10 && y < 37:
				img.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
			case dx*dx+dy*dy < 31*31:
				img.SetRGBA(x, y, blue)
			}
		}
	}
	return encode(img)
}

// crane is a binary STL of four boxes.
func crane() []byte {
	type vec = [3]float32
	var tris [][3]vec
	box := func(a, b vec) {
		at := func(i int) vec {
			v := a
			for axis := range 3 {
				if i>>axis&1 == 1 {
					v[axis] = b[axis]
				}
			}
			return v
		}
		for _, q := range [][4]int{{0, 2, 3, 1}, {4, 5, 7, 6}, {0, 1, 5, 4}, {2, 6, 7, 3}, {0, 4, 6, 2}, {1, 3, 7, 5}} {
			tris = append(tris, [3]vec{at(q[0]), at(q[1]), at(q[2])}, [3]vec{at(q[0]), at(q[2]), at(q[3])})
		}
	}
	box(vec{0, 0, 0}, vec{30, 30, 6})
	box(vec{11, 11, 6}, vec{19, 19, 60})
	box(vec{-20, 12, 60}, vec{70, 18, 66})
	box(vec{60, 13, 40}, vec{64, 17, 60})
	var buf bytes.Buffer
	buf.Write(make([]byte, 80))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(tris)))
	for _, t := range tris {
		_ = binary.Write(&buf, binary.LittleEndian, vec{})
		_ = binary.Write(&buf, binary.LittleEndian, t)
		buf.Write([]byte{0, 0})
	}
	return buf.Bytes()
}
