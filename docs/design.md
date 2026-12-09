# freeSSHd → Go 移植：設計文件

> 依據：[requirements.md](requirements.md)。本文件說明「怎麼做」；developer 照本文件實作，不需要再做架構決策。若發現本文件不可行，請回報 team lead，不要自行改設計。

## 1. 架構概覽

```mermaid
flowchart TD
    CLI[cmd/freesshd<br/>CLI 子命令] --> APP
    SVC[internal/service<br/>Windows 服務] --> APP
    APP[internal/app<br/>組裝 / 啟停 / 熱重載] --> SSHD
    APP --> TELNETD
    APP --> WEB
    WEB[internal/web<br/>HTTP API + 嵌入式前端] --> APP
    SSHD[internal/sshd] --> POLICY
    SSHD --> AUTH
    SSHD --> JAIL
    SSHD --> HOSTKEY
    TELNETD[internal/telnetd] --> POLICY
    TELNETD --> AUTH
    AUTH[internal/auth] --> PLATFORM
    SSHD --> PLATFORM
    TELNETD --> PLATFORM
    JAIL[internal/jailfs] 
    POLICY[internal/policy] --> WILDMAT[internal/wildmat]
    SSHD --> SESS[internal/sessions]
    TELNETD --> SESS
    SSHD --> LOG[internal/logging]
    TELNETD --> LOG
    POLICY --> CONFIG[internal/config]
    AUTH --> CONFIG
    LOG --> CONFIG
    HOSTKEY[internal/hostkey]
    PLATFORM[internal/platform<br/>windows / other]
```

規則：
- 依賴只能由上往下；`config`、`wildmat`、`sessions`、`hostkey`、`jailfs` 不得 import 其他 internal package（`config` 例外可 import 無）。
- 只有 `platform`、`service` 有 `_windows.go` / `_other.go` 檔；其他 package 不得出現 build tag。
- 設定一律透過 `func() *config.Config`（快照）取得；快照視為唯讀，修改只能走 `config.Store.Update`。

## 2. 目錄與檔案清單（全部位於 repo 根目錄，見 design-changes C-4）

```
<repo 根目錄>/
  go.mod                         module github.com/phymach/freesshd ；go 1.26.0（見 C-3）
  README.md                      建置、執行、遷移說明
  cmd/freesshd/main.go           CLI 進入點與子命令分派
  internal/config/
    ini.go                       通用 INI 讀寫（保序、大小寫不敏感、保留未知鍵）
    profile.go                   GetPrivateProfileInt/String/Struct 語意的 helper
    config.go                    Config 結構、預設值、Load/Save、Clone、Validate
    store.go                     Store：快照 + Update + 變更通知
    *_test.go
  internal/wildmat/wildmat.go    Rich Salz wildmat 移植
  internal/policy/
    hostrestrict.go              CheckHost
    limits.go                    MaxConnExceeded
    access.go                    Shell/SFTP/LocalForward/RemoteForward 決策
  internal/auth/
    password.go                  SHA1 雜湊、比對
    pubkey.go                    公鑰檔查找與比對
    homedir.go                   $HOME 展開
    authenticator.go             Authenticator（組合上述 + platform.LogonUser）
  internal/logging/logger.go     原版格式日誌
  internal/sessions/registry.go  線上連線登錄表
  internal/hostkey/hostkey.go    主機金鑰載入/產生/指紋
  internal/jailfs/jailfs.go      根目錄監禁的路徑解析
  internal/platform/
    platform.go                  介面定義
    platform_windows.go          LogonUser、ProfileDir、EventLog
    proc_windows.go              ConPTY + CreateProcess(AsUser)
    platform_other.go            非 Windows 實作（creack/pty、os/user）
    fake.go                      測試用 Fake（無 build tag）
  internal/sshd/
    server.go                    Server：Start/Stop/Running/Addr
    conn.go                      單一 TCP 連線處理（主機限制、連線數、逾時、握手）
    authcb.go                    ssh.ServerConfig 的驗證回呼與 partial success
    session.go                   session channel：pty-req/shell/exec/subsystem/window-change
    sftp.go                      pkg/sftp Request Server handlers（含日誌）
    scp.go                       scp -t / -f 實作
    forward.go                   direct-tcpip、tcpip-forward
    ciphers.go                   SSHCiphers → 演算法清單
    idle.go                      閒置逾時 net.Conn 包裝
  internal/telnetd/
    server.go                    Server：Start/Stop/Running/Addr
    conn.go                      IAC 處理、登入、啟動 shell
  internal/app/app.go            App：組裝所有元件
  internal/web/
    server.go                    路由、middleware
    handlers.go                  API handlers
    static/index.html, app.js, style.css   （embed）
  internal/service/
    service_windows.go           svc.Run、install/uninstall/start/stop
    service_other.go             回傳「不支援」錯誤
```

第三方套件（僅限這些）：`golang.org/x/crypto`（ssh、bcrypt）、`golang.org/x/sys`（windows、svc、eventlog）、`golang.org/x/term`（CLI 讀密碼）、`github.com/pkg/sftp`、`github.com/creack/pty`（僅非 Windows）。x/crypto 需為支援 `ssh.PartialSuccessError` 的版本（v0.31 以上，取最新版）。

## 3. 介面定義

### 3.1 config

