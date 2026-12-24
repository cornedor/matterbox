package ui

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"matterbox/internal/config"
)

func TestStreamSummaryStopsBeforeTheModelAnswers(t *testing.T) {
	asked, stopped := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(asked)
		<-r.Context().Done()
		close(stopped)
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-asked; cancel() }()
	if err := StreamSummary(ctx, config.SummaryConfig{Endpoint: srv.URL, Model: "m"}, "me", "text", func(string, string) {}); err == nil {
		t.Error("no error after stopping")
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Error("the model is still asked")
	}
}
