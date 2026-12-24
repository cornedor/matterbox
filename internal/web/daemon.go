package web

import (
	"os"
	"path/filepath"
	"runtime"
	"time"

	"matterbox/internal/config"
	"matterbox/internal/control"
)

// daemonView is the state of `matterbox listen`, which runs the rules and the
// Telegram bridge, and the commands to run it with: the page can't start it.
type daemonView struct {
	IsRunning bool      `json:"running"`
	Version   string    `json:"version,omitempty"`
	Started   time.Time `json:"started,omitzero"`
	Rules     int       `json:"rules"`
	// Error is why the rules it runs aren't the ones in the config.
	Error string `json:"error,omitempty"`
	// IsStale says that settings changed which it only reads when it starts.
	IsStale bool   `json:"stale,omitempty"`
	Start   string `json:"start"`
	Restart string `json:"restart"`
	Log     string `json:"log"`
}

func askDaemon(cfg *config.Config, verb string) daemonView {
	v := daemonView{Start: "matterbox listen", Restart: "matterbox listen"}
	home, _ := os.UserHomeDir()
	installed := func(p ...string) bool {
		_, err := os.Stat(filepath.Join(append([]string{home}, p...)...))
		return err == nil
	}
	const unit, agent = "matterbox-listen.service", "com.matterbox.listen"
	switch {
	case runtime.GOOS == "linux" && installed(".config", "systemd", "user", unit):
		v.Start, v.Restart, v.Log = "systemctl --user enable --now "+unit, "systemctl --user restart "+unit, "journalctl --user -fu "+unit
	case runtime.GOOS == "darwin" && installed("Library", "LaunchAgents", agent+".plist"):
		v.Start, v.Restart, v.Log = "launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/"+agent+".plist", "launchctl kickstart -k gui/$(id -u)/"+agent, "tail -f ~/Library/Logs/matterbox-listen.log"
	}
	path, err := control.DaemonPath()
	if err != nil {
		return v
	}
	d, ok := control.AskDaemon(path, verb)
	if !ok {
		return v
	}
	v.IsRunning, v.Version, v.Started, v.Rules, v.Error, v.IsStale = true, d.Version, d.Started, d.Rules, d.Error, d.Options != cfg.DaemonOptions()
	return v
}
