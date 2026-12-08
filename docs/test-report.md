# 測試報告：freeSSHd Go 版移植與 C++ 清理

本報告分三部分：(A) 清理驗收（cleanup-requirements AC-1～7）；(B) Go 版第 2 輪（BUG-1 複測，requirements AC-1～15）；(C) Go 版第 1 輪。
注意：A 之外各節中的檔案路徑，在攤平（cleanup FR-8）之前是 `go/...`，現在一律是 repo 根目錄的相對路徑。

環境：Windows 11、go1.27.4（`C:\Users\PHYMACH\sdk\go\bin\go.exe`，`GOTOOLCHAIN=local`）、分支 `feat/go-port`（commit 077102c 加未提交的測試修正）、go.mod 為 go 1.26.0。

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
