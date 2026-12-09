# design.md 修訂紀錄

本檔記錄 design.md、cleanup-design.md 和 coverage-design.md 定稿後的修正。內容與這些文件衝突時，以本檔為準。

## C-1（2026-12-08）port 0 的合法性
- `Config.Validate`：各個 ListenPort 的合法範圍改成 **0–65535**。0 表示由作業系統指定 port，用於測試（NFR-5）。負數或大於 65535 仍然不合法，回 400（AC-13 改用 70000 或 -1 驗證）。
- 原因：Validate 只允許 1–65535 時，透過 `Store.Update` 的流程（自動產生金鑰後寫回 INI、Web 修改設定）就無法用 port 0 測試。

## C-2（2026-12-08）localhost 判定拆開
- 移除 `policy.IsLocalhost`，改成兩個函式：
  - `IsLocalhostForLocalForward(h) bool`：h ∈ {"127.0.0.1", "localhost"}
  - `IsLocalhostForRemoteForward(h) bool`：h ∈ {"127.0.0.1", "localhost", ""}
- `LocalForward` 呼叫前者，`RemoteForward` 呼叫後者。本地轉發的目的主機為空字串時，視為不是 localhost。

## C-3（2026-12-08）Go 版本提高到 1.26
- `go.mod` 的 `go` 指令改成 **1.26.0**（取代 §2 的「go 1.22」）。
- 原因：§2 規定 x/crypto 取最新版。最新的 x/crypto v0.60.0、x/sys v0.50.0、x/term v0.48.0 都要求 go 1.26.0，pkg/sftp v1.13.13 要求 1.25.0。
- requirements.md 的 NFR-3 同步改成 Go 1.26 以上。
- 開發環境的工具鏈是 go1.27.4，安裝在 `C:\Users\PHYMACH\sdk\go\bin\go.exe`，沒有改系統 PATH。

## C-4（2026-12-08）攤平 `go/` 到 repo 根目錄（對應 cleanup-requirements FR-8）

design.md §2 的「全部新增於 `go/`」與 module 路徑 `github.com/phymach/freesshd/go` 都改成下面的作法。design.md 內文的 `go/...` 路徑一律改成 repo 根目錄的相對路徑。

在 `chore/remove-legacy-cpp` 分支上，接在既有的刪檔 commit 之後，另開一個 commit：
1. `git mv go/go.mod go/go.sum go/cmd go/internal .`。`go/` 底下其他被追蹤的檔案，除了 README.md 之外，也一樣搬到根目錄。如果有清單外的檔案，先回報 team lead。
2. 合併 README：根目錄 `README.md` = `go/README.md` 的內容，加上現有根目錄 README 的「原版 C++ 原始碼」一節。合併完執行 `git rm go/README.md`，README 裡的連結和路徑要改成以根目錄為準。
3. `go.mod` 的 module 改成 `github.com/phymach/freesshd`。在所有 `.go` 檔中，把 import 前綴 `github.com/phymach/freesshd/go/` 換成 `github.com/phymach/freesshd/`。字串裡如果有其他 module 路徑，例如 ldflags 或測試裡的 `go run`、`go build` 路徑，也要一起改。
4. 測試中寫死 `go/` 相對路徑的地方要改。例如 ac11 CLI 測試會 build `./cmd/freesshd`，要確認工作目錄正確。
5. docs：
   - cleanup-design.md 的 §2、§3.1 中的 `go/` 路徑改成根目錄路徑。
   - design.md 的 §2 標題和 `go.mod` 那一行改成根目錄與新 module。
   - requirements.md 第 1 節的「`go/` 子目錄」、Q4 不改，保留當時的決定，但在 Q4 加註「已依 cleanup-requirements FR-8 攤平」。
6. 執行 `gofmt -l .`，確認這次沒有新增格式問題（既有的不用處理），再跑 build（windows/linux）、vet、test。
7. commit message：`refactor: move Go module from go/ to repo root`。

注意事項：
- 只能用 `git mv`，不要用刪除再新增的方式，以保留 rename 偵測。
- 不要改任何程式邏輯。
- 根目錄的 `.gitignore`，如果原本在 `go/` 裡，也要一起搬。

## C-5（2026-12-09）覆蓋率門檻 80%（對應 coverage-requirements FR-9）

