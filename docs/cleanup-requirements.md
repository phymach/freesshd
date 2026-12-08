# 移除原版 C++ 程式碼：需求文件

> 狀態：已定稿（2026-12-08，使用者選擇「照建議」）
> **啟動條件**：Go 版移植完成，而且 [requirements.md](requirements.md) 的 AC-15 通過之後才能執行。目前（2026-12-08）`go/cmd/`、`internal/app`、`internal/web`、`internal/service`、`go.sum`、`go/README.md` 都還沒有，所以**暫緩執行**。

## 1. 背景與目標

freeSSHd 已經在 `go/` 用 Go 重寫（見 [requirements.md](requirements.md)、[design.md](design.md)）。repo 根目錄的原版 C++／ATL／WTL 程式碼不會被 Go 版編譯或執行，只剩參考價值。
目標：從工作樹移除原版程式碼，讓 repo 只剩 Go 版。原版程式碼透過 git tag 保存，日後仍然可以查閱。

## 2. 使用情境

- U1：新的貢獻者 clone repo 後，只會看到 Go 版的程式碼和文件，不會搞不清楚哪一份才是現行版本。
- U2：維護者想對照原版行為時（例如 wildmat、日誌字串），可以透過 tag `legacy-cpp` 或文件中的永久連結找到原始檔。

## 3. 功能需求

- **FR-1** 刪除前，先在「最後一個含有完整 C++ 原始碼的 commit」建立 annotated tag `legacy-cpp`，並推送到 origin。
- **FR-2** 從工作樹刪除下列原版檔案：
  - 根目錄所有 `*.cpp`、`*.h`
  - `FreeSSHDService.rc`、`FreeSSHDService.idl`、`FreeSSHDService.rgs`、`FreeSSHDServiceps.def`、`FreeSSHDServiceps.mk`、`FreeSSHDService_Open.dsp`
  - `freeSSHdservice.exe.manifest`、`ico00001.ico`
  - 整個 `images/` 目錄
- **FR-3** 保留 `License.txt`（MIT 授權；Go 版有部分是移植原版而來，必須保留版權聲明）。
- **FR-4** 改寫根目錄 `README.md`：內容改成介紹 Go 版（指向 `go/README.md`），並加上一段說明，告訴讀者原版 C++ 程式碼保存在 tag `legacy-cpp`（附 GitHub 連結）。原本「保存原始碼」的動機與「與原作者無關」的聲明要保留。
- **FR-5** 文件中連到原版檔案的相對連結，一律改成指向 tag 的永久連結，格式為 `https://github.com/phymach/freesshd/blob/legacy-cpp/<檔名>`。文件中以純文字提到原版檔名的地方（例如 `wildmat.cpp`、`log.cpp`），也改成連結或加註「（legacy-cpp tag）」。
- **FR-6** Go 原始碼註解中提到原版檔名的地方，在第一次出現時加註 `(original C++ source: tag legacy-cpp)`，讓讀者知道去哪裡找。只改註解，不改程式邏輯。
- **FR-7** 更新 [requirements.md](requirements.md) 第 6 節「範圍外：修改或刪除原本的 C++ 原始碼」，在後面加上註記，說明已經由本文件取代。

## 4. 非功能需求

- **NFR-1** 只改檔案配置、文件和註解。Go 程式邏輯、測試行為完全不變。
- **NFR-2** 走 feature branch（`chore/remove-legacy-cpp`），推送後開 PR，不直接推 master。

## 5. 驗收標準

| AC | 對應 | 條件 |
|---|---|---|
| AC-1 | FR-1 | `git show legacy-cpp:wildmat.cpp` 成功；`git ls-remote --tags origin legacy-cpp` 有結果 |
| AC-2 | FR-2,3 | repo 根目錄（排除 `.git`）只剩 `go/`、`docs/`、`README.md`、`License.txt` 以及 `.gitignore` 等設定檔；`images/` 不存在 |
| AC-3 | FR-4 | README 提到 `legacy-cpp` 並有連結；有指向 `go/README.md` 的連結 |
| AC-4 | FR-5 | `docs/` 底下所有 markdown 中，`](../` 開頭的相對連結都指向存在的檔案；所有 `*.cpp` 連結都指向 `blob/legacy-cpp/` |
| AC-5 | FR-6 | `grep -rn "\.cpp" go/` 每個檔案第一次出現原版檔名的地方，都附有 `legacy-cpp` 字樣 |
| AC-6 | NFR-1 | 在 `go/` 執行 `GOOS=windows go build ./...`、`GOOS=linux go build ./...`、`go vet ./...`、`go test ./...` 全部成功，結果與刪除前相同；`git diff legacy-cpp -- go/` 只有註解行變動 |
| AC-7 | NFR-2 | 變更在 `chore/remove-legacy-cpp` 分支上，已推送並開好 PR；master 沒有變動 |

## 6. 範圍外

- 清理 Go 版內部沒用到的程式碼（例如 `go/internal/telnetd/telnet.go`），另外處理
- 改寫 git 歷史（不做 filter-repo，原版保留在歷史中）
- 搬到 `legacy/` 子目錄

## 7. 待確認問題（已回覆）

| # | 問題 | 決定 |
|---|---|---|
| Q1 | 何時刪 | 等 Go 版完成、AC-15 通過後才刪 |
| Q2 | 保存方式 | git tag `legacy-cpp` |
| Q3 | License.txt | 保留 |
| Q4 | 文件引用 | 改成指向 tag 的永久連結 |
| Q5 | 是否包含 Go 版內部的未使用程式碼 | 不包含 |
| Q6 | Git 流程 | feature branch + PR |
