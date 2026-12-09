// Command freesshd is the Go port of freeSSHd: an SSH/SFTP/Telnet server
// configured through FreeSSHDService.ini, with a local web administration
// interface and a command line for the most common tasks.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/term"

	"github.com/phymach/freesshd/internal/app"
	"github.com/phymach/freesshd/internal/config"
	"github.com/phymach/freesshd/internal/hostkey"
	"github.com/phymach/freesshd/internal/service"
)

const usage = `usage: freesshd [-config PATH] <command> [arguments]

commands:
  run                                   run in the foreground (Ctrl+C stops, SIGHUP reloads)
  service install [-auto]|uninstall|start|stop
  keygen [-type rsa|ed25519|ecdsa] [-bits N] [-slot rsa|dsa]
  user list
  user add NAME [-auth sha1|nt|pubkey] [-domain D] [-shell] [-sftp] [-tunnel]
  user del NAME
  user passwd NAME
  web passwd                            set the web administration password
  config check                          validate the configuration and host keys

Without a command freesshd runs as a Windows service when started by the
service manager, otherwise like "run". -config defaults to
FreeSSHDService.ini next to the executable.
`

// errUsage marks command line mistakes (exit code 2).
var errUsage = errors.New("invalid command line")

// stdin is where passwords are read from (a variable so that tests can feed
// a file instead of the terminal).
var stdin = os.Stdin

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run executes the command line args and returns the process exit code:
// 0 on success, 2 for command line mistakes (usage is printed), 1 otherwise.
func run(args []string, stdout, stderr io.Writer) int {
	if err := dispatch(args, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, "freesshd:", err)
		if errors.Is(err, errUsage) {
			fmt.Fprint(stderr, usage)
			return 2
		}
		return 1
	}
	return 0
}

func usageErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", errUsage, fmt.Sprintf(format, a...))
}

func defaultConfigPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "FreeSSHDService.ini"
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return filepath.Join(filepath.Dir(exe), "FreeSSHDService.ini")
}

// dispatch parses the global flags and runs the selected command.
func dispatch(args []string, stdout, stderr io.Writer) error {
	// Compatibility with the original "-KeyGen" / "/KeyGen" switch.
	var rest []string
	keygenCompat := false
	for _, a := range args {
		if strings.EqualFold(a, "-KeyGen") || strings.EqualFold(a, "/KeyGen") {
			keygenCompat = true
			continue
		}
		rest = append(rest, a)
	}

	fs := flag.NewFlagSet("freesshd", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgPath := fs.String("config", "", "path of FreeSSHDService.ini")
	if err := fs.Parse(rest); err != nil {
		return usageErr("%v", err)
	}
	path := *cfgPath
	if path == "" {
		path = defaultConfigPath()
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	cmd := fs.Args()

	if keygenCompat {
		if len(cmd) != 0 {
			return usageErr("-KeyGen takes no command")
		}
		if err := keygen(path, "rsa", 3072, "rsa", stdout); err != nil {
			return err
		}
		return keygen(path, "ed25519", 0, "dsa", stdout)
	}

	if len(cmd) == 0 {
		isSvc, err := service.IsService()
		if err == nil && isSvc {
			return service.Run(path)
		}
		return runForeground(path, stdout, stderr)
	}

	switch cmd[0] {
	case "run":
		if len(cmd) != 1 {
			return usageErr("run takes no arguments")
		}
		return runForeground(path, stdout, stderr)
	case "service":
		return serviceCmd(path, cmd[1:], stdout)
	case "keygen":
		return keygenCmd(path, cmd[1:], stdout)
	case "user":
		return userCmd(path, cmd[1:], stdout)
	case "web":
		if len(cmd) != 2 || cmd[1] != "passwd" {
			return usageErr("expected: web passwd")
		}
		return webPasswd(path, stdout)
	case "config":
		if len(cmd) != 2 || cmd[1] != "check" {
			return usageErr("expected: config check")
		}
		return configCheck(path, stdout)
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return nil
	}
	return usageErr("unknown command %q", cmd[0])
}

// ---- run ----

func runForeground(path string, stdout, stderr io.Writer) error {
	a, err := app.New(path)
	if err != nil {
		return err
	}
	if err := a.Start(); err != nil {
		fmt.Fprintln(stderr, "freesshd: warning:", err)
	}
	if !a.SSH.Running() && !a.Telnet.Running() && a.Web.Addr() == nil {
		a.Stop()
		return errors.New("no server is running (check SSHRun, TelnetRun, WebEnabled and the log file)")
	}
	if ad := a.SSH.Addr(); ad != nil {
		fmt.Fprintln(stdout, "SSH server listening on", ad)
	}
	if ad := a.Telnet.Addr(); ad != nil {
		fmt.Fprintln(stdout, "Telnet server listening on", ad)
	}
	if ad := a.Web.Addr(); ad != nil {
		fmt.Fprintf(stdout, "Web administration on http://%s/\n", ad)
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	for s := range sig {
		if s == syscall.SIGHUP {
			if err := a.Reload(); err != nil {
				fmt.Fprintln(stderr, "freesshd: reload failed:", err)
				a.Log.Write("Could not reload configuration: " + err.Error())
			} else {
				fmt.Fprintln(stdout, "configuration reloaded")
			}
			continue
		}
		break
	}
	signal.Stop(sig)
	a.Stop()
	return nil
}

// ---- service ----

func serviceCmd(path string, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return usageErr("expected: service install|uninstall|start|stop")
	}
	switch args[0] {
	case "install":
		fs := flag.NewFlagSet("service install", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		auto := fs.Bool("auto", false, "start automatically")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
			return usageErr("expected: service install [-auto]")
		}
		if err := service.Install(path, *auto); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "service", service.Name, "installed")
	case "uninstall":
		if err := service.Uninstall(); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "service", service.Name, "removed")
	case "start":
		if err := service.Start(); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "service", service.Name, "started")
	case "stop":
		if err := service.Stop(); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "service", service.Name, "stopped")
	default:
		return usageErr("unknown service command %q", args[0])
	}
	return nil
}

