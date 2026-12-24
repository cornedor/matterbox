package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/cornedor/adf/media"

	"matterbox/internal/forge"
	"matterbox/internal/jira"
	"matterbox/internal/safeterm"
)

// jiraMediaPath is where the files of Jira's documents are, apart from /api/jira/
// as an image in a message may call it (isPicture).
const jiraMediaPath = "/api/jira-media/"

// maxJiraFile is the largest file of an issue passed on.
const maxJiraFile = 16 << 20

func (s *Server) referenceRoutes() {
	s.jiraRoute("GET", "", s.getIssue)
	s.jiraRoute("GET", "/options", s.issueOptions)
	s.jiraRoute("GET", "/users", s.issueUsers)
	s.jiraRoute("PUT", "", s.updateIssue)
	s.jiraRoute("POST", "/comments", s.commentIssue)
	s.mux.HandleFunc("GET "+jiraMediaPath+"{key}/{media}", s.serveJiraMedia)
	s.api("POST /highlight", highlightSpans)

	s.forgeRoute("GET", "", s.getChange)
	s.forgeRoute("POST", "/approve", s.approveChange)
	s.forgeRoute("POST", "/merge", s.mergeChange)
	s.forgeRoute("GET", "/threads", s.getThreads)
	s.forgeRoute("GET", "/diff", s.getDiff)
	s.forgeRoute("POST", "/notes", s.addNote)
	s.forgeRoute("POST", "/threads/{thread}/resolve", s.resolveThread)
}

var errNoJira = unavailable("Jira is not configured")

// jiraRoute registers an endpoint on one issue: /jira/{key}….
func (s *Server) jiraRoute(method, suffix string, h func(r *http.Request, j *jira.Client, key string) (any, error)) {
	s.api(method+" /jira/{key}"+suffix, func(r *http.Request) (any, error) {
		j := s.now().Jira
		if j == nil || !j.Enabled() {
			return nil, errNoJira
		}
		return h(r, j, r.PathValue("key"))
	})
}

// serveJiraMedia answers a file a document of the issue names: a picture to
// show, anything else to save.
func (s *Server) serveJiraMedia(w http.ResponseWriter, r *http.Request) {
	j := s.now().Jira
	if j == nil || !j.Enabled() {
		s.refuse(w, r, errNoJira)
		return
	}
	name, body, err := j.OpenMedia(r.Context(), r.PathValue("key"), r.PathValue("media"))
	if err == nil {
		defer body.Close()
		w.Header().Set("Cache-Control", pictureCache)
		err = media.Serve(w, body, name, maxJiraFile)
	}
	if err == nil {
		return
	}
	w.Header().Del("Cache-Control")
	switch {
	case errors.Is(err, media.ErrNotFound):
		err = httpError{http.StatusNotFound, err.Error()}
	case errors.Is(err, media.ErrTooLarge):
		err = httpError{http.StatusRequestEntityTooLarge, err.Error()}
	}
	s.refuse(w, r, err)
}

type issueView struct {
	Key         string          `json:"key"`
	Summary     string          `json:"summary"`
	Type        string          `json:"type"`
	Status      string          `json:"status"`
	Priority    string          `json:"priority"`
	PriorityID  string          `json:"priority_id"`
	Assignee    string          `json:"assignee"`
	AssigneeID  string          `json:"assignee_id"`
	Reporter    string          `json:"reporter"`
	Points      string          `json:"points"`
	Labels      []string        `json:"labels"`
	Updated     time.Time       `json:"updated"`
	URL         string          `json:"url"`
	Site        string          `json:"site"`        // Jira's address, to know links to its issues by
	Projects    []string        `json:"projects"`    // whose keys are links in a text; UTF-8 is none
	Description json.RawMessage `json:"description"` // the ADF document, null for none
	Comments    []commentView   `json:"comments"`
	Total       int             `json:"comment_total"`
}

type commentView struct {
	Author   string          `json:"author"`
	AuthorID string          `json:"author_id"`
	Doc      json.RawMessage `json:"doc"` // the ADF document
	At       time.Time       `json:"at"`
}

