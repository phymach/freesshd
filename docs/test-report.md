# 測試報告：freeSSHd Go 版移植與 C++ 清理

本報告分五部分：(E) 覆蓋率門檻與 Stop 等待（coverage-requirements AC-8、AC-9，並確認 AC-1～7 沒有退步）；(D) 覆蓋率與 CI（coverage-requirements AC-1～7）；(A) 清理驗收（cleanup-requirements AC-1～7）；(B) Go 版第 2 輪（BUG-1 複測，requirements AC-1～15）；(C) Go 版第 1 輪。
注意：A 之外各節中的檔案路徑，在攤平（cleanup FR-8）之前是 `go/...`，現在一律是 repo 根目錄的相對路徑。

環境：Windows 11、go1.27.4（`C:\Users\PHYMACH\sdk\go\bin\go.exe`，`GOTOOLCHAIN=local`）、分支 `feat/go-port`（commit 077102c 加未提交的測試修正）、go.mod 為 go 1.26.0。

## E. 覆蓋率門檻 80% 與 Stop 等待連線結束（coverage-requirements AC-8、AC-9）

分支 `test/coverage-ci`，驗收的 commit：`4416af2`（分支 head）。CI run 48317826787（https://github.com/phymach/freesshd/actions/runs/48317826787）：兩個 job 都成功。本機環境：Windows 11、go1.27.4、非系統管理員；另用 docker `golang:1.26`（Linux）跑過一次乾淨副本。

總結：**AC-1～AC-9 全部通過**。這輪共發現 1 個產品問題（BUG-1，已修）和 1 個 CI 量測問題（test cache，已修）。

| AC | 結果 | 驗證內容 |
|---|---|---|
| AC-8 | 通過 | 本機 `COVERAGE_MIN=99 bash scripts/coverage.sh -count=1`：總覆蓋率 82.8%，stderr 印出 `coverage 82.8% is below minimum 99%`，exit 1；`scripts/coverage.ps1`（PowerShell）設 99 同樣 exit 1、同樣訊息。`COVERAGE_MIN=50`：印出 `coverage 82.8% meets minimum 50%`，exit 0。`COVERAGE_MIN=80` 加 `-run XXX`（沒有任何測試，覆蓋率 0.0%）：exit 1。兩個 `.html`、`.out` 輸出在不達標時仍然產生（判斷在最後一步）。CI：`ci.yml` 的 job env 兩個平台都是 `COVERAGE_MIN: "80"`；run 48317826787 的 annotation：Linux `coverage 87.3% meets minimum 80%`，Windows `coverage 84.3% meets minimum 80%`。門檻真的會擋：run 48316192731 兩個 job 都因 `coverage 71.8% is below minimum 80%`（Linux）、`67.2%`（Windows）失敗，job 以 exit code 1 結束。README 的 Testing 一節有 `COVERAGE_MIN` 說明 |
| AC-9 | 通過 | 見下方「AC-9 測試」。測試涵蓋：Stop 返回當下 registry 為空、shell 已被 Kill 且 Wait 已返回、最後一行 `disconnected.` 日誌已寫出；handler 卡住時 Stop 約 0.23 秒返回（stopTimeout 200ms）、回傳 nil、寫出 `Warning: 1 SSH\|Telnet connection(s) did not finish within ...` 與 `server stopped.`；harness 的「Stop 後等 registry 清空」已改成 `assertSessionsGone` 直接斷言 |
| AC-1～6 | 沒有退步 | 本機 `scripts/coverage.sh` 產出 `coverage.out`、`coverage.html`，`sshd` 77.9%、`cmd/freesshd` `main` 有計入；CI 兩個平台通過，Linux 的 `TestAC7_CannotEscapeViaSymlink`、`TestSymlinkEscape` PASS（沒有略過）；Windows 的 `TestServiceLifecycle (2.92s)`、`TestServiceInstallAutoStart` PASS，service 覆蓋率 77.4%；`gofmt -l .` 沒有輸出；README 有 Testing |
| AC-7 | 沒有退步 | 本機全部測試（`go test -count=1 ./...`，16 個 package）通過：259 PASS／0 FAIL／5 SKIP（`TestAC6_ExecStdinPassthrough`、`TestAC7_CannotEscapeViaSymlink`、`TestSymlinkEscape`、`TestServiceLifecycle`、`TestServiceInstallAutoStart`，都是環境限制：沒有符號連結或服務管理員權限、Windows 沒有 stdin 傳遞）。原有 204 個測試仍然全部通過。CI Windows 唯一略過的是 `TestAC6_ExecStdinPassthrough`，Linux 沒有略過 |

CI 各平台覆蓋率（run 48317826787，補上 C-5／C-6 之後）：

| package | CI Linux | CI Windows |
|---|---|---|
| cmd/freesshd | 88.1 | 79.4 |
| internal/app | 100.0 | 95.9 |
| internal/platform | 77.1 | 62.9 |
| internal/service | 100.0 | 77.4 |
| internal/sshd | 78.4 | 78.4 |
| internal/telnetd | 98.2 | 98.6 |
| **總計** | **87.3** | **84.3** |

