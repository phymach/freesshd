# freeSSHd (Go port)

A Go rewrite of freeSSHd: an SSH / SFTP / SCP / Telnet server for Windows that
reads the original `FreeSSHDService.ini` unchanged. The SSH protocol is
provided by `golang.org/x/crypto/ssh` and `github.com/pkg/sftp` instead of the
commercial WeOnlyDo `wodSSHServer` component, and the old WTL configuration
dialog is replaced by a local web administration page.

## Build

Requires Go 1.26 or newer.

```sh
go build -o freesshd.exe ./cmd/freesshd          # Windows
GOOS=linux go build -o freesshd ./cmd/freesshd   # Linux (core features, for development)
go vet ./...
go test ./...                                    # add -short to skip the slow tests
```

## Testing

Tests are in three layers:

- Unit tests next to the code (`internal/<package>/*_test.go`,
  `cmd/freesshd/main_test.go`). Platform specific behaviour is tested against
  `platform.Fake`; no real shell or Windows account is needed.
- Acceptance tests in `internal/acceptance` (one file per acceptance criterion
  of [docs/requirements.md](docs/requirements.md)). They start the real SSH,
  Telnet and web servers on port 0 and talk to them as clients; the ac11 tests
  build `cmd/freesshd` and run the binary.
- The Windows service integration test (`internal/service`), which installs,
  starts, stops and removes a uniquely named test service. It needs
  administrator rights and only runs when `FREESSHD_SERVICE_TEST=1`; otherwise
  it is skipped.

```sh
go test ./...                       # everything (-short skips the slow tests)
go test ./internal/sshd -run TestX  # one package / test
FREESSHD_SERVICE_TEST=1 go test ./internal/service   # as administrator, Windows
```

Coverage (unit and acceptance tests with `-coverpkg=./...`, plus the coverage
of the `freesshd` binary run by the ac11 tests):

```sh
scripts/coverage.sh [go test flags]     # bash: Linux, macOS, Git Bash
scripts\coverage.ps1 [go test flags]    # PowerShell
```

Both write `coverage.out` and `coverage.html` to the repository root (not
committed) and print the coverage per package and in total. Extra arguments
are passed to `go test`, e.g. `-run TestAC7 -timeout 15m`. The scripts run
the tests with `-count=1`: a cached result would replay a coverage profile of
older sources and understate the coverage of the packages changed since.

Set `COVERAGE_MIN` to a percentage to enforce a minimum total coverage: when
the total is below it, the script prints `coverage X% is below minimum Y%` and
exits with 1 (after writing the outputs above). It is not checked when unset.

```sh
COVERAGE_MIN=80 scripts/coverage.sh
$env:COVERAGE_MIN = '80'; scripts\coverage.ps1
```

CI (`.github/workflows/ci.yml`) runs gofmt, vet, the Windows and Linux builds
and the coverage script on `ubuntu-latest` and `windows-latest` for every push
and pull request (the service test is enabled on Windows). The total coverage
is shown in the job summary and `coverage.out` / `coverage.html` are uploaded
as artifacts. Both jobs set `COVERAGE_MIN=80`, so each platform fails when its
own total coverage is below 80%; the job summary shows the total and the
minimum.

## Run

```text
freesshd [-config PATH] run                      run in the foreground (Ctrl+C stops, SIGHUP reloads)
freesshd [-config PATH] service install [-auto]  install the Windows service FreeSSHDService (LocalSystem)
freesshd [-config PATH] service uninstall|start|stop
freesshd [-config PATH] keygen [-type rsa|ed25519|ecdsa] [-bits N] [-slot rsa|dsa]
freesshd [-config PATH] user list
freesshd [-config PATH] user add NAME [-auth sha1|nt|pubkey] [-domain D] [-shell] [-sftp] [-tunnel]
freesshd [-config PATH] user del NAME
freesshd [-config PATH] user passwd NAME
freesshd [-config PATH] web passwd
freesshd [-config PATH] config check
```

- `-config` defaults to `FreeSSHDService.ini` in the directory of the
  executable. A missing file is created with the original defaults.
- Without a command the program runs as a service when started by the
  Windows service manager, otherwise like `run`.
- `-KeyGen` / `/KeyGen` (the original switch) is accepted: it generates an
  RSA 3072 key in `RSAKey.cfg` and an Ed25519 key in `DSAKey.cfg`.
- `user passwd` and `web passwd` read the password from the terminal without
  echo; when stdin is not a terminal they read one line from stdin.
- Configuration changes take effect for new connections immediately (hot
  reload). Changes of a listen address or port need a restart of that server
  (Server status page, or `service stop` / `service start`).
- The service reloads the INI on a service parameter change
  (`sc control FreeSSHDService paramchange`); `run` reloads on SIGHUP.

## Web administration

Enabled by default on `http://127.0.0.1:8022/` (`[Web admin]` section:
`WebEnabled`, `WebListenAddress`, `WebListenPort`, `WebPasswordHash`). Set the
password first with `freesshd web passwd`; until then every request is
refused. Log in with user name `admin`. All state-changing API calls require
the header `X-FreeSSHd-CSRF: 1` (the built-in page sends it).

The page covers the original tabs: server status (start/stop), Telnet, SSH,
authentication, encryption, tunneling, SFTP, users, host restrictions,
logging, online users (with forced disconnect) and host keys.

## Migrating from the original freeSSHd

1. Stop and uninstall the old service (`FreeSSHDService.exe /UnregServer`
   or from the original tray menu).
2. Copy `freesshd.exe` next to the existing `FreeSSHDService.ini`.
3. Run `freesshd config check`. If the old host key files cannot be read
   (`RSAKeyPath` / `DSAKeyPath`), the server generates `RSAKey.cfg` on first
   start; clients will see a new host key. `freesshd keygen` creates keys in
   advance.
4. Run `freesshd web passwd`, then `freesshd service install` and
   `freesshd service start`. The service must run as LocalSystem so that NT
   users' shells run under their own account.

The INI format, password encoding, log file format and log messages are the
same as in the original, so existing log parsers keep working.

## Known limitations

- Not supported: SSH-1, DES, Blowfish, CAST128, hmac-md5 (`SSHCiphers` values
  1, 4 and 8 fall back to "any" with a warning; `SSHMACs` is kept but ignored),
  automatic updates (`[Automatic updates]` is only preserved), the old binary
  configuration file `FreeSSHDService.cfg`, COM registration and the tray icon.
- SFTP and SCP file operations of NT-authenticated users run as the service
  account (confined to the user's `SFTPHomePath`), not as the user; only shell
  and exec processes run as the user.
- When the service does not run as SYSTEM, processes of NT users are started
  as the service account and a warning is logged.
- Non-Windows builds reject NT authentication (`Auth=0`) and are intended for
  development and testing.

## Original C++ source code

FreeSSHd was once a good SSH server for Windows operating system. It still works and being used in production by many companies.

But the project seems to be abandoned. The website at <http://www.freesshd.com/> is neglected, and the tool hasn't been updated since 2009.

I found the source codes online and decided to publish it here to preserve it, in case the original website goes completely down. And maybe even fix some small stuff here and there, who knows. Let's do this together - contributions are very welcome.

I'm in no way associated with FreeSSHd or the authors. Just saving the source codes here for future generations. The license is MIT means I'm not violating anything by publishing it here.

The original C++/ATL source code has been removed from the main branch and is preserved in the tag
[`legacy-cpp`](https://github.com/phymach/freesshd/tree/legacy-cpp).