// filled is doc, or null when nothing is in it.
func filled(doc json.RawMessage) json.RawMessage {
	var d struct{ Content []json.RawMessage }
	if json.Unmarshal(doc, &d) != nil || len(d.Content) == 0 {
		return nil
	}
	return doc
}

func (s *Server) getIssue(r *http.Request, j *jira.Client, key string) (any, error) {
	if r.URL.Query().Get("fresh") != "" {
		j.Invalidate(key)
	}
	is, err := j.Get(r.Context(), key)
	if err != nil {
		return nil, err
	}
	v := issueView{
		Key: is.Key, Summary: safeterm.Line(is.Summary), Type: is.Type, Status: is.Status, Priority: is.Priority, PriorityID: is.PriorityID,
		Assignee: safeterm.Line(is.Assignee), AssigneeID: is.AssigneeAccountID, Reporter: safeterm.Line(is.Reporter), Points: is.StoryPoints,
		Labels: orEmpty(is.Labels), Updated: is.Updated, URL: webURL(is.URL), Site: j.BaseURL(), Projects: orEmpty(s.now().cfg.Jira.Projects), Description: filled(is.DescriptionDoc), Comments: []commentView{}, Total: is.CommentTotal,
	}
	for _, c := range is.Comments {
		v.Comments = append(v.Comments, commentView{Author: safeterm.Line(c.Author), AuthorID: c.AuthorID, Doc: c.BodyDoc, At: c.Created})
	}
	return v, nil
}

type choice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func choices(opts []jira.Option) []choice {
	out := []choice{}
	for _, o := range opts {
		out = append(out, choice(o))
	}
	return out
}

// issueOptions are the statuses the issue can move to and the priorities.
func (s *Server) issueOptions(r *http.Request, j *jira.Client, key string) (any, error) {
	transitions, err := j.Transitions(r.Context(), key)
	if err != nil {
		return nil, err
	}
	priorities, err := j.Priorities(r.Context())
	if err != nil {
		return nil, err
	}
	return map[string][]choice{"transitions": choices(transitions), "priorities": choices(priorities)}, nil
}

func (s *Server) issueUsers(r *http.Request, j *jira.Client, key string) (any, error) {
	users, err := j.AssignableUsers(r.Context(), key, r.URL.Query().Get("q"))
	if err != nil {
		return nil, err
	}
	out := []choice{}
	if me, err := j.Myself(r.Context()); err == nil && r.URL.Query().Get("q") == "" {
		out = append(out, choice{ID: me.AccountID, Name: me.DisplayName + " (you)"})
	}
	for _, u := range users {
		if len(out) == 0 || out[0].ID != u.AccountID {
			out = append(out, choice{ID: u.AccountID, Name: safeterm.Line(u.DisplayName)})
		}
	}
	return out, nil
}

// updateIssue changes the one field that is given.
func (s *Server) updateIssue(r *http.Request, j *jira.Client, key string) (any, error) {
	in, err := body[struct {
		Transition *string `json:"transition"`
		Priority   *string `json:"priority"`
		Assignee   *string `json:"assignee"` // "" unassigns
		Points     *string `json:"points"`   // "" clears
	}](r)
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	switch {
	case in.Transition != nil:
		err = j.DoTransition(ctx, key, *in.Transition)
	case in.Priority != nil:
		err = j.SetPriority(ctx, key, *in.Priority)
	case in.Assignee != nil:
		err = j.SetAssignee(ctx, key, *in.Assignee)
	case in.Points != nil:
		err = j.SetStoryPoints(ctx, key, *in.Points)
	default:
		return nil, badRequest("nothing to change")
	}
	j.Invalidate(key)
	return nil, err
}

func (s *Server) commentIssue(r *http.Request, j *jira.Client, key string) (any, error) {
	in, err := body[struct {
		Text    string  `json:"text"`
		Mention *choice `json:"mention"`
	}](r)
	if err != nil {
		return nil, err
	}
	var mention *jira.Mention
	if in.Mention != nil && in.Mention.ID != "" {
		mention = &jira.Mention{AccountID: in.Mention.ID, DisplayName: in.Mention.Name}
	}
	err = j.AddComment(r.Context(), key, in.Text, mention)
	j.Invalidate(key)
	return nil, err
}

