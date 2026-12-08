# design.md 修訂紀錄

本檔記錄 design.md 定稿後的修正。內容與 design.md 衝突時，以本檔為準。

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
