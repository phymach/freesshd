package policy

import "github.com/phymach/freesshd/go/internal/config"

// Result is an access decision plus the log entries it requires.
type Result struct {
	Allowed     bool
	UserLog     string // non-empty -> logger.User(peer, UserLog)
	ServiceLog  bool   // true -> logger.Service(login, svc, Allowed)
	UserUnknown bool   // true -> logger.Conn(..., UserUnknown)
}

func userFlag(u *config.User, flag func(*config.User) bool) Result {
	if u == nil {
		return Result{UserUnknown: true}
	}
	return Result{Allowed: flag(u), ServiceLog: true}
}

// Shell decides shell/exec access.
func Shell(u *config.User) Result {
	return userFlag(u, func(u *config.User) bool { return u.Shell })
}

// SFTP decides SFTP/SCP access.
func SFTP(u *config.User) Result {
	return userFlag(u, func(u *config.User) bool { return u.SFTP })
}

// LocalForward decides a direct-tcpip (ssh -L) request to host.
func LocalForward(c *config.Config, u *config.User, host string) Result {
	if c.Tunnel.LocalTunnel != 1 {
		return Result{UserLog: "local port forwarding is disabled."}
	}
	if c.Tunnel.LocalTunnelOnly == 1 && !IsLocalhostForLocalForward(host) {
		return Result{UserLog: "local port forwarding is limited to localhost."}
	}
	return userFlag(u, func(u *config.User) bool { return u.Tunnel })
}

// RemoteForward decides a tcpip-forward (ssh -R) request for bindAddr.
func RemoteForward(c *config.Config, u *config.User, bindAddr string) Result {
	if c.Tunnel.RemoteTunnel != 1 {
		return Result{UserLog: "remote port forwarding is disabled."}
	}
	if c.Tunnel.RemoteTunnelOnly == 1 && !IsLocalhostForRemoteForward(bindAddr) {
		return Result{UserLog: "remote port forwarding is limited to localhost."}
	}
	return userFlag(u, func(u *config.User) bool { return u.Tunnel })
}

// IsLocalhostForLocalForward reports whether the direct-tcpip destination h
// is "127.0.0.1" or "localhost" (an empty host is not localhost).
func IsLocalhostForLocalForward(h string) bool {
	return h == "127.0.0.1" || h == "localhost"
}

// IsLocalhostForRemoteForward reports whether the tcpip-forward bind
// address h is "127.0.0.1", "localhost" or "" (OpenSSH's default).
func IsLocalhostForRemoteForward(h string) bool {
	return h == "127.0.0.1" || h == "localhost" || h == ""
}