（其餘 package 與 D 節相同。）

### AC-9 測試（新增與修改的測試檔）

| 檔案 | 內容 |
|---|---|
| `internal/sshd/stop_test.go` | 記憶體內的假 shell（可設定忽略 Kill）和假 Platform。`TestStopWaitsForShellHandlers`：兩個 SSH shell session，Stop 返回後不輪詢就檢查：registry 為 0、兩個 shell 都被 Kill 且 `Wait` 已返回、日誌有 2 行 `alice disconnected.`、沒有 `Warning:`、有 `SSH server stopped.`、客戶端連線都已關閉。`TestStopWithoutConnectionsReturnsAtOnce`。`TestStopWaitsForHandshakeInProgress`（握手到一半的連線也被等）。`TestStopTimesOutWhenHandlerIsStuck`：`SetStopTimeout(200ms)`、shell 忽略 Kill，Stop 在 150ms～1s 之間返回、回傳 nil、日誌有 `Warning: 1 SSH connection(s) did not finish within`、有 `SSH server stopped.`、`Running()` 為 false；之後放開 shell，handler 自己結束，registry 歸零 |
| `internal/telnetd/stop_test.go` | 同樣四個情境（Telnet 版）：兩個 shell 加一個停在 login 提示的連線共 3 條，Stop 返回後 registry 為 0、兩個假 shell 都 `killed` 且 `waited`、3 行 `disconnected.`；`TestStopAfterRestartStillWaits`（Stop、Start、再 Stop 仍然會等）；卡住的情境用 `testPlatform.stuck` 讓 `stuckProc` 忽略 Kill |
| `internal/telnetd/telnetd_test.go` | `fakeProc` 加 `waited` 旗標；`testPlatform` 加 `stuck`；fixture 清理改為 Stop 之後直接斷言 registry 為空（移除輪詢等待） |
| `internal/acceptance/harness_test.go`、`ac10_telnet_test.go` | `waitSessionsGone`（輪詢最多 10 秒）改成 `assertSessionsGone`（Stop 之後直接斷言 registry 為空，不空就 `t.Errorf`） |

穩定性：`go test -count=100 -run TestStop ./internal/sshd ./internal/telnetd` 通過（sshd 30 秒、telnetd 46 秒）；`TestAC10_TelnetUsernameCaseInsensitive` 在 Windows 本機連跑 5 次（`-count=5`）通過，整個 acceptance package `-count=3` 通過（65 秒）。逾時測試只等 200ms，沒有任何測試等 10 秒。

### BUG-1（第 1 輪，已修正）：sshd 的 Stop 沒有等 shell 行程結束（FR-10 / AC-9）

- 重現：`go test -count=1 -run TestStopTimesOutWhenHandlerIsStuck ./internal/sshd`（在 `dfc743a` 上）。
- 預期：shell 忽略 Kill 時，Stop 約 200ms 後逾時返回並寫出 Warning。實際：Stop 在 533µs 返回，沒有 Warning；日誌是 `SSH alice disconnected.` 然後 `SSH server stopped.`。
- 原因：`internal/sshd/session.go` 的 `handleSession` 結尾只呼叫 `p.Kill()`，不等行程。`proc.Wait()` 只在 `pump` goroutine 裡，`serve` 的 `wg.Wait()` 不包含它，所以 `conns.Done()` 時 shell 可能還沒被 Wait。真正的 Windows 行程在 Kill 之後 Wait 不會立刻返回，TempDir 清理仍會競爭。telnetd 因為 `runShell` 本來就 `<-exited`，沒有這個問題。
- 修正：`fdbfa9c`：`startShell` 建立 `waited` channel，`pump` 在 `proc.Wait()` 返回後立刻 close，`handleSession` 在 Kill 之後 `<-waited`。
- 複測：已修正。同一輪中 developer 指出我的假 shell 本身有缺陷（stdin EOF 時會自己結束，等於沒卡住），我已改成 ignoreKill 時不因 stdin EOF 結束（`9899815`）。之後 4 個 sshd TestStop* 和 telnetd 的 TestStop* 都通過。

### 覆蓋率問題（CI，test cache；已修正）

