package demo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"matterbox/internal/config"
	"matterbox/internal/forge"
	"matterbox/internal/forge/gitlab"
)

// JiraProject is the key of the demo's Jira project.
const JiraProject = "HARB"

const wordDelay = 25 * time.Millisecond

type issue struct {
	summary, kind, status, priority, assignee, body string
	points                                          *float64
	comments                                        []map[string]any
	files                                           []attachment // shown below body
}

// attachment is a file of an issue: Jira's API knows it by id, its documents by
// media.
type attachment struct {
	id, media, name string
	data            []byte
}

// description is the document of body and the files.
func (is *issue) description() map[string]any {
	doc := document(is.body)
	for _, f := range is.files {
		box := "mediaGroup"
		if strings.HasPrefix(http.DetectContentType(f.data), "image/") {
			box = "mediaSingle"
		}
		doc["content"] = append(doc["content"].([]any), map[string]any{"type": box, "content": []any{
			map[string]any{"type": "media", "attrs": map[string]any{"type": "file", "id": f.media, "collection": "", "alt": f.name}},
		}})
	}
	return doc
}

var (
	jiraUsers      = map[string]string{"u-you": "Robin Vale", "u-mira": "Mira Okafor", "u-jonas": "Jonas Lind"}
	jiraStatuses   = []map[string]string{{"id": "1", "name": "To Do"}, {"id": "2", "name": "In Progress"}, {"id": "3", "name": "In Review"}, {"id": "4", "name": "Done"}}
	jiraPriorities = []map[string]string{{"id": "1", "name": "Highest"}, {"id": "2", "name": "High"}, {"id": "3", "name": "Medium"}, {"id": "4", "name": "Low"}}
)

func nameOf(options []map[string]string, id string) string {
	for _, o := range options {
		if o["id"] == id {
			return o["name"]
		}
	}
	return ""
}

func document(text string) map[string]any {
	var paragraphs []any
	for p := range strings.SplitSeq(text, "\n\n") {
		paragraphs = append(paragraphs, map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": p}}})
	}
	return map[string]any{"type": "doc", "version": 1, "content": paragraphs}
}

func (s *Server) serviceRoutes(mux *http.ServeMux) {
	s.jiraRoutes(mux)
	mux.HandleFunc("POST /v2/check", checkGrammar)
	mux.HandleFunc("POST /v1/chat/completions", chat)
	answer := func(v any) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, v, nil) }
	}
	mux.HandleFunc("GET /v1/models", answer(map[string]any{"data": []map[string]string{{"id": "demo"}, {"id": "demo-large"}}}))
	// Telegram's Bot API, as far as setting it up asks for it.
	mux.HandleFunc("POST /telegram/{bot}/getMe", answer(map[string]any{"ok": true, "result": map[string]any{"id": 1, "username": "harbor_demo_bot"}}))
	mux.HandleFunc("POST /telegram/{bot}/getUpdates", answer(map[string]any{"ok": true, "result": []any{map[string]any{"update_id": 1, "message": map[string]any{
		"message_id": 1, "from": map[string]any{"id": 4242, "username": "robin", "first_name": "Robin"}, "chat": map[string]any{"id": 4242}, "text": "/start"}}}}))
	mux.HandleFunc("POST /telegram/{bot}/sendMessage", answer(map[string]any{"ok": true, "result": map[string]any{"message_id": 2}}))
}

