package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// event is one live update as the browser receives it.
type event struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

const (
	subscriberBuffer = 256
	heartbeat        = 25 * time.Second
)

// broadcaster fans events out to the connected browsers.
type broadcaster struct {
	mu   sync.Mutex
	subs map[chan []byte]struct{}
}

func newBroadcaster() *broadcaster { return &broadcaster{subs: map[chan []byte]struct{}{}} }

func (b *broadcaster) subscribe() (<-chan []byte, func()) {
	ch := make(chan []byte, subscriberBuffer)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.subs[ch]; ok {
			delete(b.subs, ch)
			close(ch)
		}
	}
}

func (b *broadcaster) hasSubscribers() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs) > 0
}

// send delivers an event to every browser. One that has fallen a whole buffer
// behind is cut off: its EventSource reconnects and resyncs, which beats
// silently missing messages.
func (b *broadcaster) send(kind string, data any) {
	msg, err := json.Marshal(event{Type: kind, Data: data})
	if err != nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- msg:
		default:
			delete(b.subs, ch)
			close(ch)
		}
	}
}

// serveEvents is the browser's live stream (GET /api/events).
func (s *Server) serveEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	ch, cancel := s.hub.out.subscribe()
	defer cancel()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	hello, err := json.Marshal(event{Type: "hello", Data: map[string]bool{"connected": s.hub.isConnected()}})
	if err != nil {
		return
	}
	fmt.Fprintf(w, "retry: 2000\ndata: %s\n\n", hello)
	// The page may have shown messages before it was listening.
	if authors, err := json.Marshal(event{Type: "people", Data: s.hub.watched()}); err == nil {
		fmt.Fprintf(w, "data: %s\n\n", authors)
	}
	flusher.Flush()
	beat := time.NewTicker(heartbeat)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			fmt.Fprint(w, ": beat\n\n")
		case msg, open := <-ch:
			if !open {
				return
			}
			fmt.Fprintf(w, "data: %s\n\n", msg)
		}
		flusher.Flush()
	}
}

// lines streams a long answer as one JSON object per line.
type lines struct {
	w   http.ResponseWriter
	enc *json.Encoder
}

func newLines(w http.ResponseWriter) *lines {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	return &lines{w: w, enc: json.NewEncoder(w)}
}

func (l *lines) send(v any) {
	_ = l.enc.Encode(v)
	if f, ok := l.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (l *lines) fail(err error) { l.send(map[string]string{"error": err.Error()}) }