- 現象：run 48316192731（`9899815`）所有測試都通過，但兩個 job 都因門檻失敗：Linux 71.8%、Windows 67.2%，比上一次（`5d219bd`）的 87.3%／84.1% 掉很多。掉分的是 `sshd` 78.0→61.4、`telnetd` 98.5→60.1、Windows 的 `service` 77.4→40.4。
- 排除：同一份程式碼（`9899815`）在我的 Windows 本機是 82.8%（sshd 77.9、telnetd 98.6），在 docker 的乾淨 Linux 副本用和 CI 相同的指令是 87.4%（sshd 78.6、telnetd 98.2、service 100、cmd 88.1）。沒有失敗、panic、逾時的測試。CI 上每個測試 binary 自己的覆蓋率（`8a7f3cc` 新增的 package results annotation）與 docker 逐一相同（cmd 34.2、acceptance 70.9、app 26.9、sshd 16.4、telnetd 16.9），表示沒有 binary 的資料遺失。
- 關鍵線索：CI 上 auth、config、hostkey、jailfs、logging、platform、policy、sessions、web、wildmat 全是 `(cached)`（setup-go 還原了 GOCACHE，每個 run 只要約 1.5 分鐘），docker 乾淨環境全都真的執行；CI 的 config 是 14.3%、docker 是 14.1%，表示 CI 用的是舊原始碼時的 cache。
- 修正：`4416af2`：`scripts/coverage.sh` 和 `coverage.ps1` 的 `go test` 一律加 `-count=1`（使用者後面傳入的 `-count` 仍可覆蓋）。run 48317826787：annotation 裡沒有任何 `(cached)`，Linux 87.3%、Windows 84.3%，sshd 78.4、telnetd 98.2／98.6、Windows service 77.4，與 `5d219bd` 一致。**這個修正有實證。**
- **機制未在本機重現（誠實說明）**：developer 的解釋是「`-coverpkg=./...` 下，cache 的結果重放舊原始碼產生的 profile，其中過時的 block（count 0）被算進分母」。我用 docker 的同一個 GOCACHE volume 先跑 `5d219bd`、再跑 `9899815` 嘗試重現，但第二次跑沒有任何 package 被 cache（可能是 `git archive` 檔案時間不同），結果是正常的 87.4%，所以沒有重現成功。結論是：「關掉 test cache 之後 CI 恢復正常」是事實；「具體是 cache 的 profile 哪裡不對」只是合理推測，沒有被獨立證實。
- 影響：CI 之後每次都完整執行全部測試，會比原本用 cache 時（約 1.5 分鐘）慢；我沒有量測新的總時間，run 48317826787 的測試 binary 本身最長的是 acceptance（Linux 約 17 秒、Windows 約 25 秒），遠低於 30 分鐘的 job timeout。`8a7f3cc` 的 package results annotation 建議保留，之後若再掉分可以直接比對。

### 風險與備註

- Stop 逾時後，還在跑的 handler 會繼續跑完（C-6 設計）。如果在舊 handler 還沒結束時同一個 Server 又 Start，`sync.WaitGroup` 的 Add 和 Wait 理論上有重用競爭（developer 也提到）。目前沒有測試涵蓋「逾時後立刻 Start」，實務上服務停止後不會立刻在同一個 Server 上重啟。
- `WaitHint`（service）：`service_windows_test.go` 已檢查 StopPending 帶 30000ms，並在 CI Windows 通過；實際 Stop 最壞約 20 秒的情況沒有端到端測試（要真的卡住 handler）。
- 門檻是各平台各自檢查：Windows 的覆蓋率（84.3%）比 Linux（87.3%）低，且依賴 runner 有系統管理員權限（`TestServiceLifecycle`）。沒有管理員權限時 Windows 會掉到約 82.8%（本機數字），仍高於 80%，但餘裕只有約 3 個百分點。

---

## D. 覆蓋率與 CI（coverage-requirements AC-1～7）

分支 `test/coverage-ci`（從 `chore/remove-legacy-cpp` 分出），驗收的 commit：`338a057`（分支 head，CI run 48312317543，兩個 job 都成功：https://github.com/phymach/freesshd/actions/runs/48312317543；覆蓋率表與上方的 `d34e4c7` run 48309464022 相同，Windows 的服務測試明列 `PASS TestServiceLifecycle (2.45s)`、`PASS TestServiceInstallAutoStart (0.01s)`）。本機環境：Windows 11、go1.27.4、**非系統管理員**。

總結：**AC-1～AC-7 全部通過**。沒有發現產品程式碼的 bug（補測試過程中沒有要求 developer 修產品行為）。補測試時發現並修掉的都是測試本身的問題，見「過程中的問題」。