```go
type TelnetConfig struct {
    ListenAddress string `json:"TelnetListenAddress"` // 預設 "0.0.0.0"
    ListenPort    int    `json:"TelnetListenPort"`    // 23
    MaxConnections int   `json:"TelnetMaxConnections"`// 0
    Timeout       int    `json:"TelnetTimeout"`       // 0（秒）
    Banner        string `json:"TelnetBanner"`
    CMD           string `json:"TelnetCMD"`           // DefaultShell()
    Run           int    `json:"TelnetRun"`           // 0
    NewConsole    int    `json:"TelnetNewConsole"`    // 1（只保存）
}
type SSHConfig struct {
    ListenAddress string `json:"SSHListenAddress"` // "0.0.0.0"
    ListenPort    int    `json:"SSHListenPort"`    // 22
    MaxConnections int   `json:"SSHMaxConnections"`
    Timeout       int    `json:"SSHTimeout"`
    Banner        string `json:"SSHBanner"`
    CMD           string `json:"SSHCMD"`
    Run           int    `json:"SSHRun"`           // 1
    NewConsole    int    `json:"SSHNewConsole"`    // 1（只保存）
    Ciphers       int    `json:"SSHCiphers"`       // 0
    MACs          int    `json:"SSHMACs"`          // 65535（只保存）
    PasswordAuth  int    `json:"SSHPasswordAuth"`  // 0 允許/1 停用/2 必要
    PublickeyAuth int    `json:"SSHPublickeyAuth"` // 同上
    PublickeyPath string `json:"SSHPublickeyPath"` // BaseDir
    RSAKeyPath    string `json:"RSAKeyPath"`
    DSAKeyPath    string `json:"DSAKeyPath"`       // 第二把金鑰位置，型別不限（keygen 存 Ed25519）
}
type TunnelConfig struct { LocalTunnel, LocalTunnelOnly, RemoteTunnel, RemoteTunnelOnly int } // json: SSHLocalTunnel...
type SFTPConfig   struct { HomePath string `json:"SFTPHomePath"` } // "$HOME\\"
type AccessConfig struct {
    HostRestrictions      []string `json:"HostRestrictions"`
    HostRestrictionsAllow int      `json:"HostRestrictionsAllow"` // 0
}
type LoggingConfig struct { LogEvents int; LogFilePath string; LogResolveIP int } // LogFilePath 預設 BaseDir+"freesshd.log"
type UpdateConfig  struct { UpdateCheckOnStartup, UpdateDontPrompt, UpdateShowMessages, UpdateLastMessageID int } // 1,0,1,0；只保存
type WebConfig struct {
    WebEnabled int; WebListenAddress string; WebListenPort int
    WebPasswordHash string `json:"-"` // 不經 API 輸出
} // 1, "127.0.0.1", 8022, ""

type AuthType int
const ( AuthNT AuthType = 0; AuthSHA1 AuthType = 1; AuthPubkeyOnly AuthType = 2 )

type User struct {
    Name     string   `json:"Name"`
    Auth     AuthType `json:"Auth"`
    Password [20]byte `json:"-"`
    Domain   string   `json:"Domain"`
    Shell, SFTP, Tunnel bool
}
func (u *User) SetPassword(plain string)          // Password = SHA1(plain)，僅在 Auth==AuthSHA1 時；其他類型不變
func (u *User) IsPasswordSet() bool               // 原版語意：Auth==1 時看是否非全 0；其他回 true

type Config struct {
    Telnet TelnetConfig; SSH SSHConfig; Tunnel TunnelConfig; SFTP SFTPConfig
    Access AccessConfig; Logging LoggingConfig; Update UpdateConfig; Web WebConfig
    Users []User
    BaseDir string `json:"-"`  // 設定檔所在目錄，含結尾分隔符
    raw *iniFile               // 保留未知節/鍵，Save 時合併回去
}
func Defaults(baseDir string) *Config
func Load(path string) (*Config, error)       // 檔案不存在 → 回 Defaults 與 os.ErrNotExist 包裝錯誤（呼叫端視為首次執行）
func (c *Config) Save(path string) error      // 寫暫存檔再 rename（原子）
func (c *Config) Clone() *Config              // 深拷貝（Users、HostRestrictions、raw）
func (c *Config) Validate() error             // 回 *ValidationError{Field, Msg}
func (c *Config) FindUser(name string) *User  // strings.EqualFold
func DefaultShell() string                    // $COMSPEC，空則 windows:"cmd.exe"，其他:"/bin/sh"

type Store struct{ /* path, mu sync.Mutex, cur atomic.Pointer[Config], listeners */ }
func NewStore(path string, c *Config) *Store
func (s *Store) Get() *Config
func (s *Store) Path() string
func (s *Store) Update(fn func(c *Config) error) error // Clone→fn→Validate→Save→swap→通知；任一步失敗則不 swap、不寫檔
func (s *Store) OnChange(fn func(old, new *Config))
```