// change addresses one merge or pull request.
type change struct {
	f      forge.Provider
	repo   string
	number int
}

// forgeRoute registers an endpoint on one change request:
// /forge/{index}/{number}…?repo=group/project.
func (s *Server) forgeRoute(method, suffix string, h func(r *http.Request, c change) (any, error)) {
	s.api(method+" /forge/{forge}/{number}"+suffix, func(r *http.Request) (any, error) {
		forges := s.now().Forges
		i, err := strconv.Atoi(r.PathValue("forge"))
		if err != nil || i < 0 || i >= len(forges) || !forges[i].Enabled() {
			return nil, notFound("no such code host")
		}
		number, err := strconv.Atoi(r.PathValue("number"))
		if err != nil {
			return nil, badRequest("not a number")
		}
		return h(r, change{forges[i], r.URL.Query().Get("repo"), number})
	})
}

type changeView struct {
	Provider    string        `json:"provider"`
	Label       string        `json:"label"`
	Noun        string        `json:"noun"`
	Title       string        `json:"title"`
	State       string        `json:"state"`
	Draft       bool          `json:"draft"`
	Issue       bool          `json:"issue"`
	Author      string        `json:"author"`
	Source      string        `json:"source"`
	Target      string        `json:"target"`
	Assignees   []string      `json:"assignees"`
	Reviewers   []string      `json:"reviewers"`
	Labels      []string      `json:"labels"`
	Changes     string        `json:"changes"`
	Mergeable   bool          `json:"mergeable"`
	MergeStatus string        `json:"merge_status"`
	Conflicts   bool          `json:"conflicts"`
	Description string        `json:"description"` // HTML
	URL         string        `json:"url"`
	Updated     time.Time     `json:"updated"`
	Checks      *checksView   `json:"checks,omitempty"`
	Approvals   *approvals    `json:"approvals,omitempty"`
	Methods     []mergeMethod `json:"methods"`
	Reviewable  bool          `json:"reviewable"` // has a diff and review threads
}

type checksView struct {
	Heading  string       `json:"heading"`
	Status   string       `json:"status"`
	Label    string       `json:"label"`
	URL      string       `json:"url"`
	Duration int          `json:"duration"`
	Groups   []checkGroup `json:"groups"`
}

type checkGroup struct {
	Name   string     `json:"name"`
	Status string     `json:"status"`
	Jobs   []checkJob `json:"jobs"`
}

type checkJob struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type approvals struct {
	Approved         bool     `json:"approved"`
	Required         int      `json:"required"`
	Left             int      `json:"left"`
	By               []string `json:"by"`
	ChangesRequested []string `json:"changes_requested"`
}

type mergeMethod struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Key   string `json:"key"`
}

