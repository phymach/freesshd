package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleINI = "[Telnet server]\r\n" +
	"TelnetListenAddress=0.0.0.0\r\n" +
	"TelnetListenPort=23\r\n" +
	"TelnetMaxConnections=0\r\n" +
	"TelnetTimeout=0\r\n" +
	"TelnetBanner=\r\n" +
	"TelnetCMD=C:\\WINDOWS\\system32\\cmd.exe\r\n" +
	"TelnetRun=0\r\n" +
	"TelnetNewConsole=1\r\n" +
	"\r\n" +
	"[SSH server]\r\n" +
	"SSHListenAddress=0.0.0.0\r\n" +
	"SSHListenPort=2222\r\n" +
	"SSHMaxConnections=5\r\n" +
	"SSHTimeout=300\r\n" +
	"SSHBanner=Welcome\r\n" +
	"SSHCMD=C:\\WINDOWS\\system32\\cmd.exe\r\n" +
	"SSHRun=1\r\n" +
	"SSHNewConsole=1\r\n" +
	"SSHCiphers=3\r\n" +
	"SSHMACs=65535\r\n" +
	"SSHPasswordAuth=0\r\n" +
	"SSHPublickeyAuth=2\r\n" +
	"SSHPublickeyPath=C:\\Program Files\\freeSSHd\\\r\n" +
	"RSAKeyPath=C:\\Program Files\\freeSSHd\\RSAKey.cfg\r\n" +
	"DSAKeyPath=C:\\Program Files\\freeSSHd\\DSAKey.cfg\r\n" +
	"SSHCompression=9\r\n" +
	"MyCustomKey=keep me\r\n" +
	"\r\n" +
	"[SSH tunneling]\r\n" +
	"SSHLocalTunnel=1\r\n" +
	"SSHLocalTunnelOnly=1\r\n" +
	"SSHRemoteTunnel=0\r\n" +
	"SSHRemoteTunnelOnly=0\r\n" +
	"\r\n" +
	"[SFTP]\r\n" +
	"SFTPHomePath=$HOME\\\r\n" +
	"\r\n" +
	"[Access filtering]\r\n" +
	"HostRestrictions=192.168.1.*\\/10.0.0.?\\/\r\n" +
	"HostRestrictionsAllow=1\r\n" +
	"\r\n" +
	"[Logging]\r\n" +
	"LogEvents=1\r\n" +
	"LogFilePath=C:\\Program Files\\freeSSHd\\freesshd.log\r\n" +
	"LogResolveIP=0\r\n" +
	"\r\n" +
	"[Automatic updates]\r\n" +
	"UpdateCheckOnStartup=0\r\n" +
	"UpdateDontPrompt=0\r\n" +
	"UpdateShowMessages=1\r\n" +
	"UpdateLastMessageID=0\r\n" +
	"\r\n" +
	"[Users]\r\n" +
	"UserCount=2\r\n" +
	"\r\n" +
	"[User0]\r\n" +
	"Name=alice\r\n" +
	"Auth=1\r\n" +
	"Password=A94A8FE5CCB19BA61C4C0873D391E987982FBBD331\r\n" +
	"Domain=\r\n" +
	"Shell=1\r\n" +
	"SFTP=1\r\n" +
	"Tunnel=0\r\n" +
	"Extra=x\r\n" +
	"\r\n" +
	"[User1]\r\n" +
	"Name=bob\r\n" +
	"Auth=0\r\n" +
	"Password=0000000000000000000000000000000000000000000\r\n" +
	"Domain=CORP\r\n" +
	"Shell=0\r\n" +
	"SFTP=1\r\n" +
	"Tunnel=1\r\n" +
	"\r\n" +
	"[User2]\r\n" +
	"Name=stale\r\n" +
	"\r\n" +
	"[Custom section]\r\n" +
	"foo=bar\r\n"