**INI 語意（profile.go）**，比照 Win32：
- 節名、鍵名大小寫不敏感；值前後空白去掉；值若整個被一對 `"` 或 `'` 包住則去掉。
- `GetInt`：鍵不存在 → 預設值；存在 → 解析開頭的十進位數字（可有前導 `-`，負數回 0）；完全不是數字 → 0。
- 行尾 `;` 開頭的整行為註解；讀取接受 LF 或 CRLF；寫出一律 CRLF、`key=value`（無空白）、節之間空一行。
- 寫出順序：`Telnet server`, `SSH server`, `SSH tunneling`, `SFTP`, `Access filtering`, `Logging`, `Automatic updates`, `Web admin`, `Users`, `User0..N-1`，之後接原檔中的未知節；已知節內的未知鍵附加在該節末尾。舊檔中多餘的 `User<N>`（N ≥ UserCount）不保留。
- `SSHCompression` 只讀不寫（同原版）。
- `HostRestrictions` 編碼：寫出 = `strings.Join(lines, "\r\n")` 後把 `\r`→`\`、`\n`→`/`；讀入反向還原後以 `\n` 分割、去掉 `\r`、去掉空行。
- `Password` 為 struct 編碼：`EncodeStruct(b []byte) string` = 每 byte 兩位大寫 hex，再加上 `sum(b) & 0xFF` 的兩位大寫 hex；`DecodeStruct(s string, n int) ([]byte, bool)`：長度須為 2n+2、hex 合法、checksum 相符，否則回 false（使用者的 Password 視為全 0）。
- User 的 bool 欄位寫 `"1"`/`"0"`，讀取用 GetInt != 0。

**Validate 規則**：各 port 1–65535（`Run`/`WebEnabled` 為 0 時仍要合法）；MaxConnections、Timeout ≥ 0；PasswordAuth/PublickeyAuth ∈ {0,1,2}；Ciphers ∈ 0..8；HostRestrictionsAllow、各 tunnel 旗標、LogEvents、LogResolveIP、WebEnabled ∈ {0,1}；ListenAddress 須為 `net.ParseIP` 合法；User.Name 非空、不得含 `\ / : * ? " < > |`、不分大小寫唯一；User.Auth ∈ 0..2。

### 3.2 wildmat / policy

```go
package wildmat
func Match(text, pattern string) bool // 行為與 wildmat.cpp（legacy-cpp tag：https://github.com/phymach/freesshd/blob/legacy-cpp/wildmat.cpp）相同：'*' 任意長度、'?' 單一字元、其餘逐字比對、區分大小寫；pattern=="*" 一律 true

package policy
func CheckHost(ip string, patterns []string, allowMode bool) bool
    // 任一 pattern Match → matched；allowMode ? matched : !matched；ip 為空時 matched=false
func MaxConnExceeded(current, max int) bool // max != 0 && current+1 > max

type Result struct {
    Allowed     bool
    UserLog     string // 非空 → logger.User(...)
    ServiceLog  bool   // true → logger.Service(login, svc, Allowed)
    UserUnknown bool   // true → logger.Conn(user_unknown)
}
func Shell(u *config.User) Result                 // u==nil→UserUnknown；Allowed=u.Shell；ServiceLog=true
func SFTP(u *config.User) Result                  // 同上，看 u.SFTP
func LocalForward(c *config.Config, u *config.User, host string) Result
    // !LocalTunnel → UserLog "local port forwarding is disabled."
    // LocalTunnelOnly && !IsLocalhost(host) → UserLog "local port forwarding is limited to localhost."
    // u==nil → UserUnknown；否則 Allowed=u.Tunnel, ServiceLog=true
func RemoteForward(c *config.Config, u *config.User, bindAddr string) Result
    // 同上，字串為 "remote port forwarding is disabled." / "remote port forwarding is limited to localhost."
func IsLocalhost(h string) bool // h ∈ {"127.0.0.1","localhost",""}（"" 僅對 RemoteForward 有意義；與原版的差異見 §6）
```

### 3.3 auth

```go
package auth
func HashPassword(plain string) [20]byte
func CheckSHA1(u *config.User, plain string) bool          // u.Auth==AuthSHA1 && subtle.ConstantTimeCompare
func ExpandHome(path, login string, p platform.Platform) (string, error)
    // 不含 "$HOME" → 原樣；含 → 以 p.ProfileDir(login) 取代第一個 "$HOME"；ProfileDir 失敗回錯誤
func CheckPubkey(c *config.Config, u *config.User, key ssh.PublicKey, p platform.Platform) bool
    // 檔案 = ExpandHome(SSHPublickeyPath) + 分隔符 + u.Name；逐行 ssh.ParseAuthorizedKey，
    // bytes.Equal(k.Marshal(), key.Marshal()) 即通過；檔案不存在/讀不到 → false

type Authenticator struct { Cfg func() *config.Config; P platform.Platform }
type PasswordOutcome int
const ( PwOK PasswordOutcome = iota; PwUnknownUser; PwBadPassword; PwPubkeyOnly; PwNTUnsupported )
// Password 依 FR-11 驗證；Auth==NT 時呼叫 P.LogonUser，成功回傳 token（呼叫端負責 Close）
func (a *Authenticator) Password(login, password string) (u *config.User, tok platform.Token, out PasswordOutcome)
```

### 3.4 platform

```go
package platform
type Token interface{ Close() error }   // Windows：主要 token（已 DuplicateTokenEx 成 TokenPrimary）
type PTYSpec struct { Term string; Cols, Rows int }
type ProcessSpec struct {
    CommandLine string   // Windows：完整命令列字串；其他：交給 sh -c（shell 時直接執行 CMD）
    Dir         string   // 空 → 預設
    Env         []string // 附加環境變數
    Token       Token    // nil → 以目前行程身分執行
    PTY         *PTYSpec // nil → 管線模式（stdin/stdout/stderr 分開）
}
type Process interface {
    Stdin() io.WriteCloser
    Stdout() io.Reader
    Stderr() io.Reader          // PTY 模式回 nil（輸出併入 Stdout）
    Resize(cols, rows int) error // 管線模式回 nil
    Wait() (exitCode int, err error)
    Kill() error
}
type Platform interface {
    LogonUser(user, domain, password string) (Token, error) // 非 Windows：ErrUnsupported
    ProfileDir(user string) (string, error)
    Spawn(spec ProcessSpec) (Process, error)
    EventLog(msg string)                                    // 非 Windows：寫 stderr
}
func New() Platform
var ErrUnsupported = errors.New("not supported on this platform")
```

