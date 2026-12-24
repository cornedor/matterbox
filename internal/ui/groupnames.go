package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/config"
	"matterbox/internal/hidden"
)

// Mattermost has no name for a group DM but the list of its members, and won't
// let anybody change it. group_names.json holds the names the user gave their
// groups, by channel id. Only they see them, here and in `matterbox web`.

func groupNamesPath() (string, error) { return config.File("group_names.json") }

// GroupNames returns the names the user gave their group DMs, by channel id. A
// missing or unparsable file reads as none.
func GroupNames() map[string]string {
	names, err := readGroupNames()
	if err != nil {
		return map[string]string{}
	}
	return names
}

func readGroupNames() (map[string]string, error) {
	p, err := groupNamesPath()
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return names, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &names); err != nil {
		return nil, fmt.Errorf("read %s: %w", p, err)
	}
	if names == nil {
		names = map[string]string{}
	}
	return names, nil
}

// SetGroupName names a group DM and returns all names; an empty name gives it
// the list of its members back. A file that can't be read stays as it is.
func SetGroupName(channelID, name string) (map[string]string, error) {
	names, err := readGroupNames()
	if err != nil {
		return nil, err
	}
	if name = strings.Join(strings.Fields(hidden.Strip(name)), " "); name == "" {
		delete(names, channelID)
	} else {
		names[channelID] = name
	}
	p, err := groupNamesPath()
	if err != nil {
		return names, err
	}
	return names, writeJSONAtomic(p, names)
}

// GroupName is how a group DM is called: the user's own name for it, else its
// members without the user, like a DM is named after the other person.
func GroupName(c *model.Channel, username string, own map[string]string) string {
	if n := own[c.Id]; n != "" {
		return n
	}
	return withoutMember(hidden.Strip(c.DisplayName), username)
}

func (m *Model) groupName(c *model.Channel) string {
	username := ""
	if m.me != nil {
		username = m.me.Username
	}
	return GroupName(c, username, m.groupNames)
}

// withoutMember drops username from a comma-separated list of usernames. A
// name that isn't such a list, or holds nobody else, comes back unchanged.
func withoutMember(name, username string) string {
	members := strings.Split(name, ", ")
	others := slices.DeleteFunc(slices.Clone(members), func(u string) bool { return strings.EqualFold(u, username) })
	if len(others) == 0 || len(others) == len(members) {
		return name
	}
	return strings.Join(others, ", ")
}

// groupNameCommand is the palette entry that names the open group DM.
func (m Model) groupNameCommand() (switcherCommand, bool) {
	c := m.findChannel(m.openChannelID)
	if c == nil || c.Type != model.ChannelTypeGroup {
		return switcherCommand{}, false
	}
	id := c.Id
	return switcherCommand{
		name:           "Name " + m.channelLabel(c),
		tid:            "group_name",
		desc:           "a name for this group that only you see",
		argPrompt:      "Name",
		argPlaceholder: "empty: the members",
		run: func(m *Model, arg string) tea.Cmd {
			names, err := SetGroupName(id, arg)
			if err != nil {
				m.status = "name group: " + oneLine(err.Error())
				return nil
			}
			m.groupNames = names
			if c := m.findChannel(id); c != nil {
				m.status = "this group is now " + m.channelLabel(c)
			}
			return nil
		},
	}, true
}
