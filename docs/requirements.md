# freeSSHd → Go 移植：需求文件

> 狀態：已定稿（2026-12-07，待確認問題已由使用者回覆，見第 7 節）。2026-12-08 修訂 NFR-3（Go 1.26 以上，見 design-changes.md C-3）

## 1. 背景與目標

freeSSHd 是 Windows 上的 SSH／Telnet 伺服器，以 C++／ATL／WTL 撰寫，2009 年後就沒有再維護。repo 裡**沒有** SSH 協定本身的實作，協定交給商用 COM 元件 WeOnlyDo `wodSSHServer` 處理（另外用 `wodAppUpdate` 做自動更新）。repo 內實際有的程式碼如下：

- 設定檔讀寫（`FreeSSHDService.ini`）：[freeSSHdHandler.cpp](https://github.com/phymach/freesshd/blob/legacy-cpp/freeSSHdHandler.cpp)
- 使用者與驗證（SHA1 密碼、NT 帳號、公鑰）：[freeSSHdUser.cpp](https://github.com/phymach/freesshd/blob/legacy-cpp/freeSSHdUser.cpp)
- 連線事件的授權規則（主機限制、連線數、服務／通道權限）：[FreeSSHDService.cpp](https://github.com/phymach/freesshd/blob/legacy-cpp/FreeSSHDService.cpp)
- 日誌：[log.cpp](https://github.com/phymach/freesshd/blob/legacy-cpp/log.cpp)
- Windows 服務、系統匣圖示、WTL 設定對話框：`maindlg.*`、`pages.*`、`userpages.*`

**目標**：在本 repo 的 `go/` 子目錄建立一個模組化的 Go 專案。SSH／SFTP 改用 `golang.org/x/crypto/ssh` 與 `github.com/pkg/sftp` 實作，取代 wodSSHServer；設定格式與授權行為盡量和原版一致。原版的 GUI 改成本機 Web 管理介面。

## 2. 使用情境

- U1：管理員把 Go 版執行檔安裝成 Windows 服務，直接沿用原本的 `FreeSSHDService.ini`，使用者照常透過 SSH／SFTP／SCP 登入。
- U2：使用者用 OpenSSH client，以密碼或公鑰登入，取得 shell（預設 `cmd.exe`），或用 SFTP 存取自己的家目錄。
- U3：使用者建立本地（-L）或遠端（-R）port forwarding，伺服器依設定允許或拒絕。
- U4：管理員打開瀏覽器連到 `http://127.0.0.1:<port>/`，查看狀態、啟停伺服器、修改各項設定、管理使用者、查看線上連線並強制斷線（對應原版 GUI 的各個頁籤）。
- U5：管理員用 CLI 新增使用者、產生主機金鑰、安裝服務（例如尚未啟用 Web 介面時）。
- U6：管理員查看日誌檔。日誌格式與原版相同，既有的解析工具可以繼續使用。

## 3. 功能需求

### 設定
- **FR-1** 讀取 `FreeSSHDService.ini`，節名與鍵名都和原版相同：`Telnet server`、`SSH server`、`SSH tunneling`、`SFTP`、`Access filtering`、`Logging`、`Automatic updates`、`Users`、`User<N>`。缺少的鍵使用原版的預設值（見 `LoadConfig`）。不認得的鍵與節要保留。
- **FR-2** 以相同格式寫回 INI。有兩個欄位要特別注意相容性：
  - `HostRestrictions` 的換行編碼：`\r` 存成 `\`，`\n` 存成 `/`。
  - `Password` 採用 `WritePrivateProfileStruct` 的編碼：20 bytes 的大寫 hex，後面接 1 byte checksum（所有 byte 加總 mod 256）的 hex。
- **FR-3** 可以用命令列參數 `-config` 指定 INI 路徑；沒有指定時，使用執行檔所在目錄下的 `FreeSSHDService.ini`。
- **FR-4** 新增 `[Web admin]` 節，包含 `WebEnabled`（預設 1）、`WebListenAddress`（預設 127.0.0.1）、`WebListenPort`（預設 8022）、`WebPasswordHash`（bcrypt）。原版會忽略這一節，所以不影響相容性。

### SSH 伺服器
- **FR-5** `SSHRun=1` 時，在 `SSHListenAddress:SSHListenPort` 上監聽。
- **FR-6** 主機金鑰從 `RSAKeyPath`／`DSAKeyPath` 載入（PEM 或 OpenSSH 格式）。兩者都載入失敗時，自動產生 RSA 3072 金鑰，存成執行檔目錄下的 `RSAKey.cfg`，把路徑寫回 INI，並記錄到日誌。
- **FR-7** `SSHMaxConnections` 不為 0 時，若「現有連線數 + 1」大於這個值，就拒絕連線並記錄日誌 `too many SSH connections.`。
- **FR-8** `SSHTimeout`（秒）不為 0 時，連線閒置超過這個時間就斷線。
- **FR-9** 主機限制：`HostRestrictions` 每一行是一個 wildmat 樣式（`*`、`?`，區分大小寫，空行略過）。`HostRestrictionsAllow=1` 時只允許比對成功的 IP；`HostRestrictionsAllow=0` 時拒絕比對成功的 IP。被拒絕時記錄 host_restriction 日誌，並在 SSH 握手之前就關閉連線。
- **FR-10** 驗證政策：`SSHPasswordAuth`／`SSHPublickeyAuth` 的值 0=允許、1=停用、2=必要。標成「必要」的方式一定要通過才能登入；兩者都是「必要」時，密碼與公鑰兩種都要通過（使用 SSH partial success）。
- **FR-11** 使用者驗證方式由 `User<N>.Auth` 決定：
  - `0`：NT 驗證。以 Windows `LogonUser(帳號, Domain, 密碼)` 驗證。非 Windows 平台一律拒絕並記錄日誌。
  - `1`：SHA1 密碼。比對 SHA1(password) 與儲存的 20 bytes，使用 constant-time 比較。
  - `2`：只允許公鑰。用密碼登入時拒絕，並記錄 `public key authentication only.`。
- **FR-12** 公鑰驗證：讀取 `<SSHPublickeyPath>\<使用者名稱>` 這個檔案，格式同 authorized_keys。路徑中的 `$HOME` 展開為該 Windows 使用者的 profile 目錄。只要有一行的 key 與 client 提出的 key 相同就通過。
- **FR-13** 使用者名稱比對不分大小寫。
- **FR-14** Shell／exec：使用者的 `Shell=1` 才允許，執行 `SSHCMD`（預設 `%COMSPEC%`，exec 時加上 `/C <command>`）。client 要求 PTY 時提供互動式終端機（Windows 用 ConPTY）。NT 驗證的使用者在 Windows 上以該使用者身分建立行程；其他使用者以服務帳號執行。沒有權限時先送出 `This service is prohibited.` 再關閉 channel，並記錄 `Shell service denied to user X.`。
- **FR-15** SFTP 與 SCP：使用者的 `SFTP=1` 才允許。根目錄是 `SFTPHomePath`（`$HOME` 的展開方式同 FR-12），使用者不能存取根目錄以外的路徑。list、download、upload、rmdir、delete、mkdir、rename 都要記錄使用者日誌，字串與原版相同，例如 `is listing <rel> (<resolved>)`。
- **FR-16** 本地轉發（direct-tcpip）：`SSHLocalTunnel=1` 且使用者的 `Tunnel=1` 才允許；`SSHLocalTunnelOnly=1` 時，目的主機只能是 `127.0.0.1`。拒絕時的日誌字串與原版相同。
- **FR-17** 遠端轉發（tcpip-forward）：`SSHRemoteTunnel=1` 且使用者的 `Tunnel=1` 才允許；`SSHRemoteTunnelOnly=1` 時，綁定位址只能是 `127.0.0.1`。
- **FR-18** Banner：如果 `SSHBanner` 是一個存在的檔案路徑，送出檔案內容；否則把這個字串本身當作 banner。
- **FR-19** `SSHCiphers` 對應原版 wodSSHServer 的列舉值：0=Any、1=DES、2=3DES、3=AES、4=Blowfish、5=AES128、6=AES192、7=AES256、8=CAST128。x/crypto/ssh 不支援的值（DES、Blowfish、CAST128）退回 Any，並記錄警告。`SSHMACs` 只讀入與寫回，不影響執行，一律使用 x/crypto/ssh 的預設 MAC。

### Telnet 伺服器
- **FR-20** `TelnetRun=1` 時，在 `TelnetListenAddress:TelnetListenPort` 上監聽。連線數上限（`TelnetMaxConnections`）、逾時、主機限制、Banner 的規則都和 SSH 相同。
- **FR-21** 以帳號／密碼提示登入，Auth 可以是 0 或 1。Auth=2 的使用者被拒，並記錄 `public key authentication only (not supported by Telnet).`。使用者必須有 `Shell=1`。登入後執行 `TelnetCMD`。

### 日誌
- **FR-22** `LogEvents=1` 時，以附加模式寫入 `LogFilePath`。時間戳記格式是 `MM-DD-YYYY HH:MM:SS`，訊息字串與原版 [log.cpp](https://github.com/phymach/freesshd/blob/legacy-cpp/log.cpp) 逐字相同（connection、service、user 三類）。
- **FR-23** `LogResolveIP=1` 時，對 IP 做反向解析，日誌輸出 `HOST <name>`；解析失敗時輸出 `IP <ip>`。
- **FR-24** 日誌檔寫入失敗時，Windows 改寫 Event Log，其他平台改寫 stderr。

### 執行與管理（CLI）
- **FR-25** 可以在前景執行，也可以作為 Windows 服務執行。子命令：`run`、`service install|uninstall|start|stop`。
- **FR-26** 其他 CLI 子命令：
  - `keygen`：產生主機金鑰並寫回 INI，取代原版的 `-KeyGen`。
  - `user add|del|list|passwd`
  - `web passwd`：設定 Web 管理密碼。
  - `config check`
- **FR-27** 熱重載：伺服器執行中可以重新載入設定，來源可以是 Web 介面的「套用」、Windows 服務的 paramchange，或 SIGHUP。只套用原版 `ReloadSSH`／`ReloadTelnet` 允許的項目，包括逾時、加密、驗證政策、Banner、Shell、使用者清單、主機限制、日誌設定。監聽位址與 port 的變更要停止再啟動該伺服器才會生效。

### Web 管理介面（取代原版 GUI）
- **FR-28** `WebEnabled=1` 時，在 `WebListenAddress:WebListenPort` 上提供 HTTP 管理介面。前端靜態檔用 `embed` 打包，不需要外部檔案。
- **FR-29** 存取控制：所有 API 都要 HTTP Basic 驗證（帳號固定為 `admin`，密碼與 `WebPasswordHash` 比對）。`WebPasswordHash` 為空時，Web 介面拒絕所有請求並顯示「請先執行 `freesshd web passwd`」。會改變狀態的請求（POST/PUT/DELETE）必須帶有 `X-FreeSSHd-CSRF: 1` header。
- **FR-30** 頁面要涵蓋原版的所有頁籤：
  - Server status：SSH／Telnet 是否執行中、線上人數、啟動與停止按鈕
  - Telnet
  - SSH
  - Authentication
  - Encryption
  - Tunneling
  - SFTP
  - Users：新增、編輯、刪除、設定密碼
  - Host restrictions
  - Logging
  - Online users：列表與強制斷線
  - Host keys：顯示 fingerprint 與 bits，可以重新產生
- **FR-31** 設定的修改會先驗證（例如 port 必須在 1–65535），驗證通過後寫回 INI 並觸發熱重載（FR-27）。驗證失敗時回傳錯誤，INI 保持不變，對應原版的 `EditConfig_Failed`。

## 4. 非功能需求

- **NFR-1 模組化**：協定（ssh、telnet）、政策（auth、hostrestrict）、設定、日誌、Web 管理、平台相關（Windows 專屬）各自是獨立的 package，依賴方向只能從上往下。Windows 專屬程式碼用 `//go:build windows` 隔離；linux 上也要能編譯、執行核心功能，並跑完單元測試。
- **NFR-2 安全**：
  - Telnet 預設關閉。
  - SFTP 要防止使用者用 `..` 或符號連結跳出根目錄。
  - 密碼比對使用 constant-time。
  - 日誌中不出現密碼。
  - Web 介面預設只綁定 127.0.0.1。
- **NFR-3 相容性**：Go 1.26 以上（最新版 x/crypto、x/sys、x/term 都要求這個版本，見 design-changes.md C-3）；Windows 10 1809／Server 2019 以上（ConPTY 的需求）；既有的 INI 不需要修改就能使用。
- **NFR-4 效能**：至少支援 100 條同時連線。資料傳輸路徑上不能持有全域鎖。
- **NFR-5 可測試性**：政策邏輯可以在沒有網路的情況下做單元測試；整合測試用 x/crypto/ssh 的 client 連到 in-process 的伺服器，測試時使用 port 0。

## 5. 驗收標準

| AC | 對應 FR | 條件 |
|---|---|---|
| AC-1 | FR-1,2,4 | 拿原版格式的 INI 範例讀入再寫回，所有鍵值的語意不變。Password 欄位寫回後的字串與原版 `WritePrivateProfileStruct` 的輸出完全相同。不認得的鍵會保留 |
| AC-2 | FR-9 | 對 wildmat 的 `*`、`?`、多行、Allow／Deny 兩種模式做表格測試，結果與 C 版 `wildmat` 一致 |
| AC-3 | FR-10,11,13 | SHA1 使用者輸入正確密碼可以登入，錯誤密碼失敗；使用者名稱大小寫不同仍可登入；Auth=2 的使用者不能用密碼登入；`SSHPasswordAuth=1` 時密碼登入被拒 |
| AC-4 | FR-12,10 | 公鑰檔中有該 key 時可以登入，沒有時失敗；兩種驗證都設為「必要」時，只通過其中一種無法登入 |
| AC-5 | FR-7 | `SSHMaxConnections=1` 時，第 2 條連線被拒絕，日誌中有對應的訊息 |
| AC-6 | FR-14 | `Shell=1` 的使用者 exec `echo hi` 可以得到 `hi`；`Shell=0` 的使用者收到 `This service is prohibited.` |
| AC-7 | FR-15 | `SFTP=1` 的使用者可以上傳、下載、列出目錄、改名、刪除；`../` 跳不出根目錄；`SFTP=0` 時子系統請求被拒 |
| AC-8 | FR-16,17 | Tunnel、LocalTunnel、LocalTunnelOnly 的各種組合結果符合規則；RemoteTunnel 相關設定也一樣 |
| AC-9 | FR-22 | 各類事件的日誌行，去掉時間戳記後，與原版字串逐字相同 |
| AC-10 | FR-20,21 | Telnet 登入成功、密碼錯誤、Auth=2 被拒，這三種情況都正確 |
| AC-11 | FR-6,26 | `keygen` 產生的金鑰可以被伺服器載入；所有金鑰都不存在時，伺服器會自動產生 |
| AC-12 | FR-28,29 | 沒有帶 Basic 驗證時回 401；POST 沒有帶 CSRF header 時回 403；`WebPasswordHash` 為空時拒絕所有請求 |
| AC-13 | FR-30,31 | 用 API 修改 SSH 逾時後，INI 已更新，新建立的連線套用新值；送出不合法的 port 時回 400，INI 不變 |
| AC-14 | FR-30 | Online users API 會列出目前的連線；呼叫 disconnect 之後，該連線被關閉 |
| AC-15 | NFR-1 | `GOOS=windows go build ./...` 與 `GOOS=linux go build ./...` 都成功；`go vet ./...` 沒有錯誤；`go test ./...` 全部通過 |

## 6. 範圍外

- 自動更新（wodAppUpdate；freesshd.com 已經失效），`[Automatic updates]` 這一節只讀入與寫回
- 舊版的二進位設定檔 `FreeSSHDService.cfg`
- SSH-1 協定，以及 DES、Blowfish、CAST128 加密、hmac-md5
- COM 註冊（`-RegServer`／`-UnregServer`）、系統匣圖示
- 修改或刪除原本的 C++ 原始碼（已由 [cleanup-requirements.md](cleanup-requirements.md) 取代）

## 7. 待確認問題（已回覆）

| # | 問題 | 決定 |
|---|---|---|
| Q1 | 原版 GUI 的替代方案 | **B：內建 Web 管理介面**，只綁定本機 |
| Q2 | 目標平台 | **A：核心跨平台，Windows 功能用 build tag 隔離** |
| Q3 | NT 使用者的 shell 以什麼身分執行 | **A：依原版，以該使用者本人身分執行**（服務需要用 SYSTEM 執行） |
| Q4 | 專案位置 | **A：`c:\workspace\freesshd\go\`**（已依 [cleanup-requirements](cleanup-requirements.md) FR-8 攤平到 repo 根目錄） |
| Q5 | Telnet | 保留，預設關閉 |
| Q6 | SSHCiphers 列舉值 | 依 WeOnlyDo 官方文件（見 FR-19） |
| Q7 | 舊版金鑰檔格式 | 嘗試用 PEM／OpenSSH 格式解析，失敗就自動產生（FR-6） |
