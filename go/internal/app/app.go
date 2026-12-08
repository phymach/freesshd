// Package app wires the configuration store, logger, session registry and
// the SSH, Telnet and web servers together, and implements start/stop and
// hot reload (design §3.11).
package app

import (
	"errors"
	"fmt"
	"os"

	"github.com/phymach/freesshd/go/internal/auth"
	"github.com/phymach/freesshd/go/internal/config"
	"github.com/phymach/freesshd/go/internal/logging"
	"github.com/phymach/freesshd/go/internal/platform"
	"github.com/phymach/freesshd/go/internal/sessions"
	"github.com/phymach/freesshd/go/internal/sshd"
	"github.com/phymach/freesshd/go/internal/telnetd"
	"github.com/phymach/freesshd/go/internal/web"
)

// App is the assembled freeSSHd service.
type App struct {
	Store    *config.Store
	Log      *logging.Logger
	Sessions *sessions.Registry
	P        platform.Platform
	SSH      *sshd.Server
	Telnet   *telnetd.Server
	Web      *web.Server
}

// LoadConfig reads the INI at path. A missing file yields the defaults,
// which are saved to path (first run).
func LoadConfig(path string) (*config.Config, error) {
	c, err := config.Load(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err := c.Save(path); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// New loads the configuration (creating it with defaults when missing) and
// assembles all components. Nothing is started.
func New(configPath string) (*App, error) {
	return NewWithPlatform(configPath, platform.New())
}

// NewWithPlatform is New with an explicit platform (tests).
func NewWithPlatform(configPath string, p platform.Platform) (*App, error) {
	c, err := LoadConfig(configPath)
	if err != nil {
		return nil, err
	}
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration %s: %w", configPath, err)
	}
	a := &App{
		Store:    config.NewStore(configPath, c),
		Sessions: sessions.NewRegistry(),
		P:        p,
	}
	a.Log = &logging.Logger{Cfg: a.Store.Get, Fallback: p.EventLog}
	authn := &auth.Authenticator{Cfg: a.Store.Get, P: p}
	a.SSH = sshd.New(sshd.Deps{
		Cfg:      a.Store.Get,
		Log:      a.Log,
		Sessions: a.Sessions,
		Auth:     authn,
		P:        p,
		SaveHostKeyPath: func(path string) error {
			return a.Store.Update(func(c *config.Config) error {
				c.SSH.RSAKeyPath = path
				return nil
			})
		},
	})
	a.Telnet = telnetd.New(telnetd.Deps{
		Cfg:      a.Store.Get,
		Log:      a.Log,
		Sessions: a.Sessions,
		Auth:     authn,
		P:        p,
	})
	a.Web = web.New(webAPI{a})
	a.Store.OnChange(a.SSH.ConfigChanged)
	return a, nil
}

// Start starts every enabled server. A failing server is logged and does
// not prevent the others from starting; the first error is returned.
func (a *App) Start() error {
	c := a.Store.Get()
	var first error
	keep := func(err error) {
		if err != nil && first == nil {
			first = err
		}
	}
	if c.SSH.Run == 1 {
		keep(a.SSH.Start())
	}
	if c.Telnet.Run == 1 {
		keep(a.Telnet.Start())
	}
	if c.Web.WebEnabled == 1 {
		if err := a.Web.Start(); err != nil {
			a.Log.Write("Error in starting web admin: " + err.Error())
			keep(err)
		}
	}
	return first
}

// Stop stops all servers.
func (a *App) Stop() {
	_ = a.Web.Stop()
	_ = a.SSH.Stop()
	_ = a.Telnet.Stop()
}

// Reload re-reads the INI file and applies it through Store.Update
// (SIGHUP / service paramchange). On error the current config is kept.
func (a *App) Reload() error {
	c, err := config.Load(a.Store.Path())
	if err != nil {
		return err
	}
	return a.Store.Update(config.ReplaceWith(c))
}

// StartServer starts "ssh" or "telnet". Starting a running server is a no-op.
func (a *App) StartServer(name string) error {
	switch name {
	case "ssh":
		if a.SSH.Running() {
			return nil
		}
		return a.SSH.Start()
	case "telnet":
		if a.Telnet.Running() {
			return nil
		}
		return a.Telnet.Start()
	}
	return fmt.Errorf("unknown server %q", name)
}

// StopServer stops "ssh" or "telnet".
func (a *App) StopServer(name string) error {
	switch name {
	case "ssh":
		return a.SSH.Stop()
	case "telnet":
		return a.Telnet.Stop()
	}
	return fmt.Errorf("unknown server %q", name)
}

// Status reports the state of both protocol servers.
func (a *App) Status() web.Status {
	st := func(running bool, addr fmt.Stringer, proto string) web.ServerStatus {
		s := web.ServerStatus{Running: running, Sessions: a.Sessions.Count(proto)}
		if running && addr != nil {
			s.Addr = addr.String()
		}
		return s
	}
	var sshAddr, telAddr fmt.Stringer
	if ad := a.SSH.Addr(); ad != nil {
		sshAddr = ad
	}
	if ad := a.Telnet.Addr(); ad != nil {
		telAddr = ad
	}
	return web.Status{
		SSH:    st(a.SSH.Running(), sshAddr, sshd.Protocol),
		Telnet: st(a.Telnet.Running(), telAddr, telnetd.Protocol),
	}
}

// webAPI adapts App to web.AppAPI (App's Store/Sessions fields would clash
// with same-named methods).
type webAPI struct{ a *App }

func (w webAPI) ConfigStore() *config.Store          { return w.a.Store }
func (w webAPI) SessionRegistry() *sessions.Registry { return w.a.Sessions }
func (w webAPI) StartServer(name string) error       { return w.a.StartServer(name) }
func (w webAPI) StopServer(name string) error        { return w.a.StopServer(name) }
func (w webAPI) Status() web.Status                  { return w.a.Status() }
