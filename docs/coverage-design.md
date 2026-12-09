# 測試覆蓋率與 CI：設計文件

> 依據：[coverage-requirements.md](coverage-requirements.md)

## 1. 架構概覽

```mermaid
flowchart LR
    S[scripts/coverage.sh / coverage.ps1] -->|go test -coverpkg=./... -coverprofile| U[unit+acceptance profile]
    S -->|設定 FREESSHD_COVERDIR| A[ac11 以 go build -cover 編出 freesshd]
    A -->|GOCOVERDIR=...| D[covdata 目錄]
    D -->|go tool covdata textfmt| P2[cmd profile]
    U --> M[合併成 coverage.out]
    P2 --> M
    M --> H[coverage.html + 總覆蓋率]
    CI[.github/workflows/ci.yml<br/>ubuntu + windows] --> S
```

## 2. 檔案異動

| 檔案 | 動作 | 內容 |
|---|---|---|
| `scripts/coverage.sh` | 新增 | bash 版，Linux、CI 和 Git Bash 都用這一份 |
| `scripts/coverage.ps1` | 新增 | PowerShell 版，行為和 sh 版相同，給本機 Windows 使用 |
| `.gitignore` | 新增或修改 | `coverage.out`、`coverage.html`、`.cover/` |
| `internal/acceptance/ac11_keygen_test.go`（或 harness） | 修改 | 建置 freesshd 執行檔的 helper 依 `FREESSHD_COVERDIR` 加上 `-cover`，執行時設定 `GOCOVERDIR` |
| `internal/telnetd/*_test.go` | 新增 | 見 §3.2 |
| `internal/service/service_test.go`、`service_windows_test.go` | 新增 | 見 §3.3 |
| `cmd/freesshd/main_test.go` | 新增 | 見 §3.4 |
| 最低 3 個 package 的 `_test.go` | 新增或修改 | 第一次量測後決定 |
| `.github/workflows/ci.yml` | 新增 | 見 §4 |
| `README.md` | 修改 | 新增 Testing 一節 |
| `ac12_14_web_test.go`、`nfr_test.go`、`internal/logging/logger.go` | 修改 | 只跑 `gofmt -w` |
| `docs/test-report.md` | 修改 | 新增 D 節「覆蓋率與 CI」 |

## 3. 細節

### 3.1 量測腳本（`scripts/coverage.sh`）
```bash
set -euo pipefail
cd "$(dirname "$0")/.."
rm -rf .cover && mkdir -p .cover/cmd
export FREESSHD_COVERDIR="$PWD/.cover/cmd"
go test ./... -coverpkg=./... -coverprofile=.cover/unit.out -covermode=atomic "$@"
go tool covdata textfmt -i=.cover/cmd -o=.cover/cmd.out || true   # 沒資料時不報錯
# 合併：保留 unit.out 的 mode 行，接上 cmd.out 去掉 mode 行後的內容
{ cat .cover/unit.out; tail -n +2 .cover/cmd.out 2>/dev/null || true; } > coverage.out
go tool cover -html=coverage.out -o coverage.html
go tool cover -func=coverage.out | tail -1
```
- 兩邊的 mode 都用 `atomic`：`go build -cover -covermode=atomic`。同一個區塊出現重複的列時，`go tool cover` 會把次數加總，不需要另外去重。
- ps1 版用相同的步驟。
- `"$@"` 用來傳入額外參數，例如 `-run`。

### 3.2 telnetd 單元測試
不要開真的 shell，改用 `platform.Fake`：
- IAC 協商：client 送出的 WILL/DO 選項會被正確回應或忽略，資料中的 IAC IAC 會還原成 0xFF。
- 登入流程：正確密碼、錯誤密碼、Auth=2、Shell=0，四種情況的提示文字與日誌。
- 逾時、連線數上限：用小值加上 `net.Pipe` 或 port 0。
- `Stop()` 後會關閉所有連線（registry 清空）。

如果 telnetd 的內部函式不容易單獨測，可以加 `export_test.go` 匯出給測試用，不要改公開 API。