| AC | 結果 | 驗證內容 |
|---|---|---|
| AC-1 | 通過 | 本機執行 `bash scripts/coverage.sh -count=1 -timeout 15m`：產出 `coverage.out`、`coverage.html`（兩者都被 `.gitignore` 忽略，`git status` 乾淨），印出每個 package 的覆蓋率與 `total: (statements) 82.7%`；`internal/sshd` 為 77.5%（> 0，表示驗收測試有計入） |
| AC-2 | 通過 | 合併後的 `go tool cover -func=coverage.out` 中，`cmd/freesshd/main.go` 的 `main` 為 100%（只有 ac11 建置的執行檔會跑到 `main`），`run` 100%、`dispatch` 95.6%；在 CI 上 Linux 為 88.1%、Windows 為 79.4% |
| AC-3 | 通過 | telnetd、service、cmd/freesshd 都有測試檔（見下方）；補測試前後覆蓋率表見下；最低 3 個 package（service、cmd/freesshd、app）加上 telnetd 都達到 70% 以上（service 的 Windows 數字需要系統管理員，見下方說明） |
| AC-4 | 通過（以 CI 為準） | 本機不是系統管理員，沒有設 `FREESSHD_SERVICE_TEST` 時 `TestServiceLifecycle`、`TestServiceInstallAutoStart` 為 SKIP（已實測）。CI Windows job 設 `FREESSHD_SERVICE_TEST=1` 且 runner 是系統管理員：service package 覆蓋率從 0.0% 升到 77.4%（本機無權限時是 38.7%，差的部分只有 install／start／stop／uninstall 實際呼叫服務管理員的路徑），CI 的「service tests (Windows)」annotation 明列 `PASS TestServiceLifecycle (2.45s)`、`PASS TestServiceInstallAutoStart (0.01s)`（run 48312317543），Windows 上唯一的略過是 `TestAC6_ExecStdinPassthrough`，兩個服務測試都沒有被略過；測試最後會確認服務已不存在、第二次 uninstall 會失敗，`t.Cleanup` 也會保證移除 |
| AC-5 | 通過 | run 48309464022：ubuntu-latest 與 windows-latest 都成功。Linux annotation：`--- PASS: TestAC7_CannotEscapeViaSymlink (0.03s)`、`--- PASS: TestSymlinkEscape (0.00s)`，Linux 沒有任何略過的測試；job summary 顯示 `Coverage (ubuntu-latest): 87.3%`、`Coverage (windows-latest): 84.1%`（我讀的是 run 頁面的 annotations，因為 API 額度用完） |
| AC-6 | 通過 | `README.md` 有 `## Testing`（測試分層、執行指令、覆蓋率腳本、`FREESSHD_SERVICE_TEST`、CI 說明）；`gofmt -l .` 沒有輸出；CI 也有 gofmt 步驟 |
| AC-7 | 通過 | 原有測試：本機 Windows 非系統管理員，原有 12 個 package 加 app 原有 2 個測試共 204 個 PASS／0 FAIL／3 SKIP（`TestAC6_ExecStdinPassthrough`、`TestAC7_CannotEscapeViaSymlink`、`TestSymlinkEscape`，與基準相同；符號連結測試在本機因沒有建立符號連結的權限而略過，在 CI 上 Linux 和 Windows 都實際執行並通過）。CI 兩個平台全部通過 |

### 補測試前後的覆蓋率（statements）

補測試前：developer 在 `8b5b0a1` 的 Windows 本機量測（`scripts/coverage.sh`），以及 CI 第一次成功的 run 48308983657（`80b83b9`，補測試前）。補測試後：我在 `d34e4c7` 的 Windows 本機量測（非系統管理員），以及 CI run 48309464022。

| package | 前：本機 Win | 後：本機 Win | 前：CI Linux | 後：CI Linux | 前：CI Win | 後：CI Win |
|---|---|---|---|---|---|---|
| cmd/freesshd | 47.7 | **79.4** | 48.1 | **88.1** | 48.1 | **79.4** |
| internal/app | 68.5 | **95.9** | 68.5 | **100.0** | 68.5 | **95.9** |
| internal/auth | 85.4 | 85.4 | 85.4 | 85.4 | 85.4 | 85.4 |
| internal/config | 94.1 | 94.4 | 94.4 | 94.6 | 94.1 | 94.4 |
| internal/hostkey | 78.3 | 81.7 | 78.3 | 81.7 | 78.3 | 81.7 |
| internal/jailfs | 82.4 | 82.4 | 84.3 | 84.3 | 86.3 | 86.3 |
| internal/logging | 86.4 | 86.4 | 87.7 | 87.7 | 86.4 | 86.4 |
| internal/platform | 62.4 | 62.9 | 78.0 | 78.0 | 61.2 | 62.9 |
| internal/policy | 100 | 100 | 100 | 100 | 100 | 100 |
| internal/service | 0.0 | 38.7（無管理員權限） | 0.0 | **100.0**（只有 service_other.go） | 0.0 | **77.4** |
| internal/sessions | 98.2 | 98.2 | 98.2 | 98.2 | 98.2 | 98.2 |
| internal/sshd | 77.4 | 77.5 | 77.9 | 78.0 | 77.9 | 78.0 |
| internal/telnetd | 68.5 | **98.5** | 67.4 | **98.5** | 68.1 | **98.5** |
| internal/web | 81.8 | 90.5 | 81.8 | 90.5 | 81.8 | 90.5 |
| internal/wildmat | 100 | 100 | 100 | 100 | 100 | 100 |
| **總計** | 73.8 | **82.7** | 77.3 | **87.3** | 73.6 | **84.1** |

