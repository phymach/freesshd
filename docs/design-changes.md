# design.md 修訂紀錄

本檔記錄 design.md 與 cleanup-design.md 定稿後的修正。內容與這兩份文件衝突時，以本檔為準。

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
