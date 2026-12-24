// Package layouts keeps which conversations, threads, tickets and files stand
// beside each other. `matterbox web` draws them; they have a file of their own,
// apart from its display preferences, so that the terminal app can read them.
package layouts

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"unicode/utf8"

	"matterbox/internal/config"
)

const (
	fileName = "layouts.json"
	// Limits on what a browser may store.
	maxStages = 500
	maxPanels = 40
	maxData   = 4 << 10
	maxText   = 300
)

// Stage is an arrangement of panels. One with a Conversation is what hangs
// under that conversation in the sidebar; any other is a layout, with several
// conversations or a name of its own.
type Stage struct {
	ID           string `json:"id"`
	Conversation string `json:"conversation,omitempty"`
	Name         string `json:"name,omitempty"` // "" for a layout called after its conversations
	At           int64  `json:"at,omitempty"`   // when it was made, in ms: the order of the sidebar
	Tree         *Node  `json:"tree,omitempty"` // nil when every panel is minimised
	Strip        []Tab  `json:"strip,omitempty"`
}

// Node is a panel, or a split of two nodes: beside each other, or with B under
// A when Down is set. Ratio is the part of the room A gets.
type Node struct {
	Panel *Panel  `json:"panel,omitempty"`
	Down  bool    `json:"down,omitempty"`
	Ratio float64 `json:"ratio,omitempty"`
	A     *Node   `json:"a,omitempty"`
	B     *Node   `json:"b,omitempty"`
}

// Panel is one thing on screen. Kind and ID together are unique in a stage.
type Panel struct {
	Kind  string          `json:"kind"` // channel, thread, jira, change or file
	ID    string          `json:"id"`
	Title string          `json:"title,omitempty"`
	At    int64           `json:"at,omitempty"`   // when it joined, in ms
	Data  json.RawMessage `json:"data,omitempty"` // what its kind needs to open it
}

// Tab is a minimised panel with the place it goes back to: before or after the
// panels Beside, each a kind and an id joined by a colon.
type Tab struct {
	Panel  Panel    `json:"panel"`
	Beside []string `json:"beside,omitempty"`
	Down   bool     `json:"down,omitempty"`
	Before bool     `json:"before,omitempty"`
	Ratio  float64  `json:"ratio,omitempty"`
}

var kinds = map[string]bool{"channel": true, "thread": true, "jira": true, "change": true, "file": true}

func (p *Panel) check() error {
	if !kinds[p.Kind] || p.ID == "" || len(p.ID) > maxText || utf8.RuneCountInString(p.Title) > maxText || len(p.Data) > maxData {
		return errors.New("a panel needs a known kind and an id")
	}
	return nil
}

// check walks a tree and returns how many panels it holds.
func (n *Node) check() (int, error) {
	if n.Panel != nil {
		return 1, n.Panel.check()
	}
	if n.A == nil || n.B == nil || n.Ratio <= 0 || n.Ratio >= 1 {
		return 0, errors.New("a split needs two sides and a ratio between them")
	}
	a, err := n.A.check()
	if err != nil {
		return 0, err
	}
	b, err := n.B.check()
	return a + b, err
}

func (s *Stage) check() error {
	if len(s.ID) > maxText || len(s.Conversation) > maxText || utf8.RuneCountInString(s.Name) > maxText {
		return errors.New("a name is too long")
	}
	count := len(s.Strip)
	if s.Tree != nil {
		n, err := s.Tree.check()
		if err != nil {
			return err
		}
		count += n
	}
	for i := range s.Strip {
		if err := s.Strip[i].Panel.check(); err != nil {
			return err
		}
	}
	if count == 0 || count > maxPanels {
		return fmt.Errorf("a layout holds 1 to %d panels", maxPanels)
	}
	return nil
}

// ErrRefused is what Merge returns for a stage that can't be stored, however
// often it is tried.
var ErrRefused = errors.New("this layout can't be saved")

var mu sync.Mutex

// Load returns the stages by id. A file that doesn't exist yet reads as none.
func Load() (map[string]*Stage, error) {
	stages := map[string]*Stage{}
	p, err := config.File(fileName)
	if err != nil {
		return stages, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return stages, nil
	}
	if err != nil {
		return stages, err
	}
	if err := json.Unmarshal(b, &stages); err != nil {
		return map[string]*Stage{}, fmt.Errorf("read %s: %w", fileName, err)
	}
	maps.DeleteFunc(stages, func(_ string, s *Stage) bool { return s == nil })
	return stages, nil
}

// Merge stores the changed stages over what is on disk, so that two browsers
// don't undo each other's work; nil removes one.
func Merge(changed map[string]*Stage) error {
	for id, s := range changed {
		if s == nil {
			continue
		}
		if s.ID != id {
			return fmt.Errorf("%w: it has another id", ErrRefused)
		}
		if err := s.check(); err != nil {
			return fmt.Errorf("%w: %w", ErrRefused, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	stages, err := Load()
	if err != nil {
		return err
	}
	maps.Copy(stages, changed)
	maps.DeleteFunc(stages, func(_ string, s *Stage) bool { return s == nil })
	if len(stages) > maxStages {
		return fmt.Errorf("%w: there are %d already", ErrRefused, maxStages)
	}
	p, err := config.File(fileName)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(stages, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, config.FileMode); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
