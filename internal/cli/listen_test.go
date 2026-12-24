package cli

import (
	"io"
	"log"
	"os"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"

	"matterbox/internal/config"
	"matterbox/internal/control"
	"matterbox/internal/listen"
)

func TestDaemonReloadsOverItsSocket(t *testing.T) {
	// t.TempDir has the name of the test in it, which is too long for a socket on macOS.
	dir, err := os.MkdirTemp("", "mb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv(config.DirEnv, dir)
	save := func(rules ...config.RuleConfig) {
		t.Helper()
		if _, err := config.Update(func(c *config.Config) error { c.Rules = rules; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	logs := []config.RuleActionConfig{{Type: "log"}}
	save(config.RuleConfig{Name: "a", Actions: logs}, config.RuleConfig{Name: "off", Disabled: true, Actions: logs})

	quiet := log.New(io.Discard, "", 0)
	d := &daemon{eng: listen.New(nil, nil, nil, nil, &model.User{}, listen.Options{}, quiet), log: quiet, state: control.Daemon{PID: os.Getpid(), Options: "x"}}
	path, err := control.DaemonPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := control.AskDaemon(path, control.VerbStatus); ok {
		t.Fatal("an answer without a daemon")
	}
	stop, err := d.serve(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := control.AskDaemon(path, control.VerbReload); !ok || got.Rules != 1 || got.Error != "" || got.Options != "x" {
		t.Errorf("reload: %+v %v", got, ok)
	}
	save(config.RuleConfig{Name: "broken", Match: config.RuleMatchConfig{Message: "("}, Actions: logs})
	if got, ok := control.AskDaemon(path, control.VerbReload); !ok || got.Rules != 1 || got.Error == "" {
		t.Errorf("a broken rule keeps the ones it had: %+v %v", got, ok)
	}
	if got, ok := control.AskDaemon(path, control.VerbStatus); !ok || got.Error == "" {
		t.Errorf("the status forgets why: %+v %v", got, ok)
	}
	stop()
	if _, err := os.Stat(path); err == nil {
		t.Error("the socket is left behind")
	}
}