### 3.3 service 測試
- `service_test.go`（所有平台）：子命令的參數解析和錯誤訊息；非 Windows 平台回傳「不支援」錯誤。
- `service_windows_test.go`（`//go:build windows`）：
  - `t.Skip` 條件：`os.Getenv("FREESSHD_SERVICE_TEST") != "1"`。
  - 服務名稱用 `freesshd-test-<隨機碼>`，避免和正式服務衝突。如果 service package 目前寫死服務名稱，可以加一個未匯出的參數或 option，只供測試使用。
  - 流程：先 `go build` 出執行檔放在 `t.TempDir()`，並準備一份 INI，設定 SSH port 0、Web 關閉。接著依序 install、start，輪詢等到 Running（最多 30 秒），再 stop、uninstall。
  - `t.Cleanup` 不論成功或失敗都要嘗試 stop 和 uninstall。

### 3.4 cmd/freesshd 測試
- 把子命令分派抽成 `run(args []string, stdout, stderr io.Writer) int`，`main` 只呼叫 `os.Exit(run(os.Args[1:], ...))`。這屬於重構，行為不變。
- 表格測試涵蓋：未知子命令、`config check`（INI 合法與不合法）、`user add/list/del`、`keygen`、`-KeyGen` 舊參數、`web passwd`（密碼從參數或 stdin 傳入，不碰 TTY）。

### 3.5 最低的 3 個 package
- 量完第一次後，在 test-report 列出各 package 的覆蓋率，取最低的 3 個（排除 platform 的 Windows API 包裝）。
- 用 `go tool cover -func` 找出 0% 的函式，優先補錯誤路徑的測試。

## 4. CI（`.github/workflows/ci.yml`）

```yaml
name: ci
on: [push, pull_request]
jobs:
  test:
    strategy:
      fail-fast: false
      matrix: { os: [ubuntu-latest, windows-latest] }
    runs-on: ${{ matrix.os }}
    defaults: { run: { shell: bash } }
    env:
      FREESSHD_SERVICE_TEST: ${{ matrix.os == 'windows-latest' && '1' || '' }}
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with: { go-version-file: go.mod }
      - run: test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }
      - run: go vet ./...
      - run: GOOS=windows go build ./... && GOOS=linux go build ./...
      - run: ./scripts/coverage.sh -timeout 15m
      - run: echo "### Coverage (${{ matrix.os }}): $(go tool cover -func=coverage.out | tail -1 | awk '{print $NF}')" >> "$GITHUB_STEP_SUMMARY"
      - uses: actions/upload-artifact@v4
        with: { name: coverage-${{ matrix.os }}, path: "coverage.out\ncoverage.html" }
```
- `actions/*` 用目前最新的 major 版本。上面寫的 v4、v5 只是示意，以實際最新版為準。
- GitHub 的 Windows runner 預設就有系統管理員權限，所以服務測試可以直接跑。
- 第一次在 Linux 上跑驗收測試時，可能會出現 Windows 上沒遇過的失敗，例如 shell 預設值或檔案權限。這些都當成 bug 處理，要修產品程式碼或測試，不可以用 skip 掩蓋。AC-5 要求 Linux 上的符號連結測試必須真的執行。

## 5. FR 對應

| FR | 設計 |
|---|---|
| FR-1, FR-3 | §3.1 |
| FR-2 | §3.1 加上 ac11 helper 的修改 |
| FR-4 | §3.2–3.5 |
| FR-5 | §3.3 |
| FR-6 | §4 |
| FR-7 | README 的 Testing 一節：測試分層、本機指令、腳本、環境變數 |
| FR-8 | `gofmt -w` |

## 6. 設計取捨

- **不設門檻**：還沒有基準數據，貿然設門檻容易讓 CI 一直失敗。等第一次量測完再決定。
- **cmd 的覆蓋率用 `go build -cover`**，不改成在同一個程序裡呼叫：ac11 的測試價值就在於驗證真正的執行檔。`run()` 的重構另外提供程序內的單元測試。
- **服務測試用環境變數開啟**：本機一般不用系統管理員權限執行，CI 的 Windows runner 則有權限。
- **腳本同時有 bash 和 ps1 兩版**：CI 統一用 bash，本機 Windows 使用者不需要 Git Bash 也能跑。

## 7. 實作順序

1. 從 chore/remove-legacy-cpp 開 `test/coverage-ci` 分支，執行 gofmt，加上 .gitignore。
2. 寫腳本並修改 ac11 helper，第一次量測，把基準數據寫進 test-report。
3. 重構 cmd 的 `run()` 並寫 cmd 測試，再寫 telnetd、service 測試。
4. 補最低 3 個 package 的測試。
5. 加 CI 和 README，push 後看 CI 結果並修正 Linux 上的失敗。
6. tester 驗收 AC-1～7。