Windows 實作重點：
- `LogonUser`：`windows.LogonUser(user, domain, pw, LOGON32_LOGON_NETWORK, LOGON32_PROVIDER_DEFAULT)`（x/sys/windows 若無則用 `advapi32` LazyProc），成功後 `DuplicateTokenEx(..., SecurityImpersonation, TokenPrimary)`。
- `ProfileDir`：`windows.LookupSID("", user)` → `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList\<SID>` 的 `ProfileImagePath`，用 `registry.ExpandString` 展開。
- `Spawn`（proc_windows.go）：
  - PTY：`windows.CreatePipe` ×2 → `windows.CreatePseudoConsole(COORD{Cols,Rows}, in, out, 0)` → `NewProcThreadAttributeList(1)` + `PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE` → `STARTUPINFOEX` + `EXTENDED_STARTUPINFO_PRESENT | CREATE_UNICODE_ENVIRONMENT`。Resize 用 `ResizePseudoConsole`。程序結束後 `ClosePseudoConsole` 並關閉管線。
  - 管線：一般 `CreatePipe` + `STARTF_USESTDHANDLES`，`CREATE_NO_WINDOW`。
  - Token != nil：`CreateEnvironmentBlock(token)` 取環境、`CreateProcessAsUser`；若錯誤為 `ERROR_PRIVILEGE_NOT_HELD`（非 SYSTEM 執行），退回 `CreateProcess` 並由呼叫端寫 WriteLog 警告 `Warning: cannot start process as <user> (not running as SYSTEM); using service account.`（以 `ErrFellBack` 包裝錯誤但仍回傳 Process）。
  - Wait 用 `WaitForSingleObject` + `GetExitCodeProcess`；Kill 用 `TerminateProcess`。
- `EventLog`：`svc/eventlog.Open("FreeSSHDService")`，失敗則忽略。

非 Windows：PTY 用 `creack/pty.StartWithSize`；管線用 `os/exec`；Token 一律忽略；ProfileDir 用 `os/user.Lookup().HomeDir`。

`fake.go`：`type Fake struct{ Users map[string]string /*"DOMAIN\\user"→pw*/; Profiles map[string]string; Events []string }`，Spawn 委派給真實 `New().Spawn`（讓整合測試可跑 `echo`）。

命令列組成（sshd/telnetd 共用 helper `BuildCommandLine(cmd, execCmd string) string`，放在 platform.go）：
- shell：`cmd`（即 SSHCMD/TelnetCMD）。
- exec：`cmd` 檔名（不分大小寫）為 `cmd.exe`/`cmd` → `cmd + " /C " + execCmd`；`powershell.exe`/`pwsh.exe` → `cmd + " -Command " + execCmd`；其他 → `cmd + " -c " + quote(execCmd)`（`/bin/sh` 等）。

### 3.5 logging

```go
package logging
type Proto int  // ProtoSSH=0, ProtoTelnet=1
type ConnState int // Success, Connecting, BadPass, BadKey, HostRestriction, Disconnect, UserUnknown
type AuthMethod int // MethodPassword=0, MethodPubkey=1, MethodBoth=2
type Service int // SvcShell, SvcSFTP, SvcTunnel
type Peer struct { IP string; Login string }

type Logger struct {
    Cfg      func() *config.Config
    Now      func() time.Time               // 預設 time.Now
    Resolve  func(ip string) (string, error) // 預設 net.LookupAddr 取第一個並去尾端 "."
    Fallback func(msg string)               // 預設 platform.EventLog
}
func (l *Logger) Write(text string)
func (l *Logger) Conn(p Peer, proto Proto, st ConnState, m AuthMethod)
func (l *Logger) Service(login string, svc Service, granted bool)
func (l *Logger) User(p Peer, text string)
```

行為：`LogEvents != 1` 時全部不寫。每次寫入以 mutex 保護、`O_APPEND|O_CREATE|O_WRONLY` 開檔、寫一行（`\n` 結尾，Windows 文字模式原版為 CRLF → Go 版寫 `\r\n` on Windows，`\n` 其他）、關檔。開檔失敗 → `Fallback("Could not write to log file!")`。

**逐字格式**（ts = `fmt.Sprintf("%02d-%02d-%d %02d:%02d:%02d", mon, day, year, hour, min, sec)`，本地時間；`addr` = LogResolveIP==1 且解析成功 ? `" HOST "+name` : `" IP "+ip`）：

| 方法 | 格式 |
|---|---|
| Write | `ts + " " + text` |
| Conn | `ts + addr + (" SSH " \| " TELNET ") + body` |
| Conn body：Success | `login + " successfully logged on using password."` / `" successfully logged on using public key."` / `" successfully logged on using password and public key."` |
| Connecting | `"connection attempt."`（不含 login） |
| BadPass | `login + " submitted a bad password."` |
| BadKey | `login + " submitted a bad key."` |
| HostRestriction | `login + " can't connect. IP isn't allowed due to host restrictions."` |
| Disconnect | `login + " disconnected."` |
| UserUnknown | `login + ": user unknown."` |
| Service | `ts + " " + ("Shell"\|"SFTP"\|"Tunneling") + (" service granted to user "\|" service denied to user ") + login + "."` |
| User | `ts + addr + " " + login + " " + text` |