說明：
- 最低 3 個（不含 platform 的 Windows API 包裝）：service、cmd/freesshd、app；lead 另外要求 telnetd 也補到 70% 以上。四個在 CI 上兩個平台都超過 70%。本機沒有系統管理員權限時 service 只有 38.7%，因為 `install`／`start`／`stop`／`uninstall` 需要真的操作服務管理員；它們由 `TestServiceLifecycle` 在 CI 的 Windows job 覆蓋。
- web、hostkey 的提升是副作用：cmd 的測試呼叫了 `web passwd`、`keygen`。
- platform 仍然是 62.9%（Windows），多數是 ConPTY、`LogonUser`、`CreateProcessAsUser` 等 Windows API 呼叫，按 FR-4 不要求。Linux 上 78.0%。
- cmd/freesshd 在 Windows 本機只有 79.4%，Linux CI 為 88.1%：Linux 多了 `main_unix_test.go`，它用對自己送 SIGHUP／SIGTERM 的方式測試 `runForeground` 的重新載入與停止，Windows 行程無法對自己送訊號。Windows 上 `runForeground` 由 ac11 實際執行的二進位檔涵蓋一部分（29.6%）。

### 新增的測試檔

| 檔案 | 內容 |
|---|---|
| `internal/telnetd/telnetd_test.go` | 協定層：IAC 解碼（WILL／WONT／DO／DONT、IAC IAC → 0xFF、子協商、NAWS 視窗大小、CR LF／CR NUL）、`iacWriter`、`readLine`（echo、退格、長度上限 256）、`bannerText`（檔案或文字、CRLF）、`remoteIP`、`idleConn`（逾時、有活動就不關、逾時 0 不關）。伺服器：Start／Stop／重啟、port 被占用、錯誤位址、Stop 關閉所有連線（含已登入、shell 被 kill）、登入四種結果（成功、錯誤密碼三次後斷線、未知使用者、僅公鑰使用者、無 Shell 權限、NT 使用者含 token）的提示與日誌、最大連線數、主機限制（拒絕與允許清單）、閒置逾時（提示字元與 shell 中）、shell 工作階段（輸出 0xFF 加倍、輸入 IAC IAC、視窗縮放、shell 結束後關連線並寫日誌、shell 啟動失敗、`ErrFellBack` 警告、工作目錄）、4 個並行連線。用記憶體內的假 shell（`platform.Process` 的測試實作），不需要真的 shell；port 0；最長的測試約 3 秒 |
| `internal/service/service_test.go`、`service_other_test.go` | `Name`；非 Windows 的每個操作回傳 `ErrUnsupported`、`IsService` 為 false |
| `internal/service/service_windows_test.go` | `handler.Execute` 以 channel 驅動（StartPending→Running、Interrogate、ParamChange 重新載入成功與失敗並寫日誌、Stop、Shutdown、request channel 關閉、設定檔無效時回傳服務專屬錯誤碼 1）；`Run` 在非服務環境下回傳錯誤；對不存在的服務 start／stop／uninstall 都失敗；install 失敗不留下服務；`TestServiceLifecycle`（需要 `FREESSHD_SERVICE_TEST=1` 與系統管理員：建置、install、重複 install 被拒、start 輪詢到 Running（最多 30 秒）、連到服務確認有 SSH banner、stop 後 port 關閉、再 start、uninstall 後服務消失）；`TestServiceInstallAutoStart`（手動／自動啟動類型） |
| `cmd/freesshd/main_test.go` | 每個子命令的表格測試：29 個用法錯誤情境（結束碼 2 與用法文字）、`keygen`（ed25519／rsa／ecdsa、插槽、無效大小）、`-KeyGen`（及 `/KeyGen`、大小寫）、`user add/list/del/passwd`（三種驗證方式、重複、大小寫、NT 使用者不能設密碼）、密碼輸入（CRLF、無換行、空白）、`web passwd`（bcrypt 驗證）、`config check`（OK、缺金鑰、損毀金鑰、無效值、缺檔、備註訊息）、`run` 沒有任何伺服器、設定無效、web port 被占用的警告 |
| `cmd/freesshd/main_unix_test.go` | （非 Windows）`runForeground` 的 SIGHUP 重新載入（成功與失敗）與 SIGTERM 停止；`service` 子命令在非 Windows 上回報不支援 |
| `internal/app/app_run_test.go` | `LoadConfig`（既有、缺檔建立預設、目錄不存在、路徑是目錄）、`Start`／`Stop`（旗標、第一個錯誤但其他照常啟動）、`StartServer`／`StopServer`、`Reload`（成功、INI 損毀時保留原設定、缺檔）、`Status`（含連線數）、`webAPI` 轉接 |

新增測試共 102 個頂層測試（不含子測試），本機 Windows 非管理員：100 PASS、2 SKIP（兩個服務整合測試）。

### 過程中的問題（都是測試或 CI 本身，不是產品 bug）

