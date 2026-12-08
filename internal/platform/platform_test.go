package platform

import (
	"io"
	"runtime"
	"strings"
	"testing"
)

func TestBuildCommandLine(t *testing.T) {
	cases := []struct{ cmd, exec, want string }{
		{`C:\Windows\system32\cmd.exe`, "", `C:\Windows\system32\cmd.exe`},
		{`C:\Windows\system32\CMD.EXE`, "dir", `C:\Windows\system32\CMD.EXE /C dir`},
		{`cmd`, "echo hi", `cmd /C echo hi`},
		{`C:\x\pwsh.exe`, "Get-Date", `C:\x\pwsh.exe -Command Get-Date`},
		{`powershell.exe`, "ls", `powershell.exe -Command ls`},
		{`/bin/sh`, "echo it's", `/bin/sh -c 'echo it'\''s'`},
	}
	for _, c := range cases {
		if got := BuildCommandLine(c.cmd, c.exec); got != c.want {
			t.Errorf("BuildCommandLine(%q,%q)=%q want %q", c.cmd, c.exec, got, c.want)
		}
	}
}

func TestFake(t *testing.T) {
	f := &Fake{Users: map[string]string{`CORP\bob`: "pw", "local": "x"}, Profiles: map[string]string{"bob": "/home/bob"}}
	if _, err := f.LogonUser("BOB", "corp", "pw"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.LogonUser("bob", "CORP", "bad"); err == nil {
		t.Fatal("bad password accepted")
	}
	if _, err := f.LogonUser("local", "", "x"); err != nil {
		t.Fatal(err)
	}
	if p, err := f.ProfileDir("Bob"); err != nil || p != "/home/bob" {
		t.Fatal(p, err)
	}
	if _, err := f.ProfileDir("nobody"); err == nil {
		t.Fatal("unknown profile")
	}
	f.EventLog("e")
	if len(f.EventsCopy()) != 1 {
		t.Fatal("events")
	}
}

func TestSpawnPipe(t *testing.T) {
	cmdline := BuildCommandLine("/bin/sh", "echo hi")
	if runtime.GOOS == "windows" {
		cmdline = BuildCommandLine("cmd.exe", "echo hi")
	}
	p, err := New().Spawn(ProcessSpec{CommandLine: cmdline})
	if err != nil {
		t.Fatal(err)
	}
	p.Stdin().Close()
	out, _ := io.ReadAll(p.Stdout())
	code, err := p.Wait()
	if err != nil || code != 0 {
		t.Fatalf("wait: %d %v", code, err)
	}
	if strings.TrimSpace(string(out)) != "hi" {
		t.Fatalf("out=%q", out)
	}
}