（login 為空時照樣串接，例如 `... IP 1.2.3.4  too many SSH connections.` 有兩個空白，與原版一致。）

固定 Write 訊息：`SSH server started.`、`SSH server stopped.`、`Telnet server started.`、`Telnet server stopped.`、`Error in starting SSH server: <err>`、`Error in starting telnet server: <err>`。

### 3.6 sessions

```go
package sessions
type Info struct {
    ID uint64; Protocol string /*"SSH"|"Telnet"*/; User string; RemoteAddr string
    Since time.Time; Services []string /*"shell","sftp","scp","exec","tunnel"*/
}
type Registry struct{ /* mu sync.RWMutex; m map[uint64]*entry; next atomic.Uint64 */ }
func NewRegistry() *Registry
func (r *Registry) Add(protocol, remote string, closer func()) uint64
func (r *Registry) SetUser(id uint64, user string)
func (r *Registry) AddService(id uint64, svc string) // 去重
func (r *Registry) Remove(id uint64)
func (r *Registry) Count(protocol string) int
func (r *Registry) List() []Info            // 依 ID 排序、回傳拷貝
func (r *Registry) Close(id uint64) bool    // 呼叫 closer（在鎖外）
func (r *Registry) CloseAll(protocol string)
```

### 3.7 hostkey

```go
package hostkey
type Info struct { Path, Type string; Bits int; SHA256, MD5 string } // MD5 為冒號分隔小寫 hex
func Load(path string) (ssh.Signer, error)          // ssh.ParsePrivateKey（支援 PKCS1/PKCS8/OpenSSH/DSA PEM）
func Generate(kind string, bits int) ([]byte, error) // kind: "rsa"(預設 3072)、"ed25519"、"ecdsa"(256/384/521)；輸出 OpenSSH PEM（ssh.MarshalPrivateKey）
func Describe(path string) (Info, error)
func WriteFile(path string, pem []byte) error       // 0600
```

### 3.8 jailfs

```go
package jailfs
type FS struct{ Root string } // 絕對路徑
func (f FS) Resolve(p string) (string, error)
    // clean := path.Clean("/" + filepath.ToSlash(p))；abs := filepath.Join(Root, filepath.FromSlash(clean))
    // 對 abs 中「已存在的最長前綴」做 filepath.EvalSymlinks，結果須仍在 EvalSymlinks(Root) 之下（大小寫不敏感比較 on Windows），否則 ErrOutside
func (f FS) Rel(abs string) string // 轉回 "/" 開頭的虛擬路徑
var ErrOutside = errors.New("path outside root")
```

### 3.9 sshd

```go
package sshd
type Deps struct {
    Cfg      func() *config.Config
    Log      *logging.Logger
    Sessions *sessions.Registry
    Auth     *auth.Authenticator
    P        platform.Platform
    SaveHostKeyPath func(rsaPath string) error // 自動產生金鑰後寫回 INI（app 以 Store.Update 實作）
}
type Server struct{ /* ... */ }
func New(d Deps) *Server
func (s *Server) Start() error   // 讀當下快照；Listen(ListenAddress:ListenPort)；載入金鑰；goroutine accept
func (s *Server) Stop() error    // 關 listener、CloseAll("SSH")、等待 accept loop 結束；寫 "SSH server stopped."
func (s *Server) Running() bool
func (s *Server) Addr() net.Addr // 測試用（port 0）
```

### 3.10 telnetd

與 sshd 相同的 `Deps`（無 SaveHostKeyPath）與 `Server` 方法集；Stop 時寫 `Telnet server stopped.`。

### 3.11 app

```go
package app
type App struct {
    Store *config.Store; Log *logging.Logger; Sessions *sessions.Registry
    P platform.Platform; SSH *sshd.Server; Telnet *telnetd.Server; Web *web.Server
}
func New(configPath string) (*App, error) // Load（不存在→Defaults 並 Save）、組裝
func (a *App) Start() error   // SSHRun==1 → SSH.Start；TelnetRun==1 → Telnet.Start；WebEnabled==1 → Web.Start；個別失敗只記錄，不中止
func (a *App) Stop()
func (a *App) Reload() error  // 重新從檔案 Load，經 Store.Update 套用（給 SIGHUP/服務 paramchange）
func (a *App) StartServer(name string) error // "ssh"|"telnet"
func (a *App) StopServer(name string) error
```
熱重載：因 sshd/telnetd 每條新連線都讀 `Cfg()` 快照，Store 一 swap 即生效，無需額外動作；`OnChange` 只需偵測 ListenAddress/Port 變更並在 API 回應中提示 `restartRequired`。

### 3.12 web API

全部 JSON；Basic 驗證帳號 `admin`；`WebPasswordHash` 為空 → 所有請求 503 `{"error":"web admin password not set; run 'freesshd web passwd'"}`；驗證失敗 → 401（帶 `WWW-Authenticate: Basic realm="freeSSHd"`）；非 GET 且缺 `X-FreeSSHd-CSRF: 1` → 403。錯誤格式 `{"error": "...", "field": "..."}`。

