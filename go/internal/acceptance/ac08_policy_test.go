package acceptance

import (
	"os"
	"testing"

	"github.com/phymach/freesshd/go/internal/config"
	"github.com/phymach/freesshd/go/internal/policy"
)

func polCfg(local, localOnly, remote, remoteOnly int) *config.Config {
	c := config.Defaults(os.TempDir() + string(os.PathSeparator))
	c.Tunnel = config.TunnelConfig{LocalTunnel: local, LocalTunnelOnly: localOnly, RemoteTunnel: remote, RemoteTunnelOnly: remoteOnly}
	return c
}

// AC-8 (policy level): every combination of Tunnel / LocalTunnel / LocalTunnelOnly / host.
func TestAC8_LocalForwardMatrix(t *testing.T) {
	type tc struct {
		local, only int
		userTunnel  bool
		host        string
		allowed     bool
		userLog     string
		serviceLog  bool
	}
	const dis = "local port forwarding is disabled."
	const lim = "local port forwarding is limited to localhost."
	cases := []tc{
		{0, 0, true, "127.0.0.1", false, dis, false},
		{0, 0, false, "127.0.0.1", false, dis, false},
		{0, 1, true, "10.0.0.1", false, dis, false}, // disabled wins over limited
		{1, 0, true, "10.0.0.1", true, "", true},
		{1, 0, false, "10.0.0.1", false, "", true}, // user has no Tunnel right: denied + service log
		{1, 0, true, "127.0.0.1", true, "", true},
		{1, 1, true, "127.0.0.1", true, "", true},
		{1, 1, true, "localhost", true, "", true},
		{1, 1, false, "127.0.0.1", false, "", true},
		{1, 1, true, "10.0.0.1", false, lim, false},
		{1, 1, true, "example.com", false, lim, false},
		{1, 1, true, "127.0.0.2", false, lim, false}, // only exact 127.0.0.1/localhost
		// design-changes C-2: empty destination host is NOT localhost for local forwarding
		{1, 1, true, "", false, lim, false},
		{1, 1, false, "", false, lim, false},
		{1, 0, true, "", true, "", true}, // no "Only" restriction: nothing to violate
	}
	for _, c := range cases {
		u := &config.User{Name: "u", Tunnel: c.userTunnel}
		r := policy.LocalForward(polCfg(c.local, c.only, 0, 0), u, c.host)
		if r.Allowed != c.allowed || r.UserLog != c.userLog || r.ServiceLog != c.serviceLog || r.UserUnknown {
			t.Errorf("LocalForward(local=%d only=%d tunnel=%v host=%s) = %+v; want allowed=%v userLog=%q svc=%v",
				c.local, c.only, c.userTunnel, c.host, r, c.allowed, c.userLog, c.serviceLog)
		}
	}
	// unknown user, tunnels enabled -> UserUnknown, not allowed
	r := policy.LocalForward(polCfg(1, 0, 0, 0), nil, "127.0.0.1")
	if r.Allowed || !r.UserUnknown {
		t.Errorf("nil user: %+v", r)
	}
}

func TestAC8_RemoteForwardMatrix(t *testing.T) {
	type tc struct {
		remote, only int
		userTunnel   bool
		bind         string
		allowed      bool
		userLog      string
		serviceLog   bool
	}
	const dis = "remote port forwarding is disabled."
	const lim = "remote port forwarding is limited to localhost."
	cases := []tc{
		{0, 0, true, "127.0.0.1", false, dis, false},
		{0, 1, true, "0.0.0.0", false, dis, false},
		{1, 0, true, "0.0.0.0", true, "", true},
		{1, 0, true, "", true, "", true},
		{1, 0, false, "0.0.0.0", false, "", true},
		{1, 1, true, "127.0.0.1", true, "", true},
		{1, 1, true, "localhost", true, "", true},
		{1, 1, true, "", true, "", true}, // OpenSSH -R default; design section 6
		{1, 1, false, "127.0.0.1", false, "", true},
		{1, 1, true, "0.0.0.0", false, lim, false},
		{1, 1, true, "192.168.1.1", false, lim, false},
	}
	for _, c := range cases {
		u := &config.User{Name: "u", Tunnel: c.userTunnel}
		r := policy.RemoteForward(polCfg(0, 0, c.remote, c.only), u, c.bind)
		if r.Allowed != c.allowed || r.UserLog != c.userLog || r.ServiceLog != c.serviceLog || r.UserUnknown {
			t.Errorf("RemoteForward(remote=%d only=%d tunnel=%v bind=%q) = %+v; want allowed=%v userLog=%q svc=%v",
				c.remote, c.only, c.userTunnel, c.bind, r, c.allowed, c.userLog, c.serviceLog)
		}
	}
}

func TestAC6_AC7_ShellSFTPDecisions(t *testing.T) {
	for _, tc := range []struct {
		name string
		f    func(*config.User) policy.Result
		set  func(*config.User, bool)
	}{
		{"Shell", policy.Shell, func(u *config.User, b bool) { u.Shell = b }},
		{"SFTP", policy.SFTP, func(u *config.User, b bool) { u.SFTP = b }},
	} {
		u := &config.User{Name: "x"}
		tc.set(u, true)
		if r := tc.f(u); !r.Allowed || !r.ServiceLog || r.UserUnknown {
			t.Errorf("%s granted: %+v", tc.name, r)
		}
		tc.set(u, false)
		if r := tc.f(u); r.Allowed || !r.ServiceLog || r.UserUnknown {
			t.Errorf("%s denied: %+v", tc.name, r)
		}
		if r := tc.f(nil); r.Allowed || !r.UserUnknown {
			t.Errorf("%s nil user: %+v", tc.name, r)
		}
	}
}

// design-changes C-2: the old IsLocalhost is split in two.
func TestC2_LocalhostPredicates(t *testing.T) {
	for _, tc := range []struct {
		h             string
		local, remote bool
	}{
		{"127.0.0.1", true, true},
		{"localhost", true, true},
		{"", false, true},
		{"127.0.0.2", false, false},
		{"LOCALHOST", false, false}, // the original compares exact strings
		{"::1", false, false},
		{"0.0.0.0", false, false},
		{"example.com", false, false},
	} {
		if got := policy.IsLocalhostForLocalForward(tc.h); got != tc.local {
			t.Errorf("IsLocalhostForLocalForward(%q) = %v, want %v", tc.h, got, tc.local)
		}
		if got := policy.IsLocalhostForRemoteForward(tc.h); got != tc.remote {
			t.Errorf("IsLocalhostForRemoteForward(%q) = %v, want %v", tc.h, got, tc.remote)
		}
	}
}