func TestParseSample(t *testing.T) {
	c := parse([]byte(sampleINI), "C:\\base\\")
	if c.SSH.ListenPort != 2222 || c.SSH.MaxConnections != 5 || c.SSH.Timeout != 300 {
		t.Fatalf("ssh ints: %+v", c.SSH)
	}
	if c.SSH.Ciphers != 3 || c.SSH.PublickeyAuth != 2 || c.SSH.Banner != "Welcome" {
		t.Fatalf("ssh: %+v", c.SSH)
	}
	if got := c.Access.HostRestrictions; len(got) != 2 || got[0] != "192.168.1.*" || got[1] != "10.0.0.?" {
		t.Fatalf("host restrictions: %q", got)
	}
	if len(c.Users) != 2 {
		t.Fatalf("users: %d", len(c.Users))
	}
	a := c.FindUser("ALICE")
	if a == nil || a.Auth != AuthSHA1 || !a.Shell || !a.SFTP || a.Tunnel {
		t.Fatalf("alice: %+v", a)
	}
	var want User
	want.Auth = AuthSHA1
	want.SetPassword("test")
	if a.Password != want.Password {
		t.Fatalf("password mismatch")
	}
	b := c.FindUser("bob")
	if b == nil || b.Domain != "CORP" || b.Password != [20]byte{} {
		t.Fatalf("bob: %+v", b)
	}
	if c.Web.WebEnabled != 1 || c.Web.WebListenAddress != "127.0.0.1" || c.Web.WebListenPort != 8022 {
		t.Fatalf("web defaults: %+v", c.Web)
	}
}

func TestRoundTrip(t *testing.T) {
	c := parse([]byte(sampleINI), "C:\\base\\")
	out := string(c.Bytes())
	for _, s := range []string{
		"Password=A94A8FE5CCB19BA61C4C0873D391E987982FBBD331\r\n",
		"HostRestrictions=192.168.1.*\\/10.0.0.?\r\n",
		"MyCustomKey=keep me\r\n",
		"Extra=x\r\n",
		"[Custom section]\r\nfoo=bar\r\n",
		"[Web admin]\r\nWebEnabled=1\r\n",
		"UserCount=2\r\n",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("output missing %q\n%s", s, out)
		}
	}
	if strings.Contains(out, "SSHCompression") {
		t.Error("SSHCompression must not be written")
	}
	if strings.Contains(out, "[User2]") || strings.Contains(out, "stale") {
		t.Error("stale User2 must be dropped")
	}
	// Order of sections.
	order := []string{"[Telnet server]", "[SSH server]", "[SSH tunneling]", "[SFTP]", "[Access filtering]",
		"[Logging]", "[Automatic updates]", "[Web admin]", "[Users]", "[User0]", "[User1]", "[Custom section]"}
	pos := -1
	for _, s := range order {
		p := strings.Index(out, s)
		if p <= pos {
			t.Fatalf("section %s out of order", s)
		}
		pos = p
	}
	// Semantic equality after a second round trip.
	c2 := parse([]byte(out), "C:\\base\\")
	if string(c2.Bytes()) != out {
		t.Error("second round trip changed output")
	}
}

func TestProfileInt(t *testing.T) {
	cases := map[string]int{"12": 12, " 7 ": 7, "12abc": 12, "abc": 0, "": 0, "-5": 0, "0": 0}
	for in, want := range cases {
		if got := parseProfileInt(in); got != want {
			t.Errorf("parseProfileInt(%q)=%d want %d", in, got, want)
		}
	}
	f := parseINI([]byte("[A]\nk1=\"quoted\"\nK2 = 'x' \n;c=1\n"))
	if v := f.getString("a", "K1", ""); v != "quoted" {
		t.Errorf("quoted: %q", v)
	}
	if v := f.getString("A", "k2", ""); v != "x" {
		t.Errorf("k2: %q", v)
	}
	if v := f.getInt("A", "missing", 42); v != 42 {
		t.Errorf("default: %d", v)
	}
	if _, ok := f.get("A", ";c"); ok {
		t.Error("comment parsed as key")
	}
}

func TestStruct(t *testing.T) {
	b := []byte{0x01, 0xFF, 0x10}
	s := EncodeStruct(b)
	if s != "01FF1010" {
		t.Fatalf("EncodeStruct=%s", s)
	}
	got, ok := DecodeStruct(s, 3)
	if !ok || string(got) != string(b) {
		t.Fatal("DecodeStruct failed")
	}
	for _, bad := range []string{"01FF1011", "01FF10", "ZZFF1010"} {
		if _, ok := DecodeStruct(bad, 3); ok {
			t.Errorf("DecodeStruct(%q) should fail", bad)
		}
	}
	// lower case hex is accepted
	if _, ok := DecodeStruct("01ff1010", 3); !ok {
		t.Error("lower-case hex rejected")
	}
}