func (s *Server) getChange(r *http.Request, c change) (any, error) {
	if r.URL.Query().Get("fresh") != "" {
		c.f.Invalidate(c.repo, c.number)
	}
	ch, err := c.f.Get(r.Context(), c.repo, c.number, r.URL.Query().Get("kind"))
	if err != nil {
		return nil, err
	}
	_, reviewable := c.f.(forge.Reviewer)
	v := changeView{
		Provider: c.f.Name(), Label: forge.Label(c.f, c.repo, c.number), Noun: c.f.Noun(), Title: safeterm.Line(ch.Title), State: ch.State, Draft: ch.Draft, Issue: ch.IsIssue,
		Author: ch.Author, Source: ch.SourceBranch, Target: ch.TargetBranch, Assignees: orEmpty(ch.Assignees), Reviewers: orEmpty(ch.Reviewers), Labels: orEmpty(ch.Labels),
		Changes: ch.ChangesCount, Mergeable: ch.Mergeable, MergeStatus: ch.MergeStatus, Conflicts: ch.HasConflicts, Description: s.render.message(ch.Description),
		URL: webURL(cmp.Or(ch.WebURL, c.f.WebURL(c.repo, c.number))), Updated: ch.UpdatedAt, Methods: []mergeMethod{}, Reviewable: reviewable && !ch.IsIssue,
	}
	if k := ch.Checks; k != nil {
		v.Checks = &checksView{Heading: c.f.ChecksHeading(), Status: k.Status, Label: k.Label, URL: webURL(k.WebURL), Duration: k.Duration, Groups: []checkGroup{}}
		for _, g := range k.Groups {
			cg := checkGroup{Name: safeterm.Line(g.Name), Status: forge.WorstStatus(g.Jobs), Jobs: []checkJob{}}
			for _, j := range g.Jobs {
				cg.Jobs = append(cg.Jobs, checkJob{Name: safeterm.Line(j.Name), Status: j.Status})
			}
			v.Checks.Groups = append(v.Checks.Groups, cg)
		}
	}
	if a := ch.Approvals; a != nil {
		v.Approvals = &approvals{Approved: a.Approved, Required: a.Required, Left: a.Left, By: orEmpty(a.By), ChangesRequested: orEmpty(a.ChangesRequested)}
	}
	for _, m := range c.f.MergeMethods() {
		v.Methods = append(v.Methods, mergeMethod(m))
	}
	return v, nil
}

func (s *Server) approveChange(r *http.Request, c change) (any, error) {
	err := c.f.Approve(r.Context(), c.repo, c.number)
	c.f.Invalidate(c.repo, c.number)
	return nil, err
}

func (s *Server) mergeChange(r *http.Request, c change) (any, error) {
	in, err := body[struct {
		Method string `json:"method"`
	}](r)
	if err != nil {
		return nil, err
	}
	err = c.f.Merge(r.Context(), c.repo, c.number, in.Method)
	c.f.Invalidate(c.repo, c.number)
	return nil, err
}

var errNoReview = errors.New("reviewing in matterbox works for GitLab merge requests only")

func reviewer(c change) (forge.Reviewer, error) {
	if rv, ok := c.f.(forge.Reviewer); ok {
		return rv, nil
	}
	return nil, badRequest(errNoReview.Error())
}

type noteView struct {
	ID     string    `json:"id"`
	Author string    `json:"author"`
	HTML   string    `json:"html"`
	At     time.Time `json:"at"`
}

type reviewThread struct {
	ID       string     `json:"id"`
	Path     string     `json:"path,omitempty"`
	OldLine  int        `json:"old_line,omitempty"`
	NewLine  int        `json:"new_line,omitempty"`
	Inline   bool       `json:"inline"`
	Resolved bool       `json:"resolved"`
	Notes    []noteView `json:"notes"`
}

func (s *Server) getThreads(r *http.Request, c change) (any, error) {
	rv, err := reviewer(c)
	if err != nil {
		return nil, err
	}
	return s.reviewThreads(r.Context(), rv, c)
}

func (s *Server) reviewThreads(ctx context.Context, rv forge.Reviewer, c change) ([]reviewThread, error) {
	threads, err := rv.Threads(ctx, c.repo, c.number)
	if err != nil {
		return nil, err
	}
	out := []reviewThread{}
	for _, t := range threads {
		v := reviewThread{ID: t.ID, Path: cmp.Or(t.Path, t.OldPath), OldLine: t.OldLine, NewLine: t.NewLine, Inline: t.Inline(), Resolved: t.Resolved, Notes: []noteView{}}
		for _, n := range t.Notes {
			v.Notes = append(v.Notes, noteView{ID: n.ID, Author: safeterm.Line(n.Author), HTML: s.render.message(n.Body), At: n.Created})
		}
		out = append(out, v)
	}
	return out, nil
}

