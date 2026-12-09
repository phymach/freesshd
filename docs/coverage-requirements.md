# 測試覆蓋率與 CI：需求文件

> 狀態：已定稿（2026-12-09）。同日修訂：使用者決定 Q1 門檻為 80%（FR-9），並要求 Stop 改成最多等待 10 秒（FR-10）。

## 1. 背景與目標

Go 版的單元測試和驗收測試都已經通過（見 [test-report.md](test-report.md)），但目前有以下缺口：

- 從來沒量過覆蓋率。
- telnetd、service、cmd/freesshd 沒有自己的單元測試。
- Windows 服務的安裝、啟動、停止從來沒有實際驗證過。
- 符號連結防護的測試在 Windows 上被略過，Linux 上沒有跑過。
- 沒有 CI。

目標：讓覆蓋率可以量測、可以重現；補上缺口的測試；建立 Linux 和 Windows 兩個平台的 CI。

## 2. 使用情境

- U1：開發者在本機執行一行指令，就能得到總覆蓋率和 HTML 報告。
- U2：每次 push 或開 PR，GitHub Actions 會在 Linux 和 Windows 上跑 vet、測試和覆蓋率，並在 job summary 顯示總覆蓋率。
- U3：維護者可以從報告看出哪些 package 和函式沒有被測到。
- U4：覆蓋率掉到 80% 以下時，CI 會失敗，PR 無法在沒注意到的情況下被合併。
- U5：管理員停止服務或伺服器時，使用者的 shell 行程已經結束，才會回報「已停止」，不會留下孤兒行程，也不會有檔案還被佔用。

## 3. 功能需求

- **FR-1** 覆蓋率量測要把驗收測試觸及的跨 package 程式碼也算進去（`-coverpkg=./...`）。
- **FR-2** `cmd/freesshd`（ac11 用子程序執行的部分）的覆蓋率也要能收集，並和 FR-1 的結果合併。
- **FR-3** 提供跨平台的量測腳本，產出 `coverage.out`、`coverage.html`，並輸出總覆蓋率。產出的檔案不要提交到 git。
- **FR-4** 補單元測試：`internal/telnetd`、`internal/service`、`cmd/freesshd` 各自要有 `_test.go`。另外，第一次量測後總覆蓋率最低的 3 個 package（不含 platform 的 Windows 專屬 API 呼叫），要補到 70% 以上；做不到的話，要在報告中說明原因。
- **FR-5** Windows 服務的整合測試：實際執行 install、start、stop、uninstall。這個測試需要系統管理員權限，只有在環境變數 `FREESSHD_SERVICE_TEST=1` 時才執行，否則略過。
- **FR-6** GitHub Actions CI：
  - 在 ubuntu-latest 和 windows-latest 上執行 gofmt 檢查、vet、`go test`（含覆蓋率）。
  - Windows job 開啟 FR-5 的服務測試。
  - 把覆蓋率上傳成 artifact，並把總覆蓋率寫進 job summary。
- **FR-7** README 加一節 Testing，說明測試結構、執行方式、覆蓋率指令，以及 `FREESSHD_SERVICE_TEST`。
- **FR-8** 修正 `gofmt -l` 列出的 3 個既有檔案，只改格式。
- **FR-9** 覆蓋率門檻：
  - 量測腳本讀取環境變數 `COVERAGE_MIN`（百分比，例如 `80`）。有設定，而且總覆蓋率低於這個值時，印出 `coverage X% is below minimum Y%` 並以非 0 結束。沒設定時不檢查。
  - CI 的 Linux 和 Windows job 都設定 `COVERAGE_MIN=80`，兩個平台各自檢查自己的總覆蓋率。
- **FR-10** 伺服器停止時等待連線結束：
  - `sshd.Server.Stop()` 和 `telnetd.Server.Stop()` 在關閉 listener、關閉所有連線之後，要等所有連線 handler 結束。shell 行程要已經結束，session 也要已經從 registry 移除。等待上限是 10 秒。
  - 超過 10 秒還沒結束時，寫一行日誌 `Warning: <N> <SSH|Telnet> connection(s) did not finish within 10 seconds.`，然後照常回報 stopped 並返回。返回值和沒有逾時時相同，不回傳錯誤。
  - Windows 服務停止時，回報給 SCM 的 StopPending WaitHint 要能涵蓋這段等待時間，SCM 才不會判定服務無回應。

## 4. 非功能需求

- **NFR-1** 除了 FR-10 以外，不改產品行為。補測試時如果發現 bug，照一般流程修，並記錄到 test-report。
- **NFR-2** 新增的測試要能穩定重現：不依賴固定 port，不 sleep 等待超過 5 秒，不需要網際網路。FR-10 逾時路徑的測試，要把等待上限調短（例如 200ms），不可以真的等 10 秒。
- **NFR-3** 走 feature branch `test/coverage-ci`，從 `chore/remove-legacy-cpp` 分出，推送後由使用者手動開 PR。不推 master。git email 使用 repo 本機設定的 noreply 地址。

## 5. 驗收標準

| AC | 對應 | 條件 |
|---|---|---|
| AC-1 | FR-1,3 | 在 Windows 上執行量測腳本，產出 `coverage.out` 和 `coverage.html`，並印出總覆蓋率；`internal/sshd` 的覆蓋率大於 0，表示驗收測試有計入 |
| AC-2 | FR-2 | 合併後的報告中，`cmd/freesshd/main.go` 的覆蓋率大於 0 |
| AC-3 | FR-4 | telnetd、service、cmd 都有測試檔；報告中列出補測試前後各 package 的覆蓋率；最低 3 個 package 達到 70% 以上，或有說明原因 |
| AC-4 | FR-5 | 以系統管理員身分加上 `FREESSHD_SERVICE_TEST=1` 時，測試通過，跑完後服務已移除；沒設定時測試被略過 |
| AC-5 | FR-6 | `test/coverage-ci` 推送後，CI 在 Linux 和 Windows 上都通過；Linux 上的符號連結測試確實有執行並通過，沒有被略過；job summary 顯示總覆蓋率 |
| AC-6 | FR-7,8 | README 有 Testing 一節；`gofmt -l .` 沒有輸出 |
| AC-7 | NFR-1 | 原有的 204 個測試仍然全部通過 |
| AC-8 | FR-9 | 本機設定 `COVERAGE_MIN=99` 執行腳本時，以非 0 結束並印出 below minimum；設定 `COVERAGE_MIN=50` 時以 0 結束；CI 兩個 job 都設定 80 而且通過；README 有說明 `COVERAGE_MIN` |
| AC-9 | FR-10 | SSH 和 Telnet 各有一條連線正在執行 shell 時呼叫 Stop，Stop 返回當下 registry 已經是空的，shell 行程也已經結束；handler 卡住時，Stop 在上限加上合理誤差內返回，並寫出 Warning 日誌；驗收測試 harness 原本「Stop 後再等 registry 清空」的權宜作法已經移除，而且測試仍然穩定 |

## 6. 範圍外

- 第三方覆蓋率服務（Codecov 等）
- 效能和壓力測試
- 個別 package 的覆蓋率門檻（只檢查總覆蓋率）
- 讓使用者設定等待上限（固定 10 秒）

## 7. 待確認問題（已回覆）

| # | 問題 | 決定 |
|---|---|---|
| Q1 | CI 是否要設覆蓋率門檻？門檻是多少？ | 總覆蓋率 80%，Linux 和 Windows 各自檢查（FR-9） |
| Q2 | Stop 是否要等連線結束？ | 要，最多等 10 秒（FR-10） |
