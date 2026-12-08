// Package config reads and writes FreeSSHDService.ini with the same section
// and key names, defaults and encodings as the original freeSSHd.
package config

import (
	"crypto/sha1"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// TelnetConfig is the [Telnet server] section.
type TelnetConfig struct {
	ListenAddress  string `json:"TelnetListenAddress"`
	ListenPort     int    `json:"TelnetListenPort"`
	MaxConnections int    `json:"TelnetMaxConnections"`
	Timeout        int    `json:"TelnetTimeout"`
	Banner         string `json:"TelnetBanner"`
	CMD            string `json:"TelnetCMD"`
	Run            int    `json:"TelnetRun"`
	NewConsole     int    `json:"TelnetNewConsole"` // stored only
}

// SSHConfig is the [SSH server] section.
type SSHConfig struct {
	ListenAddress  string `json:"SSHListenAddress"`
	ListenPort     int    `json:"SSHListenPort"`
	MaxConnections int    `json:"SSHMaxConnections"`
	Timeout        int    `json:"SSHTimeout"`
	Banner         string `json:"SSHBanner"`
	CMD            string `json:"SSHCMD"`
	Run            int    `json:"SSHRun"`
	NewConsole     int    `json:"SSHNewConsole"` // stored only
	Ciphers        int    `json:"SSHCiphers"`
	MACs           int    `json:"SSHMACs"` // stored only
	PasswordAuth   int    `json:"SSHPasswordAuth"`
	PublickeyAuth  int    `json:"SSHPublickeyAuth"`
	PublickeyPath  string `json:"SSHPublickeyPath"`
	RSAKeyPath     string `json:"RSAKeyPath"`
	DSAKeyPath     string `json:"DSAKeyPath"`
}

// Authentication policy values for SSHPasswordAuth / SSHPublickeyAuth.
const (
	AuthAllowed  = 0
	AuthDisabled = 1
	AuthRequired = 2
)

// TunnelConfig is the [SSH tunneling] section.
type TunnelConfig struct {
	LocalTunnel      int `json:"SSHLocalTunnel"`
	LocalTunnelOnly  int `json:"SSHLocalTunnelOnly"`
	RemoteTunnel     int `json:"SSHRemoteTunnel"`
	RemoteTunnelOnly int `json:"SSHRemoteTunnelOnly"`
}

// SFTPConfig is the [SFTP] section.
type SFTPConfig struct {
	HomePath string `json:"SFTPHomePath"`
}

// AccessConfig is the [Access filtering] section.
type AccessConfig struct {
	HostRestrictions      []string `json:"HostRestrictions"`
	HostRestrictionsAllow int      `json:"HostRestrictionsAllow"`
}

// LoggingConfig is the [Logging] section.
type LoggingConfig struct {
	LogEvents    int
	LogFilePath  string
	LogResolveIP int
}

// UpdateConfig is the [Automatic updates] section (stored only).
type UpdateConfig struct {
	UpdateCheckOnStartup int
	UpdateDontPrompt     int
	UpdateShowMessages   int
	UpdateLastMessageID  int
}

// WebConfig is the new [Web admin] section.
type WebConfig struct {
	WebEnabled       int
	WebListenAddress string
	WebListenPort    int
	WebPasswordHash  string `json:"-"`
}

// AuthType is User<N>.Auth.
type AuthType int

const (
	AuthNT         AuthType = 0
	AuthSHA1       AuthType = 1
	AuthPubkeyOnly AuthType = 2
)

// User is one User<N> section.
type User struct {
	Name     string   `json:"Name"`
	Auth     AuthType `json:"Auth"`
	Password [20]byte `json:"-"`
	Domain   string   `json:"Domain"`
	Shell    bool
	SFTP     bool
	Tunnel   bool

	extra []iniKey // unknown keys of this user's section
}

// SetPassword stores SHA1(plain) when the user uses SHA1 authentication.
// Other authentication types are left unchanged.
func (u *User) SetPassword(plain string) {
	if u.Auth == AuthSHA1 {
		u.Password = sha1.Sum([]byte(plain))
	}
}

// IsPasswordSet follows the original: for SHA1 users the hash must not be
// all zeros; other types always report true.
func (u *User) IsPasswordSet() bool {
	if u.Auth != AuthSHA1 {
		return true
	}
	return u.Password != [20]byte{}
}

// Config is the complete freeSSHd configuration.
type Config struct {
	Telnet  TelnetConfig
	SSH     SSHConfig
	Tunnel  TunnelConfig
	SFTP    SFTPConfig
	Access  AccessConfig
	Logging LoggingConfig
	Update  UpdateConfig
	Web     WebConfig
	Users   []User

	BaseDir string `json:"-"` // directory of the config file, with trailing separator

	raw *iniFile // the file as read, for preserving unknown sections/keys
}

// DefaultShell returns %COMSPEC%, or cmd.exe on Windows / /bin/sh elsewhere.
func DefaultShell() string {
	if s := os.Getenv("COMSPEC"); s != "" {
		return s
	}
	if runtime.GOOS == "windows" {
		return "cmd.exe"
	}
	return "/bin/sh"
}

// Defaults returns the configuration freeSSHd uses when keys are missing.
func Defaults(baseDir string) *Config {
	baseDir = withSep(baseDir)
	sh := DefaultShell()
	return &Config{
		Telnet: TelnetConfig{ListenAddress: "0.0.0.0", ListenPort: 23, CMD: sh, NewConsole: 1},
		SSH: SSHConfig{ListenAddress: "0.0.0.0", ListenPort: 22, CMD: sh, Run: 1, NewConsole: 1,
			MACs: 65535, PublickeyPath: baseDir},
		SFTP:    SFTPConfig{HomePath: "$HOME\\"},
		Logging: LoggingConfig{LogFilePath: baseDir + "freesshd.log"},
		Update:  UpdateConfig{UpdateCheckOnStartup: 1, UpdateShowMessages: 1},
		Web:     WebConfig{WebEnabled: 1, WebListenAddress: "127.0.0.1", WebListenPort: 8022},
		BaseDir: baseDir,
	}
}

func withSep(dir string) string {
	if dir == "" {
		return dir
	}
	if !strings.HasSuffix(dir, string(os.PathSeparator)) && !strings.HasSuffix(dir, "/") {
		dir += string(os.PathSeparator)
	}
	return dir
}

func baseDirOf(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	return withSep(filepath.Dir(abs))
}

// Section names.
const (
	secTelnet = "Telnet server"
	secSSH    = "SSH server"
	secTunnel = "SSH tunneling"
	secSFTP   = "SFTP"
	secAccess = "Access filtering"
	secLog    = "Logging"
	secUpdate = "Automatic updates"
	secWeb    = "Web admin"
	secUsers  = "Users"
)

// knownKeys lists, per known section, the keys this package manages (in
// write order). Keys listed here but not written (SSHCompression) are
// dropped on save, as in the original.
var knownKeys = []struct {
	section string
	keys    []string
}{
	{secTelnet, []string{"TelnetListenAddress", "TelnetListenPort", "TelnetMaxConnections", "TelnetTimeout",
		"TelnetBanner", "TelnetCMD", "TelnetRun", "TelnetNewConsole"}},
	{secSSH, []string{"SSHListenAddress", "SSHListenPort", "SSHMaxConnections", "SSHTimeout", "SSHBanner",
		"SSHCMD", "SSHRun", "SSHNewConsole", "SSHCiphers", "SSHMACs", "SSHPasswordAuth", "SSHPublickeyAuth",
		"SSHPublickeyPath", "RSAKeyPath", "DSAKeyPath", "SSHCompression"}},
	{secTunnel, []string{"SSHLocalTunnel", "SSHLocalTunnelOnly", "SSHRemoteTunnel", "SSHRemoteTunnelOnly"}},
	{secSFTP, []string{"SFTPHomePath"}},
	{secAccess, []string{"HostRestrictions", "HostRestrictionsAllow"}},
	{secLog, []string{"LogEvents", "LogFilePath", "LogResolveIP"}},
	{secUpdate, []string{"UpdateCheckOnStartup", "UpdateDontPrompt", "UpdateShowMessages", "UpdateLastMessageID"}},
	{secWeb, []string{"WebEnabled", "WebListenAddress", "WebListenPort", "WebPasswordHash"}},
	{secUsers, []string{"UserCount"}},
}

var userKeys = []string{"Name", "Auth", "Password", "Domain", "Shell", "SFTP", "Tunnel"}

func isKnownSection(name string) bool {
	for _, k := range knownKeys {
		if strings.EqualFold(k.section, name) {
			return true
		}
	}
	return isUserSection(name)
}

func isUserSection(name string) bool {
	if len(name) < 5 || !strings.EqualFold(name[:4], "User") {
		return false
	}
	_, err := strconv.Atoi(name[4:])
	return err == nil
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

// Load reads the INI file at path. When the file does not exist it returns
// Defaults together with an error that wraps os.ErrNotExist.
func Load(path string) (*Config, error) {
	base := baseDirOf(path)
	data, err := os.ReadFile(path)
	if err != nil {
		return Defaults(base), fmt.Errorf("load config %s: %w", path, err)
	}
	return parse(data, base), nil
}

// parse builds a Config from INI bytes.
func parse(data []byte, baseDir string) *Config {
	f := parseINI(data)
	c := Defaults(baseDir)
	c.raw = f

	t := &c.Telnet
	t.ListenAddress = f.getString(secTelnet, "TelnetListenAddress", t.ListenAddress)
	t.ListenPort = f.getInt(secTelnet, "TelnetListenPort", t.ListenPort)
	t.MaxConnections = f.getInt(secTelnet, "TelnetMaxConnections", t.MaxConnections)
	t.Timeout = f.getInt(secTelnet, "TelnetTimeout", t.Timeout)
	t.Banner = f.getString(secTelnet, "TelnetBanner", t.Banner)
	t.CMD = f.getString(secTelnet, "TelnetCMD", t.CMD)
	t.Run = f.getInt(secTelnet, "TelnetRun", t.Run)
	t.NewConsole = f.getInt(secTelnet, "TelnetNewConsole", t.NewConsole)

	s := &c.SSH
	s.ListenAddress = f.getString(secSSH, "SSHListenAddress", s.ListenAddress)
	s.ListenPort = f.getInt(secSSH, "SSHListenPort", s.ListenPort)
	s.MaxConnections = f.getInt(secSSH, "SSHMaxConnections", s.MaxConnections)
	s.Timeout = f.getInt(secSSH, "SSHTimeout", s.Timeout)
	s.Banner = f.getString(secSSH, "SSHBanner", s.Banner)
	s.CMD = f.getString(secSSH, "SSHCMD", s.CMD)
	s.Run = f.getInt(secSSH, "SSHRun", s.Run)
	s.NewConsole = f.getInt(secSSH, "SSHNewConsole", s.NewConsole)
	s.Ciphers = f.getInt(secSSH, "SSHCiphers", s.Ciphers)
	s.MACs = f.getInt(secSSH, "SSHMACs", s.MACs)
	s.PasswordAuth = f.getInt(secSSH, "SSHPasswordAuth", s.PasswordAuth)
	s.PublickeyAuth = f.getInt(secSSH, "SSHPublickeyAuth", s.PublickeyAuth)
	s.PublickeyPath = f.getString(secSSH, "SSHPublickeyPath", s.PublickeyPath)
	s.RSAKeyPath = f.getString(secSSH, "RSAKeyPath", s.RSAKeyPath)
	s.DSAKeyPath = f.getString(secSSH, "DSAKeyPath", s.DSAKeyPath)

	tu := &c.Tunnel
	tu.LocalTunnel = f.getInt(secTunnel, "SSHLocalTunnel", tu.LocalTunnel)
	tu.LocalTunnelOnly = f.getInt(secTunnel, "SSHLocalTunnelOnly", tu.LocalTunnelOnly)
	tu.RemoteTunnel = f.getInt(secTunnel, "SSHRemoteTunnel", tu.RemoteTunnel)
	tu.RemoteTunnelOnly = f.getInt(secTunnel, "SSHRemoteTunnelOnly", tu.RemoteTunnelOnly)

	c.SFTP.HomePath = f.getString(secSFTP, "SFTPHomePath", c.SFTP.HomePath)

	c.Access.HostRestrictions = decodeHostRestrictions(f.getString(secAccess, "HostRestrictions", ""))
	c.Access.HostRestrictionsAllow = f.getInt(secAccess, "HostRestrictionsAllow", c.Access.HostRestrictionsAllow)

	l := &c.Logging
	l.LogEvents = f.getInt(secLog, "LogEvents", l.LogEvents)
	l.LogFilePath = f.getString(secLog, "LogFilePath", l.LogFilePath)
	l.LogResolveIP = f.getInt(secLog, "LogResolveIP", l.LogResolveIP)

	u := &c.Update
	u.UpdateCheckOnStartup = f.getInt(secUpdate, "UpdateCheckOnStartup", u.UpdateCheckOnStartup)
	u.UpdateDontPrompt = f.getInt(secUpdate, "UpdateDontPrompt", u.UpdateDontPrompt)
	u.UpdateShowMessages = f.getInt(secUpdate, "UpdateShowMessages", u.UpdateShowMessages)
	u.UpdateLastMessageID = f.getInt(secUpdate, "UpdateLastMessageID", u.UpdateLastMessageID)

	w := &c.Web
	w.WebEnabled = f.getInt(secWeb, "WebEnabled", w.WebEnabled)
	w.WebListenAddress = f.getString(secWeb, "WebListenAddress", w.WebListenAddress)
	w.WebListenPort = f.getInt(secWeb, "WebListenPort", w.WebListenPort)
	w.WebPasswordHash = f.getString(secWeb, "WebPasswordHash", w.WebPasswordHash)

	n := f.getInt(secUsers, "UserCount", 0)
	for i := 0; i < n; i++ {
		sec := "User" + strconv.Itoa(i)
		usr := User{
			Name:   f.getString(sec, "Name", "???"),
			Auth:   AuthType(f.getInt(sec, "Auth", 0)),
			Domain: f.getString(sec, "Domain", ""),
			Shell:  f.getInt(sec, "Shell", 0) != 0,
			SFTP:   f.getInt(sec, "SFTP", 0) != 0,
			Tunnel: f.getInt(sec, "Tunnel", 0) != 0,
		}
		if pw, ok := f.get(sec, "Password"); ok {
			if b, ok := DecodeStruct(pw, 20); ok {
				copy(usr.Password[:], b)
			}
		}
		if us := f.section(sec); us != nil {
			for _, k := range us.Keys {
				if !containsFold(userKeys, k.Key) {
					usr.extra = append(usr.extra, k)
				}
			}
		}
		c.Users = append(c.Users, usr)
	}
	return c
}

func itoa(i int) string { return strconv.Itoa(i) }

func b01(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// toINI renders the configuration, merging unknown keys and sections from
// the file that was loaded.
func (c *Config) toINI() *iniFile {
	f := newINI()
	t, s, tu, l, u, w := c.Telnet, c.SSH, c.Tunnel, c.Logging, c.Update, c.Web

	f.set(secTelnet, "TelnetListenAddress", t.ListenAddress)
	f.set(secTelnet, "TelnetListenPort", itoa(t.ListenPort))
	f.set(secTelnet, "TelnetMaxConnections", itoa(t.MaxConnections))
	f.set(secTelnet, "TelnetTimeout", itoa(t.Timeout))
	f.set(secTelnet, "TelnetBanner", t.Banner)
	f.set(secTelnet, "TelnetCMD", t.CMD)
	f.set(secTelnet, "TelnetRun", itoa(t.Run))
	f.set(secTelnet, "TelnetNewConsole", itoa(t.NewConsole))

	f.set(secSSH, "SSHListenAddress", s.ListenAddress)
	f.set(secSSH, "SSHListenPort", itoa(s.ListenPort))
	f.set(secSSH, "SSHMaxConnections", itoa(s.MaxConnections))
	f.set(secSSH, "SSHTimeout", itoa(s.Timeout))
	f.set(secSSH, "SSHBanner", s.Banner)
	f.set(secSSH, "SSHCMD", s.CMD)
	f.set(secSSH, "SSHRun", itoa(s.Run))
	f.set(secSSH, "SSHNewConsole", itoa(s.NewConsole))
	f.set(secSSH, "SSHCiphers", itoa(s.Ciphers))
	f.set(secSSH, "SSHMACs", itoa(s.MACs))
	f.set(secSSH, "SSHPasswordAuth", itoa(s.PasswordAuth))
	f.set(secSSH, "SSHPublickeyAuth", itoa(s.PublickeyAuth))
	f.set(secSSH, "SSHPublickeyPath", s.PublickeyPath)
	f.set(secSSH, "RSAKeyPath", s.RSAKeyPath)
	f.set(secSSH, "DSAKeyPath", s.DSAKeyPath)

	f.set(secTunnel, "SSHLocalTunnel", itoa(tu.LocalTunnel))
	f.set(secTunnel, "SSHLocalTunnelOnly", itoa(tu.LocalTunnelOnly))
	f.set(secTunnel, "SSHRemoteTunnel", itoa(tu.RemoteTunnel))
	f.set(secTunnel, "SSHRemoteTunnelOnly", itoa(tu.RemoteTunnelOnly))

	f.set(secSFTP, "SFTPHomePath", c.SFTP.HomePath)

	f.set(secAccess, "HostRestrictions", encodeHostRestrictions(c.Access.HostRestrictions))
	f.set(secAccess, "HostRestrictionsAllow", itoa(c.Access.HostRestrictionsAllow))

	f.set(secLog, "LogEvents", itoa(l.LogEvents))
	f.set(secLog, "LogFilePath", l.LogFilePath)
	f.set(secLog, "LogResolveIP", itoa(l.LogResolveIP))

	f.set(secUpdate, "UpdateCheckOnStartup", itoa(u.UpdateCheckOnStartup))
	f.set(secUpdate, "UpdateDontPrompt", itoa(u.UpdateDontPrompt))
	f.set(secUpdate, "UpdateShowMessages", itoa(u.UpdateShowMessages))
	f.set(secUpdate, "UpdateLastMessageID", itoa(u.UpdateLastMessageID))

	f.set(secWeb, "WebEnabled", itoa(w.WebEnabled))
	f.set(secWeb, "WebListenAddress", w.WebListenAddress)
	f.set(secWeb, "WebListenPort", itoa(w.WebListenPort))
	f.set(secWeb, "WebPasswordHash", w.WebPasswordHash)

	f.set(secUsers, "UserCount", itoa(len(c.Users)))

	// Unknown keys of known (non-user) sections go at the end of the section.
	if c.raw != nil {
		for _, kk := range knownKeys {
			rs := c.raw.section(kk.section)
			if rs == nil {
				continue
			}
			for _, k := range rs.Keys {
				if !containsFold(kk.keys, k.Key) {
					f.set(kk.section, k.Key, k.Value)
				}
			}
		}
	}

	for i, usr := range c.Users {
		sec := "User" + itoa(i)
		f.set(sec, "Name", usr.Name)
		f.set(sec, "Auth", itoa(int(usr.Auth)))
		f.set(sec, "Password", EncodeStruct(usr.Password[:]))
		f.set(sec, "Domain", usr.Domain)
		f.set(sec, "Shell", b01(usr.Shell))
		f.set(sec, "SFTP", b01(usr.SFTP))
		f.set(sec, "Tunnel", b01(usr.Tunnel))
		for _, k := range usr.extra {
			f.set(sec, k.Key, k.Value)
		}
	}

	if c.raw != nil {
		for _, rs := range c.raw.Sections {
			if isKnownSection(rs.Name) {
				continue
			}
			f.Sections = append(f.Sections, &iniSection{Name: rs.Name, Keys: append([]iniKey(nil), rs.Keys...)})
		}
	}
	return f
}

// Bytes returns the INI representation of c.
func (c *Config) Bytes() []byte { return c.toINI().bytes() }

// Save writes the configuration to path atomically (temp file + rename).
func (c *Config) Save(path string) error {
	data := c.Bytes()
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".freesshd-*.tmp")
	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("save config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("save config: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("save config: %w", err)
	}
	return nil
}

// Clone returns a deep copy of c.
func (c *Config) Clone() *Config {
	n := *c
	n.Access.HostRestrictions = append([]string(nil), c.Access.HostRestrictions...)
	if c.Users != nil {
		n.Users = make([]User, len(c.Users))
		for i, u := range c.Users {
			u.extra = append([]iniKey(nil), u.extra...)
			n.Users[i] = u
		}
	}
	n.raw = c.raw.clone()
	return &n
}

// FindUser returns the user with the given name (case-insensitive) or nil.
func (c *Config) FindUser(name string) *User {
	for i := range c.Users {
		if strings.EqualFold(c.Users[i].Name, name) {
			return &c.Users[i]
		}
	}
	return nil
}

// ValidationError reports an invalid field.
type ValidationError struct {
	Field string
	Msg   string
}

func (e *ValidationError) Error() string { return e.Field + ": " + e.Msg }

// IsValidationError reports whether err is a *ValidationError.
func IsValidationError(err error) bool {
	var ve *ValidationError
	return errors.As(err, &ve)
}

func verr(field, format string, a ...any) error {
	return &ValidationError{Field: field, Msg: fmt.Sprintf(format, a...)}
}

func checkPort(field string, p int) error {
	if p < 0 || p > 65535 {
		return verr(field, "port must be between 0 and 65535")
	}
	return nil
}

func checkNonNeg(field string, v int) error {
	if v < 0 {
		return verr(field, "must not be negative")
	}
	return nil
}

func checkBool(field string, v int) error {
	if v != 0 && v != 1 {
		return verr(field, "must be 0 or 1")
	}
	return nil
}

func checkIP(field, v string) error {
	if net.ParseIP(v) == nil {
		return verr(field, "invalid IP address %q", v)
	}
	return nil
}

// Validate checks the configuration and returns a *ValidationError for the
// first problem found.
func (c *Config) Validate() error {
	checks := []error{
		checkIP("TelnetListenAddress", c.Telnet.ListenAddress),
		checkPort("TelnetListenPort", c.Telnet.ListenPort),
		checkNonNeg("TelnetMaxConnections", c.Telnet.MaxConnections),
		checkNonNeg("TelnetTimeout", c.Telnet.Timeout),
		checkBool("TelnetRun", c.Telnet.Run),
		checkIP("SSHListenAddress", c.SSH.ListenAddress),
		checkPort("SSHListenPort", c.SSH.ListenPort),
		checkNonNeg("SSHMaxConnections", c.SSH.MaxConnections),
		checkNonNeg("SSHTimeout", c.SSH.Timeout),
		checkBool("SSHRun", c.SSH.Run),
		checkBool("HostRestrictionsAllow", c.Access.HostRestrictionsAllow),
		checkBool("SSHLocalTunnel", c.Tunnel.LocalTunnel),
		checkBool("SSHLocalTunnelOnly", c.Tunnel.LocalTunnelOnly),
		checkBool("SSHRemoteTunnel", c.Tunnel.RemoteTunnel),
		checkBool("SSHRemoteTunnelOnly", c.Tunnel.RemoteTunnelOnly),
		checkBool("LogEvents", c.Logging.LogEvents),
		checkBool("LogResolveIP", c.Logging.LogResolveIP),
		checkBool("WebEnabled", c.Web.WebEnabled),
		checkIP("WebListenAddress", c.Web.WebListenAddress),
		checkPort("WebListenPort", c.Web.WebListenPort),
	}
	for _, e := range checks {
		if e != nil {
			return e
		}
	}
	if v := c.SSH.PasswordAuth; v < 0 || v > 2 {
		return verr("SSHPasswordAuth", "must be 0, 1 or 2")
	}
	if v := c.SSH.PublickeyAuth; v < 0 || v > 2 {
		return verr("SSHPublickeyAuth", "must be 0, 1 or 2")
	}
	if v := c.SSH.Ciphers; v < 0 || v > 8 {
		return verr("SSHCiphers", "must be between 0 and 8")
	}
	seen := map[string]bool{}
	for i, u := range c.Users {
		f := fmt.Sprintf("Users[%d].Name", i)
		if u.Name == "" {
			return verr(f, "user name must not be empty")
		}
		if strings.ContainsAny(u.Name, `\/:*?"<>|`) {
			return verr(f, "user name must not contain any of \\ / : * ? \" < > |")
		}
		key := strings.ToLower(u.Name)
		if seen[key] {
			return verr(f, "duplicate user name %q", u.Name)
		}
		seen[key] = true
		if u.Auth < 0 || u.Auth > 2 {
			return verr(fmt.Sprintf("Users[%d].Auth", i), "must be 0, 1 or 2")
		}
	}
	return nil
}