type diffFile struct {
	Path      string     `json:"path"`
	OldPath   string     `json:"old_path"`
	New       bool       `json:"new,omitempty"`
	Deleted   bool       `json:"deleted,omitempty"`
	Renamed   bool       `json:"renamed,omitempty"`
	Binary    bool       `json:"binary,omitempty"`
	Generated bool       `json:"generated,omitempty"`
	Added     int        `json:"added"`
	Removed   int        `json:"removed"`
	Lines     []diffLine `json:"lines"`
}

type diffLine struct {
	Kind string `json:"k"` // " ", "+", "-", "@" or "\"
	HTML string `json:"h"`
	Old  int    `json:"o,omitempty"`
	New  int    `json:"n,omitempty"`
}

type diffRefs struct {
	Base  string `json:"base"`
	Start string `json:"start"`
	Head  string `json:"head"`
}

type diffResponse struct {
	Refs      diffRefs       `json:"refs"`
	Files     []diffFile     `json:"files"`
	Truncated bool           `json:"truncated"`
	Threads   []reviewThread `json:"threads"`
}

var diffMarks = map[forge.DiffLineKind]string{forge.DiffContext: " ", forge.DiffAdd: "+", forge.DiffDel: "-", forge.DiffHunk: "@", forge.DiffMeta: `\`}

func (s *Server) getDiff(r *http.Request, c change) (any, error) {
	rv, err := reviewer(c)
	if err != nil {
		return nil, err
	}
	d, err := rv.Diff(r.Context(), c.repo, c.number)
	if err != nil {
		return nil, err
	}
	threads, err := s.reviewThreads(r.Context(), rv, c)
	if err != nil {
		return nil, err
	}
	v := diffResponse{Refs: diffRefs{Base: d.Refs.BaseSHA, Start: d.Refs.StartSHA, Head: d.Refs.HeadSHA}, Truncated: d.Truncated, Threads: threads, Files: []diffFile{}}
	for _, f := range d.Files {
		df := diffFile{Path: f.Path(), OldPath: f.OldPath, New: f.New, Deleted: f.Deleted, Renamed: f.Renamed, Binary: f.Binary, Generated: f.Generated, Lines: []diffLine{}}
		for _, l := range forge.ParseUnifiedDiff(f.Diff) {
			switch l.Kind {
			case forge.DiffAdd:
				df.Added++
			case forge.DiffDel:
				df.Removed++
			}
			df.Lines = append(df.Lines, diffLine{Kind: diffMarks[l.Kind], HTML: diffHTML(l, fileExt(df.Path)), Old: l.OldLine, New: l.NewLine})
		}
		v.Files = append(v.Files, df)
	}
	return v, nil
}

func diffHTML(l forge.DiffLine, lang string) string {
	if l.Kind == forge.DiffHunk || l.Kind == forge.DiffMeta {
		lang = ""
	}
	return highlight(safeterm.Text(l.Text), lang)
}

func (s *Server) addNote(r *http.Request, c change) (any, error) {
	rv, err := reviewer(c)
	if err != nil {
		return nil, err
	}
	in, err := body[struct {
		Body    string   `json:"body"`
		ReplyTo string   `json:"reply_to"`
		Refs    diffRefs `json:"refs"`
		Path    string   `json:"path"`
		OldPath string   `json:"old_path"`
		OldLine int      `json:"old_line"`
		NewLine int      `json:"new_line"`
	}](r)
	if err != nil {
		return nil, err
	}
	return nil, rv.AddNote(r.Context(), c.repo, c.number, forge.NewNote{
		Body: in.Body, ReplyTo: in.ReplyTo, Refs: forge.DiffRefs{BaseSHA: in.Refs.Base, StartSHA: in.Refs.Start, HeadSHA: in.Refs.Head},
		OldPath: in.OldPath, NewPath: in.Path, OldLine: in.OldLine, NewLine: in.NewLine,
	})
}

func (s *Server) resolveThread(r *http.Request, c change) (any, error) {
	rv, err := reviewer(c)
	if err != nil {
		return nil, err
	}
	in, err := body[toggle](r)
	if err != nil {
		return nil, err
	}
	return nil, rv.ResolveThread(r.Context(), c.repo, c.number, r.PathValue("thread"), in.On)
}