- 我的 `telnetd_test.go` 第一版有兩個問題：一個預期值寫錯（退格測試），以及測試結束時 `t.TempDir()` 清理和仍在寫日誌檔的連線 goroutine 競爭（偶發「directory is not empty」，8 個程序同時壓測才重現）。已改成 fixture 清理時等到 session registry 清空；`app_run_test.go` 也用同樣方式處理。修正後 8 個程序並行 ×3 輪沒有再失敗。
- developer 在 CI 的 Windows runner 上發現兩個既有驗收測試的問題並修正（commit 80b83b9）：`TestAC7_ActionLogs` 因為 runner 的 TEMP 是 8.3 短路徑而比對失敗；`TestAC10_TelnetUsernameCaseInsensitive` 因為 `Stop()` 不等待 shell 結束，TempDir 清理失敗。
- 我用輪詢 GitHub API 把這台機器的未驗證額度（每小時 60 次）用完了；之後改讀 run 頁面的 annotations，結果和 API 一致。

### 已知限制與風險

- ~~**`sshd` 與 `telnetd` 的 `Stop()` 會關閉所有連線，但不等待連線處理 goroutine 結束**（例如 shell 的 kill／Wait 與最後一行日誌）。Stop 回傳後仍可能有尾端工作，測試因此要自己等 session registry 清空。lead 決定記錄為已知限制，是否加上有時限的等待由使用者之後決定。（對應 developer 提的 option (b)）~~ **已解決**（coverage-requirements FR-10，見 E 節）：Stop 現在最多等 10 秒，等到連線 handler 結束；harness 與 telnetd fixture 的「等 registry 清空」權宜作法已移除。
- Windows 的 service 覆蓋率取決於有沒有系統管理員權限：本機一般使用者只有 38.7%，CI 的 Windows job 是 77.4%。`Install()`／`Uninstall()`／`Start()`／`Stop()` 四個匯出的包裝函式（各一行）沒有被測，因為直接呼叫會動到真正的 `FreeSSHDService`。
- telnetd 單元測試用的是假 shell，真正的 ConPTY／pty 路徑只由 ac10 驗收測試涵蓋（Windows 與 Linux 都有跑）。
- Windows 上 `runForeground` 的訊號處理沒有在程序內測試（行程無法對自己送訊號），只有 Linux CI 涵蓋重新載入與停止。
- `platform` 在 Windows 上只有 62.9%（`LogonUser`、`CreateProcessAsUser`、ConPTY 的錯誤路徑），沒有 Windows 網域帳號的環境無法再往上補。
- ~~覆蓋率不設門檻（Q1），所以 CI 不會因為覆蓋率下降而失敗。~~ 已改為 80% 門檻（FR-9，見 E 節）。
- 符號連結測試在本機一般使用者的 Windows 上仍然略過；真正的覆蓋來自 CI（Linux 與 Windows runner）。

---

## A. 清理驗收（cleanup-requirements AC-1～7）

驗收對象：`origin/chore/remove-legacy-cpp` = 14acb43（本機 HEAD 相同）。tag `legacy-cpp` = f947716（annotated），指向 703d2f1。工作目錄是 repo 根目錄，go1.27.4。

總結：**AC-1～AC-7 全部通過**。AC-7 的 PR 由使用者手動開，這裡只確認分支已推送、master 沒變。

| AC | 結果 | 驗證內容 |
|---|---|---|
| AC-1 | 通過 | `git show legacy-cpp:wildmat.cpp` 成功；`git ls-remote --tags origin legacy-cpp` 回傳 `f9477164… refs/tags/legacy-cpp`（`^{}` 指向 703d2f1，含 C++ 原始碼、`go/`、`docs/`）；tag 類型是 `tag`（annotated），tagger 是 noreply 地址 |
| AC-2 | 通過 | 根目錄（排除 `.git`）只有 `License.txt`、`README.md`、`cmd/`、`docs/`、`go.mod`、`go.sum`、`internal/`；`images/`、`go/` 都不存在；沒有任何 `.cpp`／`.h` 等原版檔案。（repo 沒有 `.gitignore`，原本就沒有） |
| AC-3 | 通過 | README 有 `legacy-cpp` 的 GitHub 連結、「保存原始碼」動機與「與原作者無關」聲明，也有建置（Build）與執行（Run）說明；`go/README.md` 不存在 |
| AC-4 | 通過 | `docs/*.md` 與 `README.md` 的相對連結全部指向存在的檔案（唯一的命中 `../xxx.cpp` 是 cleanup-design.md 第 41 行反引號內的範例文字，不是連結）；`docs/requirements.md`、`docs/design.md` 的 `.cpp` 連結都是 `blob/legacy-cpp/`；requirements.md 第 6 節已加「已由 cleanup-requirements.md 取代」，Q4 已加註攤平。`docs/` 裡指向 `go/` 的只剩 cleanup 文件本身描述攤平動作的敘述（屬歷史紀錄性質） |
| AC-5 | 通過 | `internal/` 底下 4 個含 `.cpp` 的檔案（ac02_wildmat_test.go、ac09_log_test.go、logging/logger.go、wildmat/wildmat.go），第一次出現的那一行都帶有 `legacy-cpp` |
| AC-6 | 通過 | module 是 `github.com/phymach/freesshd`。`GOOS=windows go build ./...`、`GOOS=linux go build ./...`、`go vet ./...`、`GOOS=linux go vet ./...` 都成功；`go test -count=1 ./...` 全部 13 個 package ok，204 PASS / 0 FAIL / 3 SKIP，與刪除前相同。`git diff -M legacy-cpp HEAD -- go cmd internal go.mod go.sum`：72 個檔案 rename（`go/cmd`→`cmd`、`go/internal`→`internal`、`go/go.mod`→`go.mod`），扣掉 import／module 路徑與註解之後沒有任何其他變動（逐行檢查）；`go/README.md` 刪除，內容已併入根目錄 README；go.sum 內容不變 |
| AC-7 | 通過 | `origin/chore/remove-legacy-cpp` 存在，= 14acb43；`origin/master` 仍是 f84d320，本機 master 也是 f84d320。PR 尚未開（使用者手動：https://github.com/phymach/freesshd/pull/new/chore/remove-legacy-cpp ，base master） |