| Method | Path | 說明 |
|---|---|---|
| GET | `/` 及靜態檔 | 嵌入式前端（靜態檔同樣要 Basic 驗證） |
| GET | `/api/status` | `{"ssh":{"running":bool,"addr":"","sessions":n},"telnet":{...}}` |
| POST | `/api/servers/{ssh\|telnet}/{start\|stop}` | 啟停；失敗 500 |
| GET | `/api/config` | Config 去掉 Users、WebPasswordHash |
| PUT | `/api/config` | 同上結構的完整替換（Users 保留不動）；驗證失敗 400；成功 `{"restartRequired":bool}` |
| GET | `/api/users` | `[{Name,Auth,Domain,Shell,SFTP,Tunnel,PasswordSet}]` |
| POST | `/api/users` | body 同上 + 可選 `password`；重名 409 |
| PUT | `/api/users/{name}` | 更新；`password` 有值才改 |
| DELETE | `/api/users/{name}` | 不存在 404 |
| GET | `/api/sessions` | `[]sessions.Info` |
| DELETE | `/api/sessions/{id}` | 強制斷線；不存在 404 |
| GET | `/api/hostkeys` | `[hostkey.Info]`（RSAKeyPath、DSAKeyPath 中可讀者） |
| POST | `/api/hostkeys` | `{"slot":"rsa"\|"dsa","kind":"rsa"\|"ed25519"\|"ecdsa","bits":n}`；寫檔到 BaseDir（`RSAKey.cfg`/`DSAKey.cfg`）並更新 INI；需重啟 SSH 才生效（回 `restartRequired:true`） |

路由用 Go 1.22 `http.ServeMux` 的 method+pattern。前端：單一頁面、純 JS（無建置步驟），左側頁籤對應 FR-30 各頁，表單送 `PUT /api/config`，所有 fetch 帶 CSRF header。`web.Server` 介面：`New(app AppAPI) *Server`、`Start() error`、`Stop() error`、`Handler() http.Handler`（測試用 httptest）。`AppAPI` 為 web 套件內定義的介面（Store、Sessions、StartServer、StopServer、Status），避免 web import app 造成循環。

### 3.13 CLI

```
freesshd [-config PATH] run                      前景執行，Ctrl+C 停止，SIGHUP 重載
freesshd [-config PATH] service install|uninstall|start|stop
freesshd [-config PATH] keygen [-type rsa|ed25519] [-bits N] [-slot rsa|dsa]
freesshd [-config PATH] user list
freesshd [-config PATH] user add NAME [-auth sha1|nt|pubkey] [-domain D] [-shell] [-sftp] [-tunnel]
freesshd [-config PATH] user del NAME
freesshd [-config PATH] user passwd NAME          從 terminal 讀密碼（x/term），不回顯
freesshd [-config PATH] web passwd               設定 Web 密碼（bcrypt cost 10）
freesshd [-config PATH] config check             Load + Validate + 嘗試載入金鑰，列出問題
```
無子命令時：Windows 上 `svc.IsWindowsService()` 為真 → 以服務執行；否則等同 `run`。`-config` 預設為執行檔目錄下 `FreeSSHDService.ini`。為了相容，`-KeyGen` / `/KeyGen` 參數等同 `keygen`（DSA 位置改產 Ed25519）。CLI 修改設定一律走 `Store.Update`。

服務：名稱與顯示名稱 `FreeSSHDService`，`StartType` 手動（`-auto` 旗標可改自動），以 LocalSystem 執行；處理 Stop/Shutdown/ParamChange（→ Reload）；Event Source 於 install 時以 `eventlog.InstallAsEventCreate` 註冊。

## 4. 關鍵流程與錯誤處理

### 4.1 SSH 連線

1. Accept → `remoteIP`。
2. `policy.MaxConnExceeded(Sessions.Count("SSH"), cfg.SSH.MaxConnections)` → `Log.User(Peer{ip,""}, "too many SSH connections.")`，關閉。
3. `policy.CheckHost` 失敗 → `Log.Conn(peer, SSH, HostRestriction)`，關閉。
4. `Log.Conn(peer, SSH, Connecting)`；`id := Sessions.Add("SSH", addr, closeConn)`；`defer Sessions.Remove(id)`。
5. 若 Timeout>0，以 `idle.go` 包裝 conn：每次 Read/Write 更新 `lastActivity`（atomic），背景 ticker（每秒）若 `now-last > Timeout(由當下快照讀)` 則關閉 conn。
6. 每條連線以當下快照建 `ssh.ServerConfig`（Ciphers 見 4.5、BannerCallback、驗證回呼、AddHostKey 全部已載入金鑰），`ssh.NewServerConn`。握手失敗僅關閉（不另寫日誌）。
7. 成功 → `Sessions.SetUser(id, login)`；處理 global requests（tcpip-forward）與 channels。
8. 連線結束 → `Log.Conn(peer{ip, login}, SSH, Disconnect)`；關閉所有 remote forward listener；Token.Close()。

### 4.2 驗證（authcb.go）

每條連線一個 `authState{didPassword, didPubkey bool; user *config.User; token platform.Token; loggedKeys map[string]bool}`。

- `PasswordCallback` 與 `KeyboardInteractiveCallback`（提示 `"Password: "`，echo=false，取回答後走同一邏輯）：
  1. `cfg.SSH.PasswordAuth == 1` → `Log.User(peer, "password authentication is disabled.")`，失敗。
  2. `Auth.Password(login, pw)`：UnknownUser → `Conn(UserUnknown)`；PubkeyOnly → `User("public key authentication only.")`；BadPassword/NTUnsupported → `Conn(BadPass)`；全部失敗。
  3. OK → `didPassword=true`、存 token。若 `PublickeyAuth==2 && !didPubkey` → `User("public key authentication required.")`，回 `&ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{PublicKeyCallback: pk}}`。
  4. 否則 `Conn(Success, didPubkey ? Both : Password)`，回 Permissions（Extensions：`"login"`=設定中的使用者名稱）。
