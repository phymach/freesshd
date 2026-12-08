package acceptance

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/phymach/freesshd/go/internal/config"
)

// An INI as the original (Win32 WritePrivateProfileString) would produce it,
// plus deliberately odd things the reader must cope with: different key case,
// quoted value, comment, unknown key/section, missing keys, LF/CRLF.
const origINI = `[Telnet server]
TelnetListenAddress=127.0.0.1
TelnetListenPort=2323
TelnetMaxConnections=5
TelnetBanner=hello telnet
TelnetCMD=C:\Windows\system32\cmd.exe
TelnetRun=1
TelnetNewConsole=0

[SSH server]
SSHListenAddress=10.1.2.3
sshlistenport=2200
SSHMaxConnections=7
SSHTimeout=90
SSHBanner="quoted banner"
SSHCMD=C:\Windows\system32\cmd.exe
SSHRun=0
SSHNewConsole=0
SSHCiphers=7
SSHMACs=123
SSHPasswordAuth=2
SSHPublickeyAuth=1
SSHPublickeyPath=C:\keys
RSAKeyPath=C:\rsa.key
DSAKeyPath=C:\dsa.key
SSHCompression=5
FutureKey=keep-me

[SSH tunneling]
SSHLocalTunnel=1
SSHLocalTunnelOnly=1
SSHRemoteTunnel=1
SSHRemoteTunnelOnly=0

[SFTP]
SFTPHomePath=D:\data\

[Access filtering]
HostRestrictions=192.168.*\/10.0.0.?
HostRestrictionsAllow=1

[Logging]
LogEvents=1
LogFilePath=D:\logs\ssh.log
LogResolveIP=1

[Automatic updates]
UpdateCheckOnStartup=0
UpdateDontPrompt=1
UpdateShowMessages=0
UpdateLastMessageID=42

[Users]
UserCount=3

; a comment
[User0]
Name=Alice
Auth=1
Password=5BAA61E4C9B93F3F0682250B6CF8331B7EE68FD87F
Domain=
Shell=1
SFTP=1
Tunnel=0

[User1]
Name=bob
Auth=0
Password=00
Domain=CORP
Shell=0
SFTP=0
Tunnel=1

[User2]
Name=carol
Auth=2
Shell=1
SFTP=1
Tunnel=1

[Custom Section]
Foo=bar
`

