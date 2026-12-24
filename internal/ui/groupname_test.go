package ui

import (
	"os"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/config"
)

func TestGroupLabelLeavesOutOurselves(t *testing.T) {
	m := Model{me: &model.User{Id: "meid", Username: "robin"}}
	for name, want := range map[string]string{
		"robin, jonas, lars": "·jonas, lars",
		"alice, robin, lars": "·alice, lars",
		"alice, bob, robin":  "·alice, bob",
		"robin2, jonas":      "·robin2, jonas",
		"Release crew":       "·Release crew",
		"robin":              "·robin",
		"":                   "·group",
	} {
		ch := &model.Channel{Type: model.ChannelTypeGroup, DisplayName: name}
		if got := m.channelLabel(ch); got != want {
			t.Errorf("channelLabel(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestSearchInGroupWithAndWithoutOurselves(t *testing.T) {
	m := Model{me: &model.User{Id: "meid", Username: "robin"}}
	ch := &model.Channel{Type: model.ChannelTypeGroup, DisplayName: "robin, jonas, lars"}
	if got := m.searchInValue(ch); got != "jonas, lars" {
		t.Errorf("searchInValue = %q", got)
	}
	for in, want := range map[string]bool{"jonas, lars": true, "robin, jonas, lars": true, "jonas": false} {
		if got := m.channelMatchesIn(ch, in); got != want {
			t.Errorf("channelMatchesIn(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestGroupNameLeavesABrokenFileAlone(t *testing.T) {
	t.Setenv(config.DirEnv, t.TempDir())
	p, err := groupNamesPath()
	if err != nil {
		t.Fatal(err)
	}
	broken := `{"one": "Harbour",}`
	if err := os.WriteFile(p, []byte(broken), config.FileMode); err != nil {
		t.Fatal(err)
	}
	if _, err := SetGroupName("two", "Crew"); err == nil {
		t.Error("a name was stored over a file that can't be read")
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != broken {
		t.Errorf("file = %q, %v", b, err)
	}
}
