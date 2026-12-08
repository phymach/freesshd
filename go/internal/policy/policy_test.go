package policy

import (
	"testing"

	"github.com/phymach/freesshd/go/internal/config"
)

func TestCheckHost(t *testing.T) {
	pats := []string{"192.168.1.*", "", "10.0.0.?"}
	cases := []struct {
		ip    string
		allow bool
		want  bool
	}{
		{"192.168.1.20", true, true},
		{"10.0.0.5", true, true},
		{"10.0.0.55", true, false},
		{"8.8.8.8", true, false},
		{"192.168.1.20", false, false},
		{"8.8.8.8", false, true},
		{"", true, false},
		{"", false, true},
	}
	for _, c := range cases {
		if got := CheckHost(c.ip, pats, c.allow); got != c.want {
			t.Errorf("CheckHost(%q, allow=%v)=%v want %v", c.ip, c.allow, got, c.want)
		}
	}
	if !CheckHost("1.2.3.4", nil, false) || CheckHost("1.2.3.4", nil, true) {
		t.Error("empty pattern list")
	}
}

func TestMaxConn(t *testing.T) {
	if MaxConnExceeded(100, 0) || MaxConnExceeded(0, 1) || !MaxConnExceeded(1, 1) || !MaxConnExceeded(5, 3) {
		t.Error("MaxConnExceeded")
	}
}

func TestServices(t *testing.T) {
	if r := Shell(nil); !r.UserUnknown || r.Allowed {
		t.Error("nil user")
	}
	if r := Shell(&config.User{Shell: true}); !r.Allowed || !r.ServiceLog {
		t.Error("shell allowed")
	}
	if r := SFTP(&config.User{Shell: true}); r.Allowed || !r.ServiceLog {
		t.Error("sftp denied")
	}
}

func TestForward(t *testing.T) {
	u := &config.User{Tunnel: true}
	nu := &config.User{}
	type tc struct {
		local, only int
		user        *config.User
		host        string
		allowed     bool
		log         string
		unknown     bool
	}
	cases := []tc{
		{0, 0, u, "example.com", false, "local port forwarding is disabled.", false},
		{1, 0, u, "example.com", true, "", false},
		{1, 1, u, "example.com", false, "local port forwarding is limited to localhost.", false},
		{1, 1, u, "127.0.0.1", true, "", false},
		{1, 1, u, "localhost", true, "", false},
		{1, 0, nu, "127.0.0.1", false, "", false},
		{1, 0, nil, "127.0.0.1", false, "", true},
	}
	for i, c := range cases {
		cfg := &config.Config{Tunnel: config.TunnelConfig{LocalTunnel: c.local, LocalTunnelOnly: c.only,
			RemoteTunnel: c.local, RemoteTunnelOnly: c.only}}
		r := LocalForward(cfg, c.user, c.host)
		if r.Allowed != c.allowed || r.UserLog != c.log || r.UserUnknown != c.unknown {
			t.Errorf("local case %d: %+v", i, r)
		}
		r = RemoteForward(cfg, c.user, c.host)
		wantLog := c.log
		if wantLog != "" {
			wantLog = "remote" + wantLog[len("local"):]
		}
		if r.Allowed != c.allowed || r.UserLog != wantLog || r.UserUnknown != c.unknown {
			t.Errorf("remote case %d: %+v", i, r)
		}
	}
	cfg := &config.Config{Tunnel: config.TunnelConfig{RemoteTunnel: 1, RemoteTunnelOnly: 1}}
	lcfg := &config.Config{Tunnel: config.TunnelConfig{LocalTunnel: 1, LocalTunnelOnly: 1}}
	if r := LocalForward(lcfg, u, ""); r.Allowed || r.UserLog != "local port forwarding is limited to localhost." {
		t.Errorf("local forward to empty host must be rejected (C-2): %+v", r)
	}
	if IsLocalhostForLocalForward("") || !IsLocalhostForRemoteForward("") {
		t.Error("IsLocalhost* empty-string semantics")
	}
	if !RemoteForward(cfg, u, "").Allowed {
		t.Error("remote forward with empty bind address should be localhost")
	}
}
