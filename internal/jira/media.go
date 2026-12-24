package jira

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
// Services id. Only the issue's own attachments are looked at; media.ErrNotFound
// when none is it. The caller closes the body.
func (c *Client) OpenMedia(ctx context.Context, key, mediaID string) (name string, body io.ReadCloser, err error) {
	iss, err := c.Get(ctx, key)
	if err != nil {
		return "", nil, err
	}
	names, ids := map[string]string{}, make([]string, 0, len(iss.Attachments))
	for _, a := range iss.Attachments {
		names[a.ID] = a.Filename
		ids = append(ids, a.ID)
	}
	id, err := c.findMedia(ctx, ids, mediaID)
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

// findMedia is the attachment that is the file mediaID. One lookup runs at a
// time: a document asks for all its pictures at once, and the first lookup
// answers the others.
func (c *Client) findMedia(ctx context.Context, attachmentIDs []string, mediaID string) (string, error) {
	c.mediaMu.Lock()
	defer c.mediaMu.Unlock()
	return c.mediaIDs.Find(ctx, c.getter(media.NoRedirect(c.http)), attachmentIDs, mediaID)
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