額外驗證（lead 要求）：
- `git log origin/master..origin/chore/remove-legacy-cpp --format='%ae %ce'`：6 個 commit 的 author／committer 全是 `2820787+phymach@users.noreply.github.com`，輸出中沒有 `phymach@gmail.com`。commit message 內文、tag 內容也都沒有 gmail 位址。

其他觀察：
- 攤平後 `gofmt -l .` 仍會列出 3 個既有檔案（ac12_14_web_test.go、nfr_test.go、logger.go），不是這次新增的（developer 已說明）。
- `docs/test-report.md` 在驗收時還未追蹤，等 developer commit。
- 清理文件（cleanup-design.md、cleanup-requirements.md）本身為了列出「要刪除的檔案」，仍以純文字提到 `wildmat.cpp` 等檔名，沒有加連結。這些是描述刪除動作的文字，我判斷不違反 FR-5（FR-5 針對原版說明文件），如果 lead 認為需要，再補。

---

## B. Go 版第 2 輪結果（BUG-1 複測）

分支 `feat/go-port`，commit 4c941ab（含 e5360a8 的 telnetd 修正）。

- `GOOS=windows go build ./...`、`GOOS=linux go build ./...`、`go vet ./...`、`GOOS=linux go vet ./...`：全部通過。
- `go test -count=1 -v ./...`：通過 204 / 失敗 0 / 略過 3；連續完整跑 3 次，都沒有失敗。
- BUG-1：**已修正**（`TestAC10_TelnetLoginSuccess` 0.6 秒通過，AC-10 全部 8 個測試通過）。
- AC-1～AC-15：全部通過。

注意：第 2 輪第一次完整跑時，`TestAC11_ServerAutoGeneratesHostKey` 曾被 go test 的預設 10 分鐘逾時殺掉（輸出為「ran too long (11m0s)」，但總耗時顯示 3896 秒，與實際牆鐘時間不符，疑似機器休眠）。之後單獨重複跑 TestAC11 五次，以及完整套件再跑 3 次，都沒有重現。目前判斷是環境因素，不是 bug；若以後再出現，要檢查 `sshd.Start` 自動產生金鑰的流程。

---

## C. Go 版第 1 輪結果（保留）

## 總結

`go test -count=1 -v ./...`：通過 203 / 失敗 1 / 略過 3（略過原因見「其他風險」）。

| 指令 | 結果 |
|---|---|
| `GOOS=windows go build ./...` | 通過 |
| `GOOS=linux go build ./...` | 通過 |
| `go vet ./...` | 通過 |
| `go test ./...` | 失敗：`TestAC10_TelnetLoginSuccess`（BUG-1） |

第一次跑出 4 個失敗，其中 3 個是測試檔本身的問題，我已修正測試檔（沒有動產品程式碼）。

## 逐條驗收標準

