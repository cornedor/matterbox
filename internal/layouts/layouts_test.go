package layouts

import (
	"errors"
	"testing"

	"matterbox/internal/config"
)

func panel(kind, id string) *Node { return &Node{Panel: &Panel{Kind: kind, ID: id}} }

func TestMergeKeepsWhatAnotherBrowserStored(t *testing.T) {
	t.Setenv(config.DirEnv, t.TempDir())
	one := &Stage{ID: "one", Name: "Release", Tree: &Node{Ratio: 0.5, A: panel("channel", "a"), B: panel("jira", "WEB-1")}}
	two := &Stage{ID: "two", Conversation: "a", Strip: []Tab{{Panel: Panel{Kind: "thread", ID: "t"}, Beside: []string{"channel:a"}}}}
	if err := Merge(map[string]*Stage{"one": one}); err != nil {
		t.Fatal(err)
	}
	if err := Merge(map[string]*Stage{"two": two}); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["one"].Tree.B.Panel.ID != "WEB-1" || got["two"].Strip[0].Beside[0] != "channel:a" {
		t.Errorf("stored %+v", got)
	}
	if err := Merge(map[string]*Stage{"one": nil}); err != nil {
		t.Fatal(err)
	}
	if got, _ = Load(); len(got) != 1 || got["two"] == nil {
		t.Errorf("after removing one: %+v", got)
	}
}

func TestMergeRefusesWhatCannotBeDrawn(t *testing.T) {
	t.Setenv(config.DirEnv, t.TempDir())
	for name, s := range map[string]*Stage{
		"no panels":     {ID: "x"},
		"half a split":  {ID: "x", Tree: &Node{Ratio: 0.5, A: panel("channel", "a")}},
		"no ratio":      {ID: "x", Tree: &Node{A: panel("channel", "a"), B: panel("channel", "b")}},
		"unknown kind":  {ID: "x", Tree: panel("shell", "a")},
		"another's key": {ID: "y", Tree: panel("channel", "a")},
	} {
		if err := Merge(map[string]*Stage{"x": s}); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, err := Load(); err != nil || len(got) != 0 {
		t.Errorf("Load = %v, %v", got, err)
	}
}
