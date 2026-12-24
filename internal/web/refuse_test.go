package web

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRefuseLogsWhatFailed(t *testing.T) {
	var log strings.Builder
	s := &Server{log: slog.New(slog.NewTextHandler(&log, nil))}
	r := httptest.NewRequest("GET", "/api/avatar/x", nil)
	s.refuse(httptest.NewRecorder(), r, context.Canceled)
	if log.Len() > 0 {
		t.Errorf("logged a request the browser dropped: %s", &log)
	}
	rec := httptest.NewRecorder()
	s.serveImage(rec, r, []byte("<html>sign in</html>"))
	if rec.Code != 415 || !strings.Contains(log.String(), "/api/avatar/x") {
		t.Errorf("a page instead of a picture: %d, logged %q", rec.Code, &log)
	}
}