func (s *Server) jiraRoutes(mux *http.ServeMux) {
	const api = " /rest/api/3"
	list := func(v any) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, v, nil) }
	}
	mux.HandleFunc("GET"+api+"/field", list([]map[string]string{{"id": "customfield_1", "name": "Story points"}}))
	mux.HandleFunc("GET"+api+"/priority", list(jiraPriorities))
	mux.HandleFunc("GET"+api+"/project/search", list(map[string]any{"values": []map[string]string{{"key": JiraProject, "name": "Berth planner"}, {"key": "OPS", "name": "Operations"}}}))
	mux.HandleFunc("GET"+api+"/myself", list(map[string]string{"accountId": "u-you", "displayName": jiraUsers["u-you"]}))
	mux.HandleFunc("GET"+api+"/user/assignable/search", func(w http.ResponseWriter, r *http.Request) {
		out := []map[string]string{}
		for _, id := range []string{"u-jonas", "u-mira", "u-you"} {
			if strings.Contains(strings.ToLower(jiraUsers[id]), strings.ToLower(r.URL.Query().Get("query"))) {
				out = append(out, map[string]string{"accountId": id, "displayName": jiraUsers[id]})
			}
		}
		writeJSON(w, out, nil)
	})
	on := func(pattern string, h func(r *http.Request, is *issue) (any, error)) {
		method, suffix, _ := strings.Cut(pattern, " ")
		mux.HandleFunc(method+api+"/issue/{key}"+suffix, func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			defer s.mu.Unlock()
			is := s.issues[r.PathValue("key")]
			if is == nil {
				writeJSON(w, nil, errMissing)
				return
			}
			v, err := h(r, is)
			writeJSON(w, v, err)
		})
	}
	on("GET ", func(r *http.Request, is *issue) (any, error) {
		account := func(id string) any {
			if id == "" {
				return nil
			}
			return map[string]string{"accountId": id, "displayName": jiraUsers[id]}
		}
		attachments := []map[string]string{}
		for _, f := range is.files {
			attachments = append(attachments, map[string]string{"id": f.id, "filename": f.name})
		}
		var priority map[string]string
		for _, p := range jiraPriorities {
			if p["name"] == is.priority {
				priority = p
			}
		}
		return map[string]any{"key": r.PathValue("key"), "fields": map[string]any{
			"summary": is.summary, "description": is.description(), "labels": []string{"planner"}, "updated": "2026-05-12T09:30:00.000+0200",
			"status": map[string]string{"id": "1", "name": is.status}, "priority": priority, "issuetype": map[string]string{"name": is.kind},
			"assignee": account(is.assignee), "reporter": account("u-mira"), "customfield_1": is.points,
			"comment":    map[string]any{"comments": is.comments, "total": len(is.comments)},
			"attachment": attachments,
		}}, nil
	})
	// The content of an attachment is on another service, whose address names the
	// file as the documents do.
	fileOf := func(w http.ResponseWriter, match func(attachment) bool) (attachment, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, issue := range s.issues {
			if i := slices.IndexFunc(issue.files, match); i >= 0 {
				return issue.files[i], true
			}
		}
		writeJSON(w, nil, errMissing)
		return attachment{}, false
	}
	mux.HandleFunc("GET"+api+"/attachment/content/{id}", func(w http.ResponseWriter, r *http.Request) {
		if f, ok := fileOf(w, func(f attachment) bool { return f.id == r.PathValue("id") }); ok {
			http.Redirect(w, r, "/file/"+f.media+"/binary", http.StatusSeeOther)
		}
	})
	mux.HandleFunc("GET /file/{media}/binary", func(w http.ResponseWriter, r *http.Request) {
		if f, ok := fileOf(w, func(f attachment) bool { return f.media == r.PathValue("media") }); ok {
			_, _ = w.Write(f.data)
		}
	})
	on("GET /transitions", func(*http.Request, *issue) (any, error) {
		out := []map[string]any{}
		for _, st := range jiraStatuses {
			out = append(out, map[string]any{"id": st["id"], "name": st["name"], "to": st})
		}
		return map[string]any{"transitions": out}, nil
	})
	on("POST /transitions", func(r *http.Request, is *issue) (any, error) {
		in := read[struct {
			Transition struct {
				ID string `json:"id"`
			} `json:"transition"`
		}](r)
		is.status = nameOf(jiraStatuses, in.Transition.ID)
		return nil, nil
	})
	on("PUT /assignee", func(r *http.Request, is *issue) (any, error) {
		id, _ := read[map[string]any](r)["accountId"].(string)
		is.assignee = id
		return nil, nil
	})
	on("PUT ", func(r *http.Request, is *issue) (any, error) {
		fields := read[struct {
			Fields map[string]json.RawMessage `json:"fields"`
		}](r).Fields
		if raw, ok := fields["priority"]; ok {
			var p map[string]string
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, err
			}
			is.priority = nameOf(jiraPriorities, p["id"])
		}
		if raw, ok := fields["customfield_1"]; ok {
			is.points = nil
			if err := json.Unmarshal(raw, &is.points); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
	on("POST /comment", func(r *http.Request, is *issue) (any, error) {
		is.comments = append(is.comments, map[string]any{
			"author": map[string]string{"accountId": "u-you", "displayName": jiraUsers["u-you"]}, "created": time.Now().Format("2006-01-02T15:04:05.000-0700"),
			"body": read[map[string]any](r)["body"],
		})
		return nil, nil
	})
}

// checkGrammar knows two mistakes, which is enough to see them underlined.
func checkGrammar(w http.ResponseWriter, r *http.Request) {
	matches := []map[string]any{}
	text := r.FormValue("text")
	for wrong, right := range map[string]string{"teh": "the", "recieve": "receive"} {
		if i := strings.Index(text, wrong); i >= 0 {
			matches = append(matches, map[string]any{
				"message": "Possible spelling mistake found.", "shortMessage": "Spelling mistake", "offset": len([]rune(text[:i])), "length": len(wrong),
				"replacements": []map[string]string{{"value": right}}, "rule": map[string]any{"id": "DEMO", "issueType": "misspelling", "category": map[string]string{"id": "TYPOS"}},
			})
		}
	}
	writeJSON(w, map[string]any{"matches": matches}, nil)
}

const demoSummary = `### In short

- **Berth planner**: the new version is on staging and waits for a check by @robin.
- **Incident**: the tide feed stopped for *12 minutes* this morning; the fix is in review.

### Needs you

1. Review the merge request for the tide feed.
2. Vote on the place for the team lunch.`

// chat stands in for a language model: a summary when asked for a stream, else
// one step of the search agent, which searches once and then answers.
func chat(w http.ResponseWriter, r *http.Request) {
	in := read[struct {
		Stream   bool `json:"stream"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}](r)
	if in.Stream {
		streamText(w, r, demoSummary)
		return
	}
	last := in.Messages[len(in.Messages)-1]
	call := func(name string, args map[string]string) {
		b, _ := json.Marshal(args)
		writeJSON(w, map[string]any{"choices": []any{map[string]any{"message": map[string]any{
			"role": "assistant", "content": "", "tool_calls": []any{map[string]any{"id": "call", "type": "function", "function": map[string]string{"name": name, "arguments": string(b)}}},
		}}}}, nil)
	}
	if last.Role == "user" {
		words := strings.Fields(last.Content)
		call("search_messages", map[string]string{"query": strings.Trim(words[len(words)-1], "?.!")})
		return
	}
	call("finish", map[string]string{"answer": "The tide feed stopped at **08:12** because the supplier rotated a certificate. Mira put a fix up for review."})
}

func streamText(w http.ResponseWriter, r *http.Request, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(field, s string) {
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{field: s}}}})
		fmt.Fprintf(w, "data: %s\n\n", b)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-time.After(wordDelay):
		}
	}
	chunk("reasoning_content", "Reading the messages. ")
	chunk("reasoning_content", "Two topics stand out.")
	for _, word := range strings.SplitAfter(text, " ") {
		chunk("content", word)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

// codeHost is a GitLab with one project, kept in memory.
type codeHost struct {
	*gitlab.Client // recognises and builds the links

	mu      sync.Mutex
	changes map[int]*forge.Change
	threads []forge.Thread
}

const codeURL = "https://git.harbor.example"

func newCodeHost() *codeHost {
	return &codeHost{
		Client: gitlab.New(gitlab.Config{BaseURL: codeURL, Token: Token}),
		changes: map[int]*forge.Change{
			42: {
				Repo: "harbor/planner", Number: 42, Title: "Reconnect the tide feed when its certificate changes", State: forge.StateOpen, Author: "mira",
				SourceBranch: "issue/HARB-128-tide-feed", TargetBranch: "main", Assignees: []string{"mira"}, Reviewers: []string{"robin"}, Labels: []string{"bug", "planner"},
				ChangesCount: "3", Mergeable: true, MergeStatus: "mergeable", UpdatedAt: time.Now().Add(-40 * time.Minute),
				Description: "The feed kept the first certificate it saw.\n\n- Read it again on every connect\n- Retry with a **backoff**\n\n```go\nretry.Do(ctx, feed.Connect)\n```",
				Checks: &forge.Checks{Status: forge.StatusSuccess, Label: "passed", Duration: 312, Groups: []forge.Group{
					{Name: "test", Jobs: []forge.Job{{Name: "unit", Status: forge.StatusSuccess}, {Name: "lint", Status: forge.StatusSuccess}}},
					{Name: "deploy", Jobs: []forge.Job{{Name: "staging", Status: forge.StatusManual}}},
				}},
				Approvals: &forge.Approvals{Required: 1, Left: 1},
			},
		},
		threads: []forge.Thread{
			{ID: "t1", Path: "feed/connect.go", OldPath: "feed/connect.go", NewLine: 14, Notes: []forge.Note{{ID: "n1", Author: "jonas", Body: "Should this have an upper limit?", Created: time.Now().Add(-30 * time.Minute)}}},
			{ID: "t2", Resolved: true, Notes: []forge.Note{{ID: "n2", Author: "jonas", Body: "Works on my machine :ship:", Created: time.Now().Add(-20 * time.Minute)}}},
		},
	}
}

// Whoami is a token that can only read and ends soon, so setting it up has
// something to say.
func (c *codeHost) Whoami(context.Context) (forge.Account, error) {
	return forge.Account{Login: "robin", Name: jiraUsers["u-you"], Scopes: []string{"read_api"}, Expires: time.Now().AddDate(0, 0, 20)}, nil
}

var errNoChange = errors.New("no such merge request")

func (c *codeHost) Get(_ context.Context, _ string, number int, _ string) (*forge.Change, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch := c.changes[number]; ch != nil {
		copied := *ch
		return &copied, nil
	}
	return nil, errNoChange
}

func (c *codeHost) Invalidate(string, int) {}

func (c *codeHost) Approve(_ context.Context, _ string, number int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch := c.changes[number]; ch != nil {
		ch.Approvals = &forge.Approvals{Approved: true, Required: 1, By: []string{"robin"}}
		return nil
	}
	return errNoChange
}

func (c *codeHost) Merge(_ context.Context, _ string, number int, _ string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch := c.changes[number]; ch != nil {
		ch.State, ch.Mergeable, ch.MergeStatus = forge.StateMerged, false, "merged"
		return nil
	}
	return errNoChange
}

const connectDiff = `@@ -8,9 +8,16 @@ import (
 // Connect opens the tide feed.
 func (f *Feed) Connect(ctx context.Context) error {
-	if f.cert == nil {
-		f.cert = loadCert(f.path)
+	cert, err := loadCert(f.path)
+	if err != nil {
+		return fmt.Errorf("load certificate: %w", err)
 	}
+	wait := time.Second
+	for f.dial(ctx, cert) != nil {
+		time.Sleep(wait)
+		wait *= 2
+	}
-	return f.dial(ctx)
+	return nil
 }
`

func (c *codeHost) Diff(context.Context, string, int) (*forge.Diff, error) {
	return &forge.Diff{Refs: forge.DiffRefs{BaseSHA: "a1", StartSHA: "a1", HeadSHA: "b2"}, Files: []forge.FileDiff{
		{OldPath: "feed/connect.go", NewPath: "feed/connect.go", Diff: connectDiff},
		{OldPath: "feed/connect_test.go", NewPath: "feed/connect_test.go", New: true, Diff: "@@ -0,0 +1,5 @@\n+package feed\n+\n+func TestConnectReadsTheNewCertificate(t *testing.T) {\n+\tt.Parallel()\n+}\n"},
		{OldPath: "docs/feed.md", NewPath: "docs/feed.md", Diff: "@@ -1,3 +1,3 @@\n # Tide feed\n \n-The certificate is read once.\n+The certificate is read on every connect.\n"},
	}}, nil
}

func (c *codeHost) Threads(context.Context, string, int) ([]forge.Thread, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]forge.Thread(nil), c.threads...), nil
}

func (c *codeHost) AddNote(_ context.Context, _ string, _ int, n forge.NewNote) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	note := forge.Note{ID: fmt.Sprintf("n%d", time.Now().UnixNano()), Author: "robin", Body: n.Body, Created: time.Now()}
	for i := range c.threads {
		if n.ReplyTo != "" && c.threads[i].ID == n.ReplyTo {
			c.threads[i].Notes = append(c.threads[i].Notes, note)
			return nil
		}
	}
	c.threads = append(c.threads, forge.Thread{ID: "t" + note.ID, Path: n.NewPath, OldPath: n.OldPath, OldLine: n.OldLine, NewLine: n.NewLine, Notes: []forge.Note{note}})
	return nil
}

func (c *codeHost) ResolveThread(_ context.Context, _ string, _ int, id string, resolved bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.threads {
		if c.threads[i].ID == id {
			c.threads[i].Resolved = resolved
		}
	}
	return nil
}

// Configure points cfg at the demo's services and turns on what a config can
// add: a local team, a combined channel and the SQL view.
func (s *Server) Configure(cfg *config.Config) {
	on := true
	cfg.ServerURL, cfg.SQLTab = s.URL, &on
	cfg.Summary.Endpoint, cfg.Summary.Model = s.URL, "demo"
	cfg.LanguageTool.Enabled, cfg.LanguageTool.ServerURL = &on, s.URL+"/v2"
	cfg.Jira = config.JiraConfig{BaseURL: s.URL, Email: "robin@harbor.example", APIToken: Token, Projects: []string{JiraProject}}
	cfg.GitLab = config.GitLabConfig{BaseURL: codeURL, Token: Token}
	cfg.CombinedChannels = []config.CombinedChannelConfig{{Name: "Planner crew", Members: []string{"mira"}, Channels: []string{"harbor/berth-planner"}}}
	cfg.LocalTeams = []config.LocalTeamConfig{{
		Name: "Planner", Members: []string{"mira", "jonas", "lars"}, Combined: []string{"Planner crew"},
		Channels: []config.LocalTeamChannelConfig{{Channel: "harbor/berth-planner", Name: "planner"}, {Channel: "harbor/incidents"}},
	}}
}