func crlf(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "FreeSSHDService.ini")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAC1_LoadOriginalINI(t *testing.T) {
	for _, nl := range []string{"crlf", "lf"} {
		t.Run(nl, func(t *testing.T) {
			src := origINI
			if nl == "crlf" {
				src = crlf(src)
			}
			c, err := config.Load(writeTemp(t, src))
			if err != nil {
				t.Fatal(err)
			}
			if c.Telnet.ListenAddress != "127.0.0.1" || c.Telnet.ListenPort != 2323 || c.Telnet.MaxConnections != 5 ||
				c.Telnet.Banner != "hello telnet" || c.Telnet.Run != 1 || c.Telnet.NewConsole != 0 ||
				c.Telnet.CMD != `C:\Windows\system32\cmd.exe` {
				t.Errorf("telnet section wrong: %+v", c.Telnet)
			}
			if c.Telnet.Timeout != 0 {
				t.Errorf("missing TelnetTimeout should default 0, got %d", c.Telnet.Timeout)
			}
			s := c.SSH
			if s.ListenAddress != "10.1.2.3" || s.ListenPort != 2200 || s.MaxConnections != 7 || s.Timeout != 90 ||
				s.Banner != "quoted banner" || s.Run != 0 || s.Ciphers != 7 || s.MACs != 123 ||
				s.PasswordAuth != 2 || s.PublickeyAuth != 1 || s.PublickeyPath != `C:\keys` ||
				s.RSAKeyPath != `C:\rsa.key` || s.DSAKeyPath != `C:\dsa.key` {
				t.Errorf("ssh section wrong: %+v", s)
			}
			tn := c.Tunnel
			if tn.LocalTunnel != 1 || tn.LocalTunnelOnly != 1 || tn.RemoteTunnel != 1 || tn.RemoteTunnelOnly != 0 {
				t.Errorf("tunnel wrong: %+v", tn)
			}
			if c.SFTP.HomePath != `D:\data\` {
				t.Errorf("sftp home: %q", c.SFTP.HomePath)
			}
			if !reflect.DeepEqual(c.Access.HostRestrictions, []string{"192.168.*", "10.0.0.?"}) || c.Access.HostRestrictionsAllow != 1 {
				t.Errorf("access wrong: %+v", c.Access)
			}
			if c.Logging.LogEvents != 1 || c.Logging.LogFilePath != `D:\logs\ssh.log` || c.Logging.LogResolveIP != 1 {
				t.Errorf("logging wrong: %+v", c.Logging)
			}
			u := c.Update
			if u.UpdateCheckOnStartup != 0 || u.UpdateDontPrompt != 1 || u.UpdateShowMessages != 0 || u.UpdateLastMessageID != 42 {
				t.Errorf("updates wrong: %+v", u)
			}
			if len(c.Users) != 3 {
				t.Fatalf("want 3 users, got %d", len(c.Users))
			}
			a, b, cc := c.Users[0], c.Users[1], c.Users[2]
			if a.Name != "Alice" || a.Auth != config.AuthSHA1 || !a.Shell || !a.SFTP || a.Tunnel {
				t.Errorf("alice: %+v", a)
			}
			if a.Password != sha1Of("password") {
				t.Errorf("alice password bytes wrong: %x", a.Password)
			}
			if b.Name != "bob" || b.Auth != config.AuthNT || b.Domain != "CORP" || b.Shell || b.SFTP || !b.Tunnel {
				t.Errorf("bob: %+v", b)
			}
			if b.Password != [20]byte{} {
				t.Errorf("bob has invalid struct (len/checksum) so password must be zero, got %x", b.Password)
			}
			if cc.Auth != config.AuthPubkeyOnly || !cc.Shell || !cc.SFTP || !cc.Tunnel {
				t.Errorf("carol: %+v", cc)
			}
			if c.FindUser("ALICE") == nil || c.FindUser("alice").Name != "Alice" {
				t.Error("FindUser must be case-insensitive")
			}
			if c.FindUser("nobody") != nil {
				t.Error("FindUser(nobody) must be nil")
			}
		})
	}
}

func TestAC1_MissingKeysUseOriginalDefaults(t *testing.T) {
	p := writeTemp(t, "[SSH server]\r\nSSHListenPort=2222\r\n")
	c, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Dir(p) + string(os.PathSeparator)
	if c.BaseDir != base {
		t.Errorf("BaseDir = %q want %q", c.BaseDir, base)
	}
	chk := func(name string, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	chk("SSHListenPort", c.SSH.ListenPort, 2222)
	chk("SSHListenAddress", c.SSH.ListenAddress, "0.0.0.0")
	chk("SSHRun", c.SSH.Run, 1)
	chk("SSHCiphers", c.SSH.Ciphers, 0)
	chk("SSHMACs", c.SSH.MACs, 65535)
	chk("SSHPasswordAuth", c.SSH.PasswordAuth, 0)
	chk("SSHPublickeyAuth", c.SSH.PublickeyAuth, 0)
	chk("SSHPublickeyPath", c.SSH.PublickeyPath, base)
	chk("SSHNewConsole", c.SSH.NewConsole, 1)
	chk("SSHMaxConnections", c.SSH.MaxConnections, 0)
	chk("SSHTimeout", c.SSH.Timeout, 0)
	chk("TelnetListenAddress", c.Telnet.ListenAddress, "0.0.0.0")
	chk("TelnetListenPort", c.Telnet.ListenPort, 23)
	chk("TelnetRun", c.Telnet.Run, 0)
	chk("TelnetNewConsole", c.Telnet.NewConsole, 1)
	chk("SFTPHomePath", c.SFTP.HomePath, `$HOME\`)
	chk("LogEvents", c.Logging.LogEvents, 0)
	chk("LogResolveIP", c.Logging.LogResolveIP, 0)
	chk("LogFilePath", c.Logging.LogFilePath, base+"freesshd.log")
	chk("HostRestrictionsAllow", c.Access.HostRestrictionsAllow, 0)
	chk("tunnels", c.Tunnel, config.TunnelConfig{})
	chk("UpdateCheckOnStartup", c.Update.UpdateCheckOnStartup, 1)
	chk("UpdateDontPrompt", c.Update.UpdateDontPrompt, 0)
	chk("UpdateShowMessages", c.Update.UpdateShowMessages, 1)
	chk("UpdateLastMessageID", c.Update.UpdateLastMessageID, 0)
	chk("WebEnabled", c.Web.WebEnabled, 1)
	chk("WebListenAddress", c.Web.WebListenAddress, "127.0.0.1")
	chk("WebListenPort", c.Web.WebListenPort, 8022)
	chk("WebPasswordHash", c.Web.WebPasswordHash, "")
	chk("users", len(c.Users), 0)
}

func TestAC1_LoadMissingFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nope.ini")
	c, err := config.Load(p)
	if c == nil {
		t.Fatal("Load of missing file must still return defaults")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("want errors.Is(err, os.ErrNotExist), got %v", err)
	}
	if c.SSH.ListenPort != 22 {
		t.Errorf("defaults expected, SSH port=%d", c.SSH.ListenPort)
	}
}

func TestAC1_NumericParsing(t *testing.T) {
	// Win32 GetPrivateProfileInt semantics: leading digits; non-numeric -> 0;
	// negative -> 0 (design 3.1); missing -> default.
	src := "[SSH server]\r\nSSHListenPort=22abc\r\nSSHTimeout=abc\r\nSSHMaxConnections=-5\r\nSSHRun= 0 \r\n"
	c, err := config.Load(writeTemp(t, src))
	if err != nil {
		t.Fatal(err)
	}
	if c.SSH.ListenPort != 22 {
		t.Errorf("22abc -> %d", c.SSH.ListenPort)
	}
	if c.SSH.Timeout != 0 {
		t.Errorf("abc -> %d", c.SSH.Timeout)
	}
	if c.SSH.MaxConnections != 0 {
		t.Errorf("-5 -> %d", c.SSH.MaxConnections)
	}
	if c.SSH.Run != 0 {
		t.Errorf("' 0 ' -> %d (whitespace must be trimmed)", c.SSH.Run)
	}
}

func sha1Of(s string) [20]byte {
	// Same as auth.HashPassword; kept independent on purpose.
	return sha1Sum([]byte(s))
}

func TestAC1_RoundTripSemantics(t *testing.T) {
	p := writeTemp(t, crlf(origINI))
	c1, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out.ini")
	if err := c1.Save(out); err != nil {
		t.Fatal(err)
	}
	c2, err := config.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c1.Telnet, c2.Telnet) || !reflect.DeepEqual(c1.SSH, c2.SSH) ||
		!reflect.DeepEqual(c1.Tunnel, c2.Tunnel) || !reflect.DeepEqual(c1.SFTP, c2.SFTP) ||
		!reflect.DeepEqual(c1.Access, c2.Access) || !reflect.DeepEqual(c1.Logging, c2.Logging) ||
		!reflect.DeepEqual(c1.Update, c2.Update) || !reflect.DeepEqual(c1.Web, c2.Web) ||
		!reflect.DeepEqual(c1.Users, c2.Users) {
		t.Errorf("round trip changed semantics:\nbefore=%+v\nafter=%+v", c1, c2)
	}
	// Idempotent text: Save(Load(Save(x))) == Save(x)
	out2 := filepath.Join(t.TempDir(), "out2.ini")
	if err := c2.Save(out2); err != nil {
		t.Fatal(err)
	}
	b1, _ := os.ReadFile(out)
	b2, _ := os.ReadFile(out2)
	if !bytes.Equal(b1, b2) {
		t.Errorf("second save differs:\n--1--\n%s\n--2--\n%s", b1, b2)
	}
}

func TestAC1_WrittenFormat(t *testing.T) {
	c, err := config.Load(writeTemp(t, crlf(origINI)))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out.ini")
	if err := c.Save(out); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(out)
	txt := string(raw)

	// CRLF only, key=value without spaces.
	if strings.Contains(strings.ReplaceAll(txt, "\r\n", ""), "\n") {
		t.Error("output must use CRLF line endings only")
	}
	for _, want := range []string{
		"[Telnet server]\r\n", "[SSH server]\r\n", "[SSH tunneling]\r\n", "[SFTP]\r\n",
		"[Access filtering]\r\n", "[Logging]\r\n", "[Automatic updates]\r\n", "[Users]\r\n",
		"[User0]\r\n", "[User1]\r\n", "[User2]\r\n",
		"SSHListenPort=2200\r\n", "UserCount=3\r\n",
		"SSHBanner=quoted banner\r\n",
		// FR-2: HostRestrictions encoding, \r -> '\', \n -> '/'
		"HostRestrictions=192.168.*\\/10.0.0.?\r\n",
		// FR-2: Password = 20 byte uppercase hex + checksum byte
		"Password=5BAA61E4C9B93F3F0682250B6CF8331B7EE68FD87F\r\n",
		"Shell=1\r\n", "SFTP=1\r\n", "Tunnel=0\r\n",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("output missing %q\n---\n%s", want, txt)
		}
	}
	// Unknown key in a known section and unknown section are kept (FR-1).
	for _, want := range []string{"FutureKey=keep-me", "[Custom Section]", "Foo=bar"} {
		if !strings.Contains(txt, want) {
			t.Errorf("unknown content %q lost\n---\n%s", want, txt)
		}
	}
	// SSHCompression is read-only in the original (design 3.1): not written... and
	// an unknown-key preserving writer must not duplicate it either.
	if n := strings.Count(txt, "SSHCompression="); n > 1 {
		t.Errorf("SSHCompression written %d times", n)
	}
	// Section order from design 3.1.
	order := []string{"[Telnet server]", "[SSH server]", "[SSH tunneling]", "[SFTP]", "[Access filtering]",
		"[Logging]", "[Automatic updates]", "[Users]", "[User0]", "[User1]", "[User2]", "[Custom Section]"}
	last := -1
	for _, s := range order {
		i := strings.Index(txt, s)
		if i < 0 || i < last {
			t.Errorf("section %s out of order/missing (idx %d, prev %d)", s, i, last)
		}
		last = i
	}
	// Unknown section must come after known ones, and the unknown key is inside [SSH server].
	sshIdx := strings.Index(txt, "[SSH server]")
	tunIdx := strings.Index(txt, "[SSH tunneling]")
	fk := strings.Index(txt, "FutureKey=")
	if !(fk > sshIdx && fk < tunIdx) {
		t.Errorf("FutureKey must stay inside [SSH server]")
	}
}

func TestAC1_PasswordStructEncoding(t *testing.T) {
	// SHA1("password") = 5baa61e4c9b93f3f0682250b6cf8331b7ee68fd8 ; byte sum mod 256 = 0x7F
	h := sha1Of("password")
	got := config.EncodeStruct(h[:])
	if got != "5BAA61E4C9B93F3F0682250B6CF8331B7EE68FD87F" {
		t.Errorf("EncodeStruct = %s", got)
	}
	// SHA1("") = da39a3ee5e6b4b0d3255bfef95601890afd80709 ; checksum 0x2E
	e := sha1Of("")
	if got := config.EncodeStruct(e[:]); got != "DA39A3EE5E6B4B0D3255BFEF95601890AFD807092E" {
		t.Errorf("EncodeStruct(empty) = %s", got)
	}
	if got := config.EncodeStruct(make([]byte, 20)); got != strings.Repeat("00", 21) {
		t.Errorf("zero struct = %s", got)
	}
	b, ok := config.DecodeStruct("5BAA61E4C9B93F3F0682250B6CF8331B7EE68FD87F", 20)
	if !ok || !bytes.Equal(b, h[:]) {
		t.Errorf("DecodeStruct roundtrip failed: %x ok=%v", b, ok)
	}
	// lowercase hex is accepted by the Win32 reader as well
	if _, ok := config.DecodeStruct("5baa61e4c9b93f3f0682250b6cf8331b7ee68fd87f", 20); !ok {
		t.Error("lowercase hex should decode")
	}
	for name, bad := range map[string]string{
		"bad checksum": "5BAA61E4C9B93F3F0682250B6CF8331B7EE68FD800",
		"too short":    "5BAA61E4",
		"too long":     "5BAA61E4C9B93F3F0682250B6CF8331B7EE68FD87F00",
		"not hex":      "ZZAA61E4C9B93F3F0682250B6CF8331B7EE68FD87F",
		"empty":        "",
	} {
		if _, ok := config.DecodeStruct(bad, 20); ok {
			t.Errorf("%s: must be rejected", name)
		}
	}
}

func TestAC1_HostRestrictionsEncodingRoundTrip(t *testing.T) {
	c := config.Defaults(t.TempDir() + string(os.PathSeparator))
	c.Access.HostRestrictions = []string{"1.2.3.*", "4.5.6.7", "*.example.com"}
	p := filepath.Join(t.TempDir(), "x.ini")
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), "HostRestrictions=1.2.3.*\\/4.5.6.7\\/*.example.com\r\n") {
		t.Errorf("encoding wrong:\n%s", raw)
	}
	c2, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c2.Access.HostRestrictions, c.Access.HostRestrictions) {
		t.Errorf("got %q", c2.Access.HostRestrictions)
	}
	// Empty lines are dropped on read.
	p2 := writeTemp(t, "[Access filtering]\r\nHostRestrictions=a\\/\\/b\\/\r\n")
	c3, _ := config.Load(p2)
	if !reflect.DeepEqual(c3.Access.HostRestrictions, []string{"a", "b"}) {
		t.Errorf("empty lines must be dropped: %q", c3.Access.HostRestrictions)
	}
}

func TestAC1_WebAdminSection(t *testing.T) {
	// FR-4: [Web admin] read + written, others ignore it.
	src := "[Web admin]\r\nWebEnabled=0\r\nWebListenAddress=127.0.0.2\r\nWebListenPort=9000\r\nWebPasswordHash=$2a$10$abc\r\n"
	c, err := config.Load(writeTemp(t, src))
	if err != nil {
		t.Fatal(err)
	}
	if c.Web.WebEnabled != 0 || c.Web.WebListenAddress != "127.0.0.2" || c.Web.WebListenPort != 9000 || c.Web.WebPasswordHash != "$2a$10$abc" {
		t.Errorf("web: %+v", c.Web)
	}
	out := filepath.Join(t.TempDir(), "o.ini")
	if err := c.Save(out); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(out)
	for _, want := range []string{"[Web admin]\r\n", "WebEnabled=0\r\n", "WebListenAddress=127.0.0.2\r\n", "WebListenPort=9000\r\n", "WebPasswordHash=$2a$10$abc\r\n"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("missing %q in\n%s", want, raw)
		}
	}
}

func TestAC1_SaveIsAtomicNoLeftovers(t *testing.T) {
	dir := t.TempDir()
	c := config.Defaults(dir + string(os.PathSeparator))
	p := filepath.Join(dir, "a.ini")
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		t.Errorf("leftover files after Save: %v", names)
	}
}

func TestAC1_CloneIsDeep(t *testing.T) {
	c, _ := config.Load(writeTemp(t, crlf(origINI)))
	d := c.Clone()
	d.Users[0].Name = "changed"
	d.Access.HostRestrictions[0] = "changed"
	if c.Users[0].Name != "Alice" || c.Access.HostRestrictions[0] != "192.168.*" {
		t.Error("Clone must deep copy Users and HostRestrictions")
	}
}

func TestAC1_UserPasswordHelpers(t *testing.T) {
	u := config.User{Name: "x", Auth: config.AuthSHA1}
	if u.IsPasswordSet() {
		t.Error("zero password on SHA1 user = not set")
	}
	u.SetPassword("pw")
	if !u.IsPasswordSet() {
		t.Error("should be set")
	}
	if u.Password != sha1Of("pw") {
		t.Error("SetPassword must store SHA1")
	}
	n := config.User{Name: "n", Auth: config.AuthNT}
	n.SetPassword("pw")
	if n.Password != [20]byte{} {
		t.Error("SetPassword must not touch non-SHA1 users")
	}
	if !n.IsPasswordSet() {
		t.Error("IsPasswordSet true for non-SHA1 (original semantics)")
	}
}

func TestAC1_ValidateRules(t *testing.T) {
	mk := func() *config.Config { return config.Defaults(t.TempDir() + string(os.PathSeparator)) }
	if err := mk().Validate(); err != nil {
		t.Fatalf("defaults must validate: %v", err)
	}
	cases := map[string]func(c *config.Config){
		"ssh port -1":        func(c *config.Config) { c.SSH.ListenPort = -1 },
		"ssh port 70000":     func(c *config.Config) { c.SSH.ListenPort = 70000 },
		"ssh port 65536":     func(c *config.Config) { c.SSH.ListenPort = 65536 },
		"telnet port -1":     func(c *config.Config) { c.Telnet.ListenPort = -1 },
		"web port 70000":     func(c *config.Config) { c.Web.WebListenPort = 70000 },
		"negative timeout":   func(c *config.Config) { c.SSH.Timeout = -1 },
		"negative maxconn":   func(c *config.Config) { c.SSH.MaxConnections = -1 },
		"pwauth 3":           func(c *config.Config) { c.SSH.PasswordAuth = 3 },
		"pkauth -1":          func(c *config.Config) { c.SSH.PublickeyAuth = -1 },
		"ciphers 9":          func(c *config.Config) { c.SSH.Ciphers = 9 },
		"hr allow 2":         func(c *config.Config) { c.Access.HostRestrictionsAllow = 2 },
		"localtunnel 2":      func(c *config.Config) { c.Tunnel.LocalTunnel = 2 },
		"logevents 5":        func(c *config.Config) { c.Logging.LogEvents = 5 },
		"bad listen addr":    func(c *config.Config) { c.SSH.ListenAddress = "not-an-ip" },
		"empty user name":    func(c *config.Config) { c.Users = []config.User{{Name: ""}} },
		"user name with \\":  func(c *config.Config) { c.Users = []config.User{{Name: `a\b`}} },
		"user name with *":   func(c *config.Config) { c.Users = []config.User{{Name: `a*b`}} },
		"duplicate user ci":  func(c *config.Config) { c.Users = []config.User{{Name: "Bob"}, {Name: "bob"}} },
		"user auth 3":        func(c *config.Config) { c.Users = []config.User{{Name: "x", Auth: 3}} },
		"webenabled 2":       func(c *config.Config) { c.Web.WebEnabled = 2 },
		"resolveip 2":        func(c *config.Config) { c.Logging.LogResolveIP = 2 },
		"remotetunnelonly 7": func(c *config.Config) { c.Tunnel.RemoteTunnelOnly = 7 },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			c := mk()
			mut(c)
			err := c.Validate()
			if err == nil {
				t.Fatal("expected validation error")
			}
			var ve *config.ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("want *config.ValidationError, got %T %v", err, err)
			}
			if ve.Field == "" || ve.Msg == "" {
				t.Errorf("Field/Msg should be filled: %+v", ve)
			}
		})
	}
	// valid edge values
	c := mk()
	c.SSH.ListenPort = 0 // design-changes C-1: 0 = let the OS choose
	c.Telnet.ListenPort = 65535
	c.Web.WebListenPort = 0
	c.SSH.PasswordAuth = 2
	c.SSH.Ciphers = 8
	if err := c.Validate(); err != nil {
		t.Errorf("edge values should be valid: %v", err)
	}
}

func TestAC1_StoreUpdateSemantics(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "s.ini")
	c := config.Defaults(dir + string(os.PathSeparator))
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	s := config.NewStore(p, c)
	if s.Path() != p {
		t.Errorf("Path() = %q", s.Path())
	}
	before, _ := os.ReadFile(p)
	old := s.Get()

	var gotOld, gotNew *config.Config
	s.OnChange(func(o, n *config.Config) { gotOld, gotNew = o, n })

	// failing validation: no swap, no write, no notification.
	err := s.Update(func(c *config.Config) error { c.SSH.ListenPort = 70000; return nil })
	if err == nil {
		t.Fatal("expected validation error")
	}
	after, _ := os.ReadFile(p)
	if !bytes.Equal(before, after) {
		t.Error("INI changed despite validation failure")
	}
	if s.Get() != old || s.Get().SSH.ListenPort != 22 {
		t.Error("snapshot swapped despite validation failure")
	}
	if gotNew != nil {
		t.Error("listener called despite failure")
	}
	// fn returning error: same.
	boom := errors.New("boom")
	if err := s.Update(func(c *config.Config) error { c.SSH.Timeout = 5; return boom }); !errors.Is(err, boom) {
		t.Errorf("want boom, got %v", err)
	}
	if s.Get().SSH.Timeout != 0 {
		t.Error("fn error must not swap")
	}
	// success
	if err := s.Update(func(c *config.Config) error { c.SSH.Timeout = 77; return nil }); err != nil {
		t.Fatal(err)
	}
	if s.Get().SSH.Timeout != 77 || old.SSH.Timeout != 0 {
		t.Error("new snapshot must have new value; old snapshot must be untouched (immutability)")
	}
	if gotOld != old || gotNew != s.Get() {
		t.Error("OnChange must receive old and new snapshots")
	}
	chk, _ := config.Load(p)
	if chk.SSH.Timeout != 77 {
		t.Errorf("INI not written: %d", chk.SSH.Timeout)
	}
}