- `PublicKeyCallback`：
  1. `PublickeyAuth == 1` → `User("public key authentication is denied.")`，失敗。
  2. 使用者不存在 → `Conn(UserUnknown)`；`CheckPubkey` 失敗 → `Conn(BadKey)`（同一把 key 只記一次，用 `loggedKeys[fingerprint]`）。
  3. 通過 → `didPubkey=true`。若 `PasswordAuth==2 && !didPassword` → `User("password authentication required.")`，回 PartialSuccessError（Next 只含 Password + KeyboardInteractive）。否則 `Conn(Success, didPassword ? Both : Pubkey)`，成功。
  - 注意：x/crypto 會在驗章前呼叫 PublicKeyCallback（查詢）並快取結果；Success 日誌在 callback 中寫入是可接受的（原版同樣在 LoginPubkey 事件寫）。若測試發現查詢導致重複 Success 日誌，改在 `ServerConfig.AuthLogCallback`（err==nil 且 method=="publickey"）寫入。
- 兩者皆 `==1` 時無任何方式可登入（與原版一致）。
- 成功後 `user` 與 `token` 存入以 `conn.SessionID()` 為 key 的 `sync.Map`，連線處理取出後刪除。

### 4.3 session channel（session.go）

- `pty-req` → 記下 Term/Cols/Rows，回 true；`window-change` → `Process.Resize`；`env` → 回 true，僅接受 `LANG`、`LC_*`、`TERM`。
- `shell`/`exec`：
  - exec 命令以 `scp ` 開頭 → 走 SCP（4.4，需 SFTP 權限）。
  - 其他：`r := policy.Shell(u)`；記錄 Service 日誌。拒絕時：回 true，寫入 `"This service is prohibited.\r\n"`，送 `exit-status` 1，關閉 channel。允許時：`Sessions.AddService(id, "shell"|"exec")`，Dir = 展開後的 `SFTPHomePath`（存在才用），`P.Spawn`（Token 僅在 user.Auth==NT 時傳入）。Spawn 回 `ErrFellBack` → `Log.Write` 警告後繼續。雙向 copy；程序結束送 `exit-status` 再關 channel；channel 先關則 Kill。
- `subsystem sftp`：`policy.SFTP(u)` → 拒絕時回 false + Service 日誌；允許時 `HomePath` 展開失敗 → `Log.User(peer, "home directory could not be resolved.")`、回 false。成功 → `sftp.NewRequestServer(ch, handlers)`。其他 subsystem → false。

### 4.4 SFTP / SCP

- `sftp.go` 實作 `sftp.Handlers{FileGet, FilePut, FileCmd, FileList}`，所有路徑經 `jailfs.Resolve`；ErrOutside → `os.ErrPermission`。日誌（`Log.User`）：
  - FileList `List` → `is listing <rel> (<abs>)`（`Stat`/`Readlink` 不記錄）
  - FileGet → `is downloading <rel> (<abs>)`
  - FilePut → `is uploading <rel> (<abs>)`
  - FileCmd `Rmdir` → `is removing <rel> (<abs>)`；`Remove` → `is deleting ...`；`Mkdir` → `is making ...`；`Rename` → `is renaming <rel> (<abs>) to <target rel>`；`Setstat` 照做不記錄；`Symlink`/`Link` 拒絕（`ErrSSHFxOpUnsupported`）。
- `scp.go`：支援 `scp -t [-r] [-p] [-d] PATH`（上傳）與 `scp -f [-r] [-p] PATH`（下載），協定訊息 `C`/`D`/`E`/`T`；路徑同樣經 jailfs；上傳記 `is uploading`、下載記 `is downloading`。不支援萬用字元展開以外的選項時回 `\x01scp: unsupported option\n`。`Sessions.AddService(id,"scp")`。

### 4.5 加密（ciphers.go）

`func Ciphers(v int) (list []string, supported bool)`：0 → nil,true；2 → `["3des-cbc"]`；3 → `["aes128-ctr","aes192-ctr","aes256-ctr","aes128-gcm@openssh.com","aes256-gcm@openssh.com"]`；5 → `["aes128-ctr","aes128-gcm@openssh.com"]`；6 → `["aes192-ctr"]`；7 → `["aes256-ctr","aes256-gcm@openssh.com"]`；1、4、8、其他 → nil,false。`supported==false` 時，Start 與每次 Store 變更後各寫一次 `Warning: cipher setting <v> is not supported; using any.`（不逐連線寫）。

### 4.6 Port forwarding（forward.go）

- `direct-tcpip`：解析 payload（host, port, origIP, origPort）；`policy.LocalForward(cfg, u, host)` 依 Result 寫日誌；拒絕 → `Reject(ssh.Prohibited, ...)`；允許 → `net.DialTimeout("tcp", host:port, 10s)`，失敗 `Reject(ssh.ConnectionFailed)`；雙向 copy。`AddService(id,"tunnel")`。
- `tcpip-forward`：`policy.RemoteForward(cfg, u, addr)`；允許時若 addr ∈ {"", "localhost"} 且 RemoteTunnelOnly==1 → 綁 `127.0.0.1`；`net.Listen`；port 0 時回覆實際 port；每個 accept 開 `forwarded-tcpip` channel。`cancel-tcpip-forward` 關閉對應 listener。listener 以 `map[string]net.Listener` 存於連線狀態，連線結束全部關閉。

### 4.7 Telnet（telnetd/conn.go）

