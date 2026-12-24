package cli

import (
	"net"
	"os"
	"strings"
	"testing"

	"matterbox/internal/config"
	"matterbox/internal/web"
)

func TestWebURL(t *testing.T) {
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8485}
	for name, tc := range map[string]struct {
		flags webFlags
		want  string
	}{
		"this machine":   {webFlags{}, "http://127.0.0.1:8485/?token=x"},
		"a certificate":  {webFlags{listen: web.Listen{CertFile: "host.pem"}}, "https://127.0.0.1:8485/?token=x"},
		"a name":         {webFlags{hosts: []string{"chat.example"}}, "http://chat.example:8485/?token=x"},
		"name and port":  {webFlags{hosts: []string{"chat.example:443"}}, "http://chat.example:8485/?token=x"},
		"an IPv6 number": {webFlags{hosts: []string{"[::1]"}}, "http://[::1]:8485/?token=x"},
	} {
		if got := webURL(tc.flags, addr, "token", "x"); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
}

func TestIsAnyAddress(t *testing.T) {
	for host, want := range map[string]bool{"": true, "0.0.0.0": true, "::": true, "127.0.0.1": false, "192.0.2.1": false, "chat.example": false} {
		if got := isAnyAddress(host); got != want {
			t.Errorf("isAnyAddress(%q) = %v", host, got)
		}
	}
}

func TestWebTokenStays(t *testing.T) {
	t.Setenv(config.DirEnv, t.TempDir())
	first, err := webToken()
	if err != nil || first == "" {
		t.Fatalf("token %q, %v", first, err)
	}
	if again, err := webToken(); err != nil || again != first {
		t.Errorf("the token changed between runs (%v)", err)
	}
	p, err := config.File(webTokenFile)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("%s: %v (%v), want it private", strings.TrimPrefix(p, os.TempDir()), st.Mode(), err)
	}
}