| AC | FR | 結果 | 說明 |
|---|---|---|---|
| AC-1 | FR-1,2,4 | 通過 | TestAC1_* 全過（INI 讀寫、Password struct 編碼、HostRestrictions 編碼、未知鍵保留、[Web admin]） |
| AC-2 | FR-9 | 通過 | TestAC2_* 全過 |
| AC-3 | FR-10,11,13 | 通過 | TestAC3_* 全過（NT 使用者在非 Windows 的拒絕、Windows 上以 Fake 平台驗證） |
| AC-4 | FR-12,10 | 通過 | TestAC4_* 全過 |
| AC-5 | FR-7 | 通過 | TestAC5_* 全過；TestFR5_StopClosesLiveSessions 修測試後通過 |
| AC-6 | FR-14 | 通過 | exec echo、Shell=0 的拒絕訊息、PTY 互動 shell 都通過 |
| AC-7 | FR-15 | 通過 | SFTP、SCP、`..` 跳脫、SFTP=0 全過；符號連結測試因權限被略過（見風險） |
| AC-8 | FR-16,17 | 通過 | TestAC8_* 全過 |
| AC-9 | FR-22 | 通過 | TestAC9_* 全過 |
| AC-10 | FR-20,21 | **部分失敗** | 密碼錯誤、Auth=2 被拒、未知使用者、無 Shell 權限、最大連線數、Banner 都通過；登入成功後 shell 結束，連線沒有關閉（BUG-1） |
| AC-11 | FR-6,26 | 通過 | 修測試後通過；CLI keygen、config check、自動產生金鑰都通過 |
| AC-12 | FR-28,29 | 通過 | 401、403、空 hash 全拒絕、前端含各分頁與 CSRF header |
| AC-13 | FR-30,31 | 通過 | 修改逾時後 INI 更新且新連線套用；port 70000 / -1 回 400 且 INI 不變 |
| AC-14 | FR-30 | 通過 | 線上連線列表與強制斷線 |
| AC-15 | NFR-1 | **未通過** | 兩個平台 build 與 vet 都通過，但 `go test ./...` 還有 1 個失敗（BUG-1） |

## 修正單

### BUG-1：Telnet 使用者在 shell 結束後，連線沒有被關閉，也沒有寫 disconnect 日誌（FR-20/21、AC-10）

- 重現：
  ```
  cd /c/workspace/freesshd
  export PATH=/c/Users/PHYMACH/sdk/go/bin:$PATH GOTOOLCHAIN=local
  go test -count=1 ./internal/acceptance -run TestAC10_TelnetLoginSuccess -v
  ```
  手動重現：開啟 Telnet、以 `alice`／正確密碼登入，在提示字元輸入 `exit`。
- 預期：cmd.exe 結束後，伺服器關閉連線，並寫日誌 `TELNET alice disconnected.`，session registry 清空。
- 實際（約 16 秒後逾時）：
  ```
  ac10_telnet_test.go:171: connection not closed after shell exit
  ac10_telnet_test.go:173: log never contained "TELNET alice disconnected."; log:
      Telnet server started. / TELNET connection attempt. / TELNET alice successfully logged on using password.
  ```
- 相關檔案：`internal/telnetd/conn.go` 的 `runShell`（約第 218–262 行）。
- 原因（已讀程式碼確認）：`runShell` 只等「stdin 複製」或「stdout 複製」其中一個結束（`<-done`），沒有監看行程本身是否結束。ConPTY 的輸出管道，要等 `proc.Wait()` 內的 `onExit` 呼叫 `ClosePseudoConsole` 之後才會得到 EOF（見 `internal/platform/conpty_windows.go` 第 89–94 行）。而 `Wait()` 在 `<-done` 之後才被呼叫，形成死結。SSH 那邊（`internal/sshd/session.go` 第 230 行）是先呼叫 `proc.Wait()`，所以沒有這個問題。
- 建議修法：在 `runShell` 多開一個 goroutine 呼叫 `proc.Wait()`，結束時也送一個訊號給 `done`（channel buffer 要改成 3）；收到訊號後再 `conn.Close()`、`proc.Kill()`。可以仿照 session.go：行程結束後最多再等 stdout 排空 3 秒，才關閉連線，避免截掉最後的輸出。

## 本輪我修正的測試檔問題（不是產品 bug）

- `ac11_keygen_test.go`：`TestAC11_GenerateLoadDescribe` 把 `FingerprintLegacyMD5` 的結果用 `got[4:]` 切掉前 4 個字元，但新版 x/crypto 已經不加 `MD5:` 前綴。改成 `strings.TrimPrefix(got, "MD5:")`。
- `ac05_06_conn_shell_test.go`：`TestFR5_StopClosesLiveSessions` 在 `Stop()` 之後立刻檢查 registry，但連線的 goroutine 是非同步移除項目。改成 `waitFor` 等待。
- `ac07_sftp_test.go`：`TestAC7_SCPUploadAndDownload` 預期 scp 下載標頭是 `C0644`，但 Windows 檔案系統回報 `0666`。改成只比對 `C0[0-7]{3} 10 up.txt`。

## 其他風險

- 3 個測試被略過：`TestAC6_ExecStdinPassthrough`（用 `cat`，Windows 沒有）、`TestAC7_CannotEscapeViaSymlink`、`TestSymlinkEscape`（Windows 上沒有建立符號連結的權限）。FR-15 / NFR-2 的符號連結防護在這台 Windows 機器沒有被實際執行。建議之後在 Linux 上（例如 Docker 或 CI）補跑一次。
- `internal/telnetd`、`internal/service`、`cmd/freesshd` 沒有各自的單元測試，只靠 acceptance 測試涵蓋。
- `gofmt -l` 會列出既有的檔案（developer 已知）。
- `service install/start/stop` 與 `service_windows.go` 沒有實際在 Windows 服務管理員中驗證過（需要系統管理員權限）。
