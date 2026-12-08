# 移除原版 C++ 程式碼：設計文件

> 依據：[cleanup-requirements.md](cleanup-requirements.md)。執行前先確認啟動條件已經成立（Go 版完成、AC-15 通過）。

## 1. 流程概覽

```mermaid
flowchart TD
    P[前置檢查：工作樹乾淨、在 master 最新、go build/vet/test 通過] --> T[在 HEAD 打 annotated tag legacy-cpp 並 push]
    T --> B[開分支 chore/remove-legacy-cpp]
    B --> D[git rm 舊檔]
    D --> R[改 README / docs / Go 註解]
    R --> V[重跑 build/vet/test]
    V --> C[commit、push 分支、開 PR]
```

## 2. 檔案異動清單

### 刪除（`git rm`）
```
Buffer.h buffer.cpp ComBSTR2.cpp ComBSTR2.h events.cpp events.h
FreeSSHDService.cpp FreeSSHDService.idl FreeSSHDService.rc FreeSSHDService.rgs
FreeSSHDServiceps.def FreeSSHDServiceps.mk FreeSSHDService_Open.dsp
freeSSHdHandler.cpp freeSSHdHandler.h freeSSHdUser.cpp freeSSHdUser.h
freeSSHdservice.exe.manifest gdiu.cpp gdiu.h ico00001.ico
log.cpp log.h maindlg.cpp maindlg.h MessageDlg.cpp MessageDlg.h
pages.cpp pages.h ResizablePropertySheet.h resource.h sha1.cpp sha1.h
StdAfx.cpp StdAfx.h user.cpp user.h userpages.cpp userpages.h
wildmat.cpp wildmat.h wodAppUpdateEvents.cpp wodAppUpdateEvents.h
images/   （整個目錄）
```
執行前用 `git ls-files` 列出根目錄檔案，和上表比對。若出現表上沒有、也不在保留清單的檔案，**停下來回報 team lead**，不要自行判斷。

### 保留
`License.txt`、`README.md`（改寫）、`docs/`、`go.mod`、`go.sum`、`cmd/`、`internal/`（FR-8 攤平後的位置）、`.gitignore`／`.gitattributes`（如果有）。

### 修改
| 檔案 | 改動 |
|---|---|
| `README.md` | 依 §3.1 改寫 |
| `docs/requirements.md` | 第 9–12 行的 4 個 `](../xxx.cpp)` 改成永久連結；第 61 行 `log.cpp` 改成連結；第 6 節「修改或刪除原本的 C++ 原始碼」後面加 `（已由 [cleanup-requirements.md](cleanup-requirements.md) 取代）` |
| `docs/design.md` | 第 197 行 `wildmat.cpp` 改成永久連結 |
| `internal/wildmat/wildmat.go` | 第 2 行 `(wildmat.cpp)` → `(wildmat.cpp; original C++ source: tag legacy-cpp)` |
| `internal/logging/logger.go` | 第 2 行 `(log.cpp)` → `(log.cpp; original C++ source: tag legacy-cpp)` |
| `internal/acceptance/ac02_wildmat_test.go` | 第 14 行 `in wildmat.cpp` 後面加 ` (original C++ source: tag legacy-cpp)` |
| `internal/acceptance/ac09_log_test.go` | 第 58 行 `of log.cpp` 後面加 ` (tag legacy-cpp)` |

行號以撰寫本文件時為準；實際執行時用 Grep `\.(cpp|h)\b` 在 `cmd/`、`internal/` 和 `docs/` 重新搜尋，確保沒有遺漏（`ac08_policy_test.go` 的命中是 `.h` 誤判，屬於 `tc.h`，不用改）。

## 3. 內容規格

### 3.1 README.md 結構
```markdown
# freeSSHd (Go)

<一句話：Windows 上的 SSH/SFTP/Telnet 伺服器，以 Go 重寫，相容原版 FreeSSHDService.ini>

<建置、執行與遷移說明（FR-8：直接寫在本 README）>

## 原版 C++ 原始碼

<保留原 README 的歷史說明：專案已停止維護、保存原始碼的動機、與原作者無關、MIT 授權>
原版 C++/ATL 原始碼已從主分支移除，保存在 tag
[`legacy-cpp`](https://github.com/phymach/freesshd/tree/legacy-cpp)。
```
原 README 的錯字（`FreeSSHs`、`asiciated`）順便修正。

### 3.2 永久連結格式
`https://github.com/phymach/freesshd/blob/legacy-cpp/<原路徑>`，例如
`[freeSSHdHandler.cpp](https://github.com/phymach/freesshd/blob/legacy-cpp/freeSSHdHandler.cpp)`。

## 4. Git 操作與錯誤處理

```bash
git status --porcelain          # 必須為空，否則停止並回報
git fetch origin && git checkout master && git pull --ff-only
git tag -a legacy-cpp -m "Last commit containing the original C++ freeSSHd sources"
git push origin legacy-cpp
git checkout -b chore/remove-legacy-cpp
git rm -r <清單>
# 修改檔案 …
git commit -m "chore: remove legacy C++ sources (preserved in tag legacy-cpp)"
git push -u origin chore/remove-legacy-cpp
gh pr create --base master --title "Remove legacy C++ sources" --body "<摘要 + tag 連結>"
```
- tag 已存在：如果它指向的 commit 仍然含有 `wildmat.cpp`，就沿用，不要重打；否則停止並回報。
- 沒有 `gh` 或沒有權限：推送分支後回報 PR 建立網址，由使用者手動開。
- **禁止**推送 master、禁止 force push、禁止刪除或移動既有 tag。

## 5. FR 對應

| FR | 設計 |
|---|---|
| FR-1 | §4 tag 步驟 |
| FR-2, FR-3 | §2 刪除／保留清單 |
| FR-4 | §3.1 |
| FR-5, FR-7 | §2 docs 修改、§3.2 |
| FR-6 | §2 Go 註解修改 |
| NFR-1 | 只改註解；§1 前後各跑一次 build/vet/test |
| NFR-2 | §4 |

## 6. 設計取捨

- **tag 與 `legacy/` 目錄**：選 tag。工作樹保持乾淨，而且原版內容可以用 GitHub 永久連結直接瀏覽。缺點是本機搜尋不到原版內容，需要的時候要用 `git show legacy-cpp:<檔>`。
- **不改寫歷史**：保留完整歷史，fork 和既有的連結都不會失效。
- **保留 License.txt**：MIT 要求保留版權聲明，而 wildmat 和授權規則是從原版移植的。

## 7. 實作順序

1. 前置檢查（Go 版完成、測試全部通過）→ 2. tag + push → 3. 開分支 → 4. 刪檔 → 5. 改 README／docs／註解 → 6. 重跑 build/vet/test → 7. commit／push／PR