1. `scripts/coverage.sh`：算出總覆蓋率後，如果 `${COVERAGE_MIN:-}` 不是空的，就用 awk 比較浮點數。總覆蓋率小於門檻時，把 `coverage X% is below minimum Y%` 印到 stderr，並 `exit 1`。腳本的其他輸出（各 package、HTML）照常產生，判斷放在最後一步，讓 artifact 仍然可以上傳。
2. `scripts/coverage.ps1`：行為相同，讀 `$env:COVERAGE_MIN`，未達門檻時 `exit 1`。
3. `.github/workflows/ci.yml`：在 job 的 `env` 加上 `COVERAGE_MIN: "80"`。coverage 步驟失敗時，job summary 和 artifact 步驟仍然要執行，用 `if: always()`。job summary 除了總覆蓋率，也要顯示門檻。
4. README 的 Testing 一節補上 `COVERAGE_MIN` 的說明。

## C-6（2026-12-09）Stop 等待連線 handler，上限 10 秒（對應 coverage-requirements FR-10）

sshd 和 telnetd 的作法相同，以 sshd 為例：

```go
// server.go
var stopTimeout = 10 * time.Second // 測試可以覆寫（export_test.go）

type Server struct {
    ...
    conns sync.WaitGroup // 每個 serve goroutine 對應一個計數
}
```

- `conn.go` 的 `admit`：在 `go s.serve(...)` **之前**呼叫 `s.conns.Add(1)`。`serve` 開頭寫 `defer s.conns.Done()`，而且這個 defer 必須是**最外層**，也就是最後才執行。這樣才能保證 `Sessions.Remove`、shell 行程的 Wait、日誌都已經完成，才把計數減一。被 admit 拒絕的連線，例如超過連線數或主機限制，如果沒有開 goroutine，就不要 Add。
- `Stop()` 的順序：
  1. `ln.Close()`
  2. `<-done`（accept loop 已經結束，不會再有新的 Add）
  3. `Sessions.CloseAll(Protocol)`
  4. 等待 handler 結束：
     ```go
     ch := make(chan struct{})
     go func() { s.conns.Wait(); close(ch) }()
     select {
     case <-ch:
     case <-time.After(stopTimeout):
         s.d.Log.Write(fmt.Sprintf("Warning: %d SSH connection(s) did not finish within %d seconds.", s.d.Sessions.Count(Protocol), int(stopTimeout/time.Second)))
     }
     ```
     如果 `Sessions` 沒有 `Count(protocol)`，就新增一個，或改用 List 再過濾。逾時時把秒數印成 0 沒關係，測試只檢查前綴 `Warning:` 和 `did not finish`。
  5. 寫 `SSH server stopped.` 日誌，回傳 `ln.Close()` 的 err。
- 逾時之後，還沒結束的 goroutine 會繼續跑完，不另外處理。同一個 Server 之後再 Start，WaitGroup 仍然可以繼續使用，因為 Add 都發生在新的 accept loop 裡。
- telnetd：日誌用 `Telnet`，其餘相同。
- service（`service_windows.go`）：收到 Stop 或 Shutdown 時，改送 `svc.Status{State: svc.StopPending, WaitHint: 30000}`（毫秒）。app.Stop 會先後停止 SSH 和 Telnet，最壞情況大約 20 秒，再加上 Web 關閉的時間。更新 service_windows_test 中對 StopPending 的斷言，必要時也檢查 WaitHint。
- 測試：
  - 驗收測試 harness：把 cleanup 時「Stop 後等 registry 清空，最多 10 秒」的權宜作法移除，改成在 Stop 之後**直接斷言** registry 是空的。
  - sshd 和 telnetd 單元測試：
    - (a) 有一條連線正在跑 Fake shell 時呼叫 Stop，返回後 registry 是空的，Fake shell 也已經被 Wait。
    - (b) `stopTimeout` 設成 200ms，讓 Fake shell 忽略 kill，模擬 handler 卡住。Stop 要在 1 秒內返回，日誌要有 Warning。測試結束前要放開卡住的 shell，避免 goroutine 洩漏。
  - Windows 上的 TestAC10_TelnetUsernameCaseInsensitive，在移除 harness 等待後仍然要穩定，連跑 5 次都要通過。
