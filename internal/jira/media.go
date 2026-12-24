package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/cornedor/adf/media"
)

// downloadTimeout bounds the transfer of one attachment, which takes longer
// than a call.
const downloadTimeout = 90 * time.Second

// Attachment is a file of an issue.
type Attachment struct {
	ID       string `json:"id"`
	Filename string `json:"filename"`
}

// OpenMedia downloads the file a document of issue key names by its Media
// Services id. Only a file that is named there and attached to the issue;
// else media.ErrNotFound. The caller closes the body.
func (c *Client) OpenMedia(ctx context.Context, key, mediaID string) (name string, body io.ReadCloser, err error) {
	iss, err := c.Get(ctx, key)
	if err != nil {
		return "", nil, err
	}
	docs := []json.RawMessage{iss.DescriptionDoc}
	for _, cm := range iss.Comments {
		docs = append(docs, cm.BodyDoc)
	}
	if !slices.ContainsFunc(media.Refs(docs...), func(r media.Ref) bool { return r.ID == mediaID }) {
		return "", nil, fmt.Errorf("%s: %w", key, media.ErrNotFound)
	}
	names, ids := map[string]string{}, make([]string, 0, len(iss.Attachments))
	for _, a := range iss.Attachments {
		names[a.ID] = a.Filename
		ids = append(ids, a.ID)
	}
	lookup, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	id, err := c.mediaIDs.Find(lookup, c.getter(media.NoRedirect(c.http)), ids, mediaID)
	if err != nil {
		return "", nil, fmt.Errorf("%s: %w", key, err)
	}
	resp, err := c.getter(&http.Client{Timeout: downloadTimeout})(ctx, media.ContentPath(id))
	if err != nil {
		return "", nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return "", nil, statusError(resp.StatusCode, "attachment "+id, nil)
	}
	return names[id], resp.Body, nil
}

// getter does signed GETs on the site with h. Its errors leave the address out:
// after a redirect that is a signed link to the file.
func (c *Client) getter(h *http.Client) media.Get {
	return func(ctx context.Context, path string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
		if err != nil {
			return nil, fmt.Errorf("build request: %w", err)
		}
		req.Header.Set("Authorization", c.auth)
		resp, err := h.Do(req)
		if ue := (*url.Error)(nil); errors.As(err, &ue) {
			err = ue.Err
		}
		if err != nil {
			return nil, fmt.Errorf("call jira: %w", err)
		}
		return resp, nil
	}
}
