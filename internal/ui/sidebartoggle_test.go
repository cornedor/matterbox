package ui

import (
	"strings"
	"testing"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

var ctrlB = tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl}

// ctrl+b hides the sidebar and hands its columns to the messages pane, from
// the composer too, and a second press restores the original layout.
func TestToggleSidebarKey(t *testing.T) {
	for _, f := range []focus{focusMessages, focusInput} {
		m := newUnreadSidebarModel()
		m.openChannelID = "c1"
		m.focus = f
		m.resizeMessagesViewport()
		wide, inputW := m.msgsView.Width(), m.input.Width()
		if !strings.Contains(m.renderViewContent(), "gamma") {
			t.Fatal("sidebar not drawn to begin with")
		}

		tm, _ := m.handleKey(ctrlB)
		m = tm.(Model)
		out := m.renderViewContent()
		if strings.Contains(out, "gamma") {
			t.Errorf("focus %v: hidden sidebar still drawn", f)
		}
		if w := lipgloss.Width(out); w != m.width {
			t.Errorf("focus %v: frame is %d wide, want %d", f, w, m.width)
		}
		if got := m.msgsView.Width(); got != wide+channelsWidth {
			t.Errorf("focus %v: messages width %d, want %d", f, got, wide+channelsWidth)
		}
		if got := m.input.Width(); got != inputW+channelsWidth {
			t.Errorf("focus %v: composer width %d, want %d", f, got, inputW+channelsWidth)
		}
		if x0, _, _, _, _ := m.messagesGeom(); x0 != 1 {
			t.Errorf("focus %v: messages start at column %d, want 1", f, x0)
		}
		if h := m.hitTest(3, tabsHeight+2); h.zone == hitChannel {
			t.Errorf("focus %v: click lands on the hidden sidebar", f)
		}
		if m.focus != f {
			t.Errorf("focus moved from %v to %v", f, m.focus)
		}

		tm, _ = m.handleKey(ctrlB)
		m = tm.(Model)
		if m.msgsView.Width() != wide || !strings.Contains(m.renderViewContent(), "gamma") {
			t.Errorf("focus %v: second press did not restore the sidebar", f)
		}
	}
}

// The filter box is part of the sidebar: opening it brings the sidebar back,
// and hiding the sidebar closes it.
func TestToggleSidebarFilter(t *testing.T) {
	m := newUnreadSidebarModel()
	m.openChannelID = "c3"
	m.focus = focusMessages
	m.filter = textinput.New()
	m.sidebarHidden = true
	tm, _ := m.handleKey(tea.KeyPressMsg{Code: 'f', Text: "f"})
	m = tm.(Model)
	if m.sidebarHidden || !m.filterMode {
		t.Fatalf("f: hidden=%v filterMode=%v", m.sidebarHidden, m.filterMode)
	}
	m.filterValue = "alpha"
	tm, _ = m.handleKey(ctrlB)
	m = tm.(Model)
	if !m.sidebarHidden || m.filterMode || m.filterValue != "" {
		t.Errorf("ctrl+b: hidden=%v filterMode=%v filter=%q", m.sidebarHidden, m.filterMode, m.filterValue)
	}
	if m.channelIdx != 2 {
		t.Errorf("cursor = %d, want the open channel's row 2", m.channelIdx)
	}
}

func TestToggleSidebarCommand(t *testing.T) {
	m := newUnreadSidebarModel()
	for _, c := range m.allCommands() {
		if c.name == "Toggle sidebar" {
			c.run(&m, "")
			if !m.sidebarHidden {
				t.Error("command did not hide the sidebar")
			}
			return
		}
	}
	t.Error("no Toggle sidebar entry in the palette")
}