// ---- config store helpers ----

// openStore loads the INI (creating it with defaults when missing) without
// starting anything. CLI changes always go through Store.Update.
func openStore(path string) (*config.Store, error) {
	c, err := app.LoadConfig(path)
	if err != nil {
		return nil, err
	}
	return config.NewStore(path, c), nil
}

// ---- keygen ----

func keygenCmd(path string, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	kind := fs.String("type", "rsa", "rsa, ed25519 or ecdsa")
	bits := fs.Int("bits", 0, "key size (0 = default)")
	slot := fs.String("slot", "rsa", "rsa (RSAKeyPath) or dsa (DSAKeyPath)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return usageErr("expected: keygen [-type rsa|ed25519|ecdsa] [-bits N] [-slot rsa|dsa]")
	}
	switch *kind {
	case "rsa", "ed25519", "ecdsa":
	default:
		return usageErr("unknown key type %q", *kind)
	}
	if *slot != "rsa" && *slot != "dsa" {
		return usageErr("unknown slot %q", *slot)
	}
	return keygen(path, *kind, *bits, *slot, stdout)
}

func keygen(path, kind string, bits int, slot string, stdout io.Writer) error {
	st, err := openStore(path)
	if err != nil {
		return err
	}
	file := "RSAKey.cfg"
	if slot == "dsa" {
		file = "DSAKey.cfg"
	}
	keyPath := st.Get().BaseDir + file
	pem, err := hostkey.Generate(kind, bits)
	if err != nil {
		return err
	}
	if err := hostkey.WriteFile(keyPath, pem); err != nil {
		return err
	}
	err = st.Update(func(c *config.Config) error {
		if slot == "dsa" {
			c.SSH.DSAKeyPath = keyPath
		} else {
			c.SSH.RSAKeyPath = keyPath
		}
		return nil
	})
	if err != nil {
		return err
	}
	info, err := hostkey.Describe(keyPath)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s key (%d bits) written to %s\n%s\n", info.Type, info.Bits, keyPath, info.SHA256)
	return nil
}

// ---- users ----