1. 2~4 步同 SSH（字串用 `"too many Telnet connections."`、Proto=Telnet；主機限制日誌用 TELNET 標籤——原版誤用 SSH，修正之）。
2. 送 `IAC WILL ECHO`、`IAC WILL SGA`、`IAC DO NAWS`；讀取端以狀態機剝除 IAC 序列（IAC IAC → 0xFF 資料；SB NAWS 解析 cols/rows；其他 DO/DONT/WILL/WONT 忽略不回應以免迴圈），`\r\n` 與 `\r\0` 轉成 `\r`。
3. 送 Banner（規則同 FR-18，換行轉 CRLF）。
4. 登入：`login: ` → `password: `（伺服器不回顯），最多 3 次，失敗後斷線。結果處理：UnknownUser → `Conn(UserUnknown)`；PubkeyOnly → `User("public key authentication only (not supported by Telnet).")`；BadPassword → `Conn(BadPass)`；`!u.Shell` → `User(" doesn't have shell access.")`（原版字串有前導空白，保留）並斷線；成功 → `Conn(Success, Password)`、SetUser、AddService("shell")。
5. Spawn `TelnetCMD`（PTY，大小取 NAWS，預設 80x24；Token 規則同 SSH），雙向 copy；任一端結束即斷線；`Conn(Disconnect)`。

### 4.8 主機金鑰載入（sshd.Start）

依序載入 RSAKeyPath、DSAKeyPath（空字串略過）；失敗者 `Log.Write("Could not load host key <path>: <err>")`。全部失敗 → `hostkey.Generate("rsa",3072)` 寫到 `BaseDir+"RSAKey.cfg"`、`Deps.SaveHostKeyPath`、`Log.Write("Generated new RSA host key: <path>")`。都無法取得 → Start 回錯誤並寫 `Error in starting SSH server: <err>`。

## 5. FR 對應

| FR | 設計元件 |
|---|---|
| FR-1,2,3,4 | config（ini.go、profile.go、config.go）、CLI `-config` |
| FR-5,8 | sshd/server.go、conn.go、idle.go |
| FR-6 | hostkey、§4.8 |
| FR-7,9 | policy（limits、hostrestrict）、wildmat、§4.1 |
| FR-10,11,13 | auth、sshd/authcb.go §4.2、platform.LogonUser |
| FR-12 | auth/pubkey.go、homedir.go |
| FR-14 | sshd/session.go §4.3、platform.Spawn/ConPTY |
| FR-15 | sshd/sftp.go、scp.go、jailfs §4.4 |
| FR-16,17 | sshd/forward.go、policy/access.go §4.6 |
| FR-18 | sshd BannerCallback、telnetd 步驟 3 |
| FR-19 | sshd/ciphers.go §4.5 |
| FR-20,21 | telnetd §4.7 |
| FR-22,23,24 | logging、platform.EventLog |
| FR-25 | cmd/freesshd、internal/service |
| FR-26 | cmd/freesshd、hostkey、config.Store |
| FR-27 | config.Store（快照 swap）、app.Reload |
| FR-28~31 | web、app、config.Store.Update |

## 6. 設計取捨與替代方案

- **協定層**：x/crypto/ssh + pkg/sftp（純 Go、維護中），取代無法取得的 wodSSHServer。代價：不支援 DES/Blowfish/CAST128/hmac-md5/SSH-1。
- **設定格式**：沿用 INI 而非 YAML，確保 U1（既有安裝直接替換）。新設定放新節 `[Web admin]`。
- **熱重載**：以不可變快照 + atomic swap，新連線立即採用新設定，既有連線不受影響；不需要對伺服器逐項 put 屬性（原版 ReloadSSH 的做法）。
- **localhost 判定**：原版只接受字串 `127.0.0.1`；OpenSSH `-R` 預設送空字串或 `localhost`，嚴格比對會讓功能無法使用，故放寬為 `127.0.0.1`/`localhost`/（遠端轉發時）空字串，且實際仍只綁 127.0.0.1。
- **SFTP 檔案存取身分**：NT 使用者的 shell 以本人身分執行（Q3），但 SFTP 檔案操作以服務帳號執行並由 jailfs 限制根目錄。Go 的執行緒模型讓 per-request impersonation 很脆弱，列為已知限制寫進 README。
- **Web 驗證**：Basic + bcrypt + 自訂 CSRF header，僅綁 127.0.0.1；不做 session/cookie，降低複雜度。替代方案（Windows 整合驗證）實作成本高，不採用。
- **Telnet 主機限制日誌**：修正原版誤標為 SSH 的 bug。
- **ConPTY 自行以 x/sys/windows 實作**：現成套件不支援 CreateProcessAsUser，因此自寫，範圍限於 proc_windows.go。

## 7. 實作順序建議

1. `go.mod`、`wildmat`、`config`（含 INI/Struct 編碼）＋單元測試 → AC-1、AC-2 可先驗。
2. `policy`、`logging`、`sessions`、`jailfs`、`hostkey`＋單元測試。
3. `platform`（other → windows；先管線模式，再 ConPTY，最後 CreateProcessAsUser）、`auth`。
4. `sshd`：conn/auth → session(exec/shell) → sftp → scp → forward。
5. `telnetd`。
6. `app`、`cmd/freesshd`（run、user、keygen、config check、web passwd）。
7. `web`（API → 前端）。
8. `service`（Windows）、README。

每步完成後 `go vet ./...`、`go test ./...`，並 `GOOS=linux go build ./...` 確認跨平台編譯。