func TestHostRestrictionsEncoding(t *testing.T) {
	lines := []string{"1.2.3.*", "10.*"}
	enc := encodeHostRestrictions(lines)
	if enc != "1.2.3.*\\/10.*" {
		t.Fatalf("enc=%q", enc)
	}
	dec := decodeHostRestrictions(enc)
	if len(dec) != 2 || dec[0] != lines[0] || dec[1] != lines[1] {
		t.Fatalf("dec=%q", dec)
	}
	if d := decodeHostRestrictions(""); len(d) != 0 {
		t.Fatalf("empty: %q", d)
	}
}

func TestLoadMissing(t *testing.T) {
	dir := t.TempDir()
	c, err := Load(filepath.Join(dir, "none.ini"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err=%v", err)
	}
	if c == nil || c.SSH.ListenPort != 22 || c.SSH.Run != 1 || c.Telnet.Run != 0 {
		t.Fatalf("defaults: %+v", c)
	}
	if !strings.HasPrefix(c.Logging.LogFilePath, dir) || !strings.HasSuffix(c.Logging.LogFilePath, "freesshd.log") {
		t.Fatalf("log path %q", c.Logging.LogFilePath)
	}
}

func TestValidate(t *testing.T) {
	c := Defaults(t.TempDir())
	if err := c.Validate(); err != nil {
		t.Fatalf("defaults invalid: %v", err)
	}
	zero := c.Clone()
	zero.SSH.ListenPort, zero.Telnet.ListenPort, zero.Web.WebListenPort = 0, 0, 0
	if err := zero.Validate(); err != nil {
		t.Fatalf("port 0 must be valid (C-1): %v", err)
	}
	bad := []func(c *Config){
		func(c *Config) { c.SSH.ListenPort = -1 },
		func(c *Config) { c.Telnet.ListenPort = 70000 },
		func(c *Config) { c.SSH.ListenAddress = "bogus" },
		func(c *Config) { c.SSH.PasswordAuth = 3 },
		func(c *Config) { c.SSH.Ciphers = 9 },
		func(c *Config) { c.SSH.Timeout = -1 },
		func(c *Config) { c.Logging.LogEvents = 2 },
		func(c *Config) { c.Users = []User{{Name: ""}} },
		func(c *Config) { c.Users = []User{{Name: "a/b"}} },
		func(c *Config) { c.Users = []User{{Name: "x"}, {Name: "X"}} },
		func(c *Config) { c.Users = []User{{Name: "x", Auth: 3}} },
	}
	for i, f := range bad {
		cc := c.Clone()
		f(cc)
		err := cc.Validate()
		if err == nil || !IsValidationError(err) {
			t.Errorf("case %d: expected validation error, got %v", i, err)
		}
	}
}

func TestStoreUpdate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "FreeSSHDService.ini")
	c, _ := Load(path)
	s := NewStore(path, c)
	var notified bool
	s.OnChange(func(old, n *Config) { notified = old.SSH.Timeout == 0 && n.SSH.Timeout == 30 })
	if err := s.Update(func(c *Config) error { c.SSH.Timeout = 30; return nil }); err != nil {
		t.Fatal(err)
	}
	if !notified || s.Get().SSH.Timeout != 30 {
		t.Fatal("update not applied")
	}
	before, _ := os.ReadFile(path)
	err := s.Update(func(c *Config) error { c.SSH.ListenPort = 70000; return nil })
	if !IsValidationError(err) {
		t.Fatalf("err=%v", err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) || s.Get().SSH.ListenPort != 22 {
		t.Fatal("failed update changed state")
	}
	l, err := Load(path)
	if err != nil || l.SSH.Timeout != 30 {
		t.Fatalf("reload: %v %+v", err, l.SSH)
	}
}

func TestCloneIndependent(t *testing.T) {
	c := parse([]byte(sampleINI), "C:\\base\\")
	n := c.Clone()
	n.Users[0].Name = "changed"
	n.Access.HostRestrictions[0] = "x"
	if c.Users[0].Name != "alice" || c.Access.HostRestrictions[0] != "192.168.1.*" {
		t.Fatal("clone shares data")
	}
}

func TestUserPassword(t *testing.T) {
	u := User{Auth: AuthSHA1}
	if u.IsPasswordSet() {
		t.Error("empty password reported set")
	}
	u.SetPassword("x")
	if !u.IsPasswordSet() {
		t.Error("password not set")
	}
	nt := User{Auth: AuthNT}
	nt.SetPassword("x")
	if nt.Password != [20]byte{} || !nt.IsPasswordSet() {
		t.Error("NT user password semantics")
	}
}