func authName(a config.AuthType) string {
	switch a {
	case config.AuthNT:
		return "nt"
	case config.AuthSHA1:
		return "sha1"
	case config.AuthPubkeyOnly:
		return "pubkey"
	}
	return fmt.Sprint(int(a))
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func userCmd(path string, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return usageErr("expected: user list|add|del|passwd")
	}
	sub, args := args[0], args[1:]
	if sub == "list" {
		if len(args) != 0 {
			return usageErr("user list takes no arguments")
		}
		st, err := openStore(path)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tAUTH\tDOMAIN\tSHELL\tSFTP\tTUNNEL\tPASSWORD SET")
		for _, u := range st.Get().Users {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", u.Name, authName(u.Auth), u.Domain,
				yesNo(u.Shell), yesNo(u.SFTP), yesNo(u.Tunnel), yesNo(u.IsPasswordSet()))
		}
		return tw.Flush()
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usageErr("user %s needs a user name", sub)
	}
	name, args := args[0], args[1:]
	switch sub {
	case "add":
		fs := flag.NewFlagSet("user add", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		authF := fs.String("auth", "sha1", "sha1, nt or pubkey")
		domain := fs.String("domain", "", "NT domain")
		shell := fs.Bool("shell", false, "allow shell")
		sftp := fs.Bool("sftp", false, "allow SFTP/SCP")
		tunnel := fs.Bool("tunnel", false, "allow tunneling")
		if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
			return usageErr("expected: user add NAME [-auth sha1|nt|pubkey] [-domain D] [-shell] [-sftp] [-tunnel]")
		}
		var at config.AuthType
		switch *authF {
		case "sha1":
			at = config.AuthSHA1
		case "nt":
			at = config.AuthNT
		case "pubkey":
			at = config.AuthPubkeyOnly
		default:
			return usageErr("unknown -auth %q", *authF)
		}
		st, err := openStore(path)
		if err != nil {
			return err
		}
		err = st.Update(func(c *config.Config) error {
			if c.FindUser(name) != nil {
				return fmt.Errorf("user %q already exists", name)
			}
			c.Users = append(c.Users, config.User{Name: name, Auth: at, Domain: *domain,
				Shell: *shell, SFTP: *sftp, Tunnel: *tunnel})
			return nil
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "user %s added\n", name)
		if at == config.AuthSHA1 {
			fmt.Fprintf(stdout, "set the password with: freesshd user passwd %s\n", name)
		}
		return nil
	case "del":
		if len(args) != 0 {
			return usageErr("expected: user del NAME")
		}
		st, err := openStore(path)
		if err != nil {
			return err
		}
		err = st.Update(func(c *config.Config) error {
			for i := range c.Users {
				if strings.EqualFold(c.Users[i].Name, name) {
					c.Users = append(c.Users[:i], c.Users[i+1:]...)
					return nil
				}
			}
			return fmt.Errorf("user %q not found", name)
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "user %s removed\n", name)
		return nil
	case "passwd":
		if len(args) != 0 {
			return usageErr("expected: user passwd NAME")
		}
		st, err := openStore(path)
		if err != nil {
			return err
		}
		u := st.Get().FindUser(name)
		if u == nil {
			return fmt.Errorf("user %q not found", name)
		}
		if u.Auth != config.AuthSHA1 {
			return fmt.Errorf("user %q does not use SHA1 password authentication (auth=%s)", name, authName(u.Auth))
		}
		pw, err := readNewPassword(stdout)
		if err != nil {
			return err
		}
		err = st.Update(func(c *config.Config) error {
			u := c.FindUser(name)
			if u == nil {
				return fmt.Errorf("user %q not found", name)
			}
			u.SetPassword(pw)
			return nil
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "password of %s changed\n", name)
		return nil
	}
	return usageErr("unknown user command %q", sub)
}

// readNewPassword reads a password twice from the terminal without echo.
// When stdin is not a terminal a single line is read (scripting).
func readNewPassword(stdout io.Writer) (string, error) {
	fd := int(stdin.Fd())
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReader(stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", fmt.Errorf("read password: %w", err)
		}
		pw := strings.TrimRight(line, "\r\n")
		if pw == "" {
			return "", errors.New("empty password")
		}
		return pw, nil
	}
	fmt.Fprint(stdout, "Password: ")
	a, err := term.ReadPassword(fd)
	fmt.Fprintln(stdout)
	if err != nil {
		return "", err
	}
	fmt.Fprint(stdout, "Repeat password: ")
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(stdout)
	if err != nil {
		return "", err
	}
	if string(a) != string(b) {
		return "", errors.New("passwords do not match")
	}
	if len(a) == 0 {
		return "", errors.New("empty password")
	}
	return string(a), nil
}

// ---- web passwd ----

func webPasswd(path string, stdout io.Writer) error {
	st, err := openStore(path)
	if err != nil {
		return err
	}
	pw, err := readNewPassword(stdout)
	if err != nil {
		return err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), 10)
	if err != nil {
		return err
	}
	if err := st.Update(func(c *config.Config) error {
		c.Web.WebPasswordHash = string(h)
		return nil
	}); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "web administration password set (user name: admin)")
	return nil
}

// ---- config check ----

func configCheck(path string, stdout io.Writer) error {
	c, err := config.Load(path)
	if err != nil {
		return err
	}
	problems := 0
	report := func(format string, a ...any) {
		problems++
		fmt.Fprintf(stdout, "problem: "+format+"\n", a...)
	}
	if err := c.Validate(); err != nil {
		report("%v", err)
	}
	loaded := 0
	for _, kp := range []struct{ key, path string }{{"RSAKeyPath", c.SSH.RSAKeyPath}, {"DSAKeyPath", c.SSH.DSAKeyPath}} {
		if kp.path == "" {
			continue
		}
		if _, err := hostkey.Load(kp.path); err != nil {
			report("%s: cannot load host key %s: %v", kp.key, kp.path, err)
			continue
		}
		loaded++
	}
	if loaded == 0 && c.SSH.Run == 1 {
		fmt.Fprintln(stdout, "note: no host key could be loaded; the SSH server will generate RSAKey.cfg on start")
	}
	for _, u := range c.Users {
		if !u.IsPasswordSet() {
			fmt.Fprintf(stdout, "note: user %s has no password set (freesshd user passwd %s)\n", u.Name, u.Name)
		}
	}
	if c.Web.WebEnabled == 1 && c.Web.WebPasswordHash == "" {
		fmt.Fprintln(stdout, "note: web administration has no password (freesshd web passwd)")
	}
	if problems > 0 {
		return fmt.Errorf("%s: %d problem(s) found", path, problems)
	}
	fmt.Fprintf(stdout, "%s: OK\n", path)
	return nil
}
