<div align="center">

<img src="web/public/favicon.svg" alt="" width="72" height="72">

# Picus

[English](README.en.md) | [简体中文](README.md) | 繁體中文

**從一次告警，查到一筆慢請求。沿著拓樸核對指標、日誌與追蹤資料，逐一驗證 AI 的判斷。**

[![Picus 0.1.7](https://img.shields.io/badge/Picus-0.1.7-2EA44F?style=flat)](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.7)
[![server](https://img.shields.io/badge/server-Go%201.27-00ADD8?style=flat&logo=go&logoColor=white)](server/go.mod)
[![web](https://img.shields.io/badge/web-React%2019%20%C2%B7%20TypeScript-2F74C0?style=flat&logo=react&logoColor=white)](web/package.json)
[![database](https://img.shields.io/badge/database-PostgreSQL-4169E1?style=flat&logo=postgresql&logoColor=white)](docs/蓝图.md)
[![observability](https://img.shields.io/badge/observability-Prometheus%20%C2%B7%20Loki%20%C2%B7%20Tempo-E6522C?style=flat&logo=prometheus&logoColor=white)](docs/部署.md)
[![edge](https://img.shields.io/badge/edge-systemd%20%C2%B7%20Kubernetes-326CE5?style=flat&logo=kubernetes&logoColor=white)](docs/Edge-Kubernetes.md)
[![deploy](https://img.shields.io/badge/deploy-Docker%20Compose%20%C2%B7%20offline-2496ED?style=flat&logo=docker&logoColor=white)](docs/部署.md)
[![i18n](https://img.shields.io/badge/UI-%E7%AE%80%E4%BD%93%20%C2%B7%20%E7%B9%81%E9%AB%94%20%C2%B7%20English-8A63D2?style=flat)](docs/product-tour.zh-TW.md)

**[下載 v0.1.7](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.7)** · [從告警到處置](#從告警到處置) · [為什麼選 Picus](#為什麼選-picus) · [特色能力](#特色能力) · [互動式圖表](#框選曲線帶著慢請求一起追問) · [截圖](#截圖) · [支援的元件與版本](#支援的元件與版本) · [快速開始](#快速開始) · [架構](#架構) · [已知限制](#已知限制) · [文件](#文件) · [路線圖](#路線圖) · [更新日誌](CHANGELOG.md)

</div>

Picus（啄木鳥）是一套可在內網自行架設的智慧維運平台。接上既有的監控與日誌系統後，Picus 會把主機、容器、服務與相依關係連成一張即時拓樸圖。告警觸發時，AI 會沿著相依關係蒐證，在報告中列出可能的根因、證據與待查問題。你可以開啟原始紀錄、框選異常時段繼續追問，再決定是否確認結論或核准變更。

[![Picus 即時生成並使用 Intelligent UI 實錄：從零提問、DeepSeek 串流出圖、ViewSwitch 切換對照、拖曳 What-If 滑桿與現場生成 VisualCanvas 切換正常/阻塞態](docs/images/picus-v0.1.5-preview.gif)](https://github.com/shenhui027-arch/Picus/raw/refs/heads/master/docs/images/picus-v0.1.5-deepseek.mp4)

`order-api` 為什麼突然變慢？這段實錄從提問開始，依序展示即時產生的指標卡和趨勢圖、閘道與資料庫比較、調整連線池參數後的推演，以及選取資料後的追問。

[下載 36 秒實錄 · MP4 · 60 fps](https://github.com/shenhui027-arch/Picus/raw/refs/heads/master/docs/images/picus-v0.1.5-deepseek.mp4) · DeepSeek Flash 真實對話即時生成，使用合成資料。影片介面為簡體中文。

## v0.1.7 更新

| 排障時要做什麼 | 在 Picus 裡怎麼做 |
| --- | --- |
| 確認平台能否接收流量 | 用 `/readyz` 檢查資料庫、遷移和還原狀態。若傳回 `degraded`，核心服務可用，但有選用的資料來源無法使用。 |
| 判斷故障是否已排除 | 分開查看故障前的基準與故障期間的呼叫鏈。趨勢圖在缺少樣本處斷開，群組長條圖會區分缺值與實際測得的零值。 |
| 決定是否重送通知 | 在「最近傳送」查看每次嘗試的回執。若無法確認是否送達，先核對接收端紀錄，避免重複通知。 |
| 在站內查詢敏感問題 | 搜尋文件時選擇「僅本地」，這次只比對關鍵字，不會將查詢或候選片段傳送給向量或重新排序服務。 |

## 從告警到處置

Picus 把一次故障處理拆成四段，每一段都有據可查。

| 發現 | 關聯 | 調查 | 處置 |
|---|---|---|---|
| **拓樸自動生成**<br>呼叫鏈、Edge、SNMP / LLDP / ARP、Kubernetes 四類來源融合成一張圖，可查看相依狀態和影響範圍。不用手工畫圖，也不用維護 CMDB。 | **一個故障只查一次**<br>相關告警依拓樸、呼叫依賴、同主機等關係**融合成故障組**，一組只調查一次；報告給出根因物件、候選排序，並交代同期告警的關係。 | **有證據才下結論**<br>每條依據帶引用號，可展開原始結果；AI 先嘗試**推翻**排第一的候選，證據不足就寫「無法確定」並列出缺口。 | **改動全部人工審批**<br>清理檔案、重啟服務、遠端終端都是審批單；終端按時間窗開出，**全程錄製、可回放**，申請 root 的終端不能自批。 |

![事件與 AI 調查](docs/images/zh-TW/incident.png)

## 為什麼選 Picus

| 你今天的處境 | 常見做法 | Picus 的做法 |
|---|---|---|
| 一個故障同時炸出十幾條告警，各發各的 | 人工看群裡的洗版，靠經驗猜哪條是起因 | 告警依拓樸與依賴**融合成故障組**，標出主事件，一組只調查一次 |
| 拓樸圖靠人畫、靠 CMDB，永遠落後一步 | 手工維護，或只看單一來源的呼叫鏈 | 呼叫鏈、Edge、SNMP / LLDP / ARP、Kubernetes **多源自動發現**，每條連線記錄來源與最後發現時間 |
| AI 給了個結論，卻沒人敢信 | 一段不帶出處的自然語言 | 依據逐條帶引用號；**推翻嘗試**、盲區、缺口都寫在報告裡；知識庫只當參考，要拿這次的指標、日誌、呼叫鏈核對 |
| 想讓 AI 查 MySQL、Redis、Kafka，主機上沒裝用戶端 | 讓維運手動裝 CLI，或給模型一個能亂寫的 shell | **Edge 內建原生協定用戶端**，33 個元件目錄、510 項唯讀操作，依版本自動選寫法，邊界由框架強制 |
| 排障要進伺服器敲命令，事後沒人說得清敲了什麼 | 共用跳板機帳號，錄影靠另一套系統 | 終端按**審批時間窗**開出，全程錄製可回放；等同 root 的帳號有明確提醒 |
| 內網環境裝不了、升級不了 | 依賴公網映像與雲端服務 | 平台與 Edge 都能**純內網離線安裝**，K8s 版 Edge 映像隨發布包提供 |

## 特色能力

### 拓樸自動探索與連線狀態

![呼叫拓撲與右側服務詳情，顯示請求速率、CPU 和記憶體趨勢](docs/images/zh-TW/topology.png)

- **四類來源，自動融合**：呼叫鏈服務圖、Edge 回報（程序、監聽連接埠、連線、LLDP、ARP、容器）、SNMP、Kubernetes。同一個中介軟體被呼叫鏈和 Edge 同時看到，會合併成一個節點。
- **斷開與無法確認**。超過來源的有效期且採集結果能確認連線消失時，連線會變成灰色虛線並標示「下線」。Edge 離線、查詢失敗或相關清單不完整時，缺少記錄無法證明已斷開。
- **影響面**：從任意節點查看上下游，節點面板直達指標、日誌與呼叫鏈；承載流量的連線會顯示「最後一次流量」。
- **多種視圖，同一份資料**：提供架構視圖（支援拖曳版面配置、改名、隱藏、合併與歸入應用的編輯模式）、鏈路視圖與部署視圖，健康分正常、異常、無法確認三檔，沒有呼叫關係的孤立元件可摺疊收起；不同視圖的影響鏈路來自同一份計算，切換視圖不會得出兩種結論。
- **廠商檔案**：SNMP / LLDP 識別的設備依內建廠商檔案歸類，現場可用 `catalog.d/snmp-profiles/` 補充。

### AI 調查：告警融合 + RCA 演算法 + 多專家取證

![警報與事件](docs/images/zh-TW/events.png)

- **先演算法、後模型**：告警進來先不呼叫模型，系統把日誌、指標、呼叫鏈提煉成證據，用 RCA 演算法排出**根因候選**（含異常起點、呼叫鏈錯誤摘要），模型在候選上解釋、取捨、補查，最後由系統**校驗**模型提交的報告。
- **故障組**：同一物件、拓樸相鄰、呼叫依賴、同一主機、網路相連、標籤與時間接近，各有分數，夠了併入同組；自動調查以組為單位，並先等相關告警到齊再開始。報告裡的「同期告警」寫明它們與這次故障的關係：起因、同一根因的表現、無關、判斷不了。
- **多專家取證**：協調者加 SRE、網路、資料庫三個專家智慧體，呼叫的每個工具都留痕。
- **不確定就說不確定**：基線不足、證據衝突或演算法候選沒命中時，報告寫「根因不在演算法候選中」或「無法確定」，並給出缺口，人工決定下一步。
- **結論人工確認**：報告標「待確認」，點「確認根因」「不是這個原因」或「重新分析」；確認後的報告還能存為知識庫案例。
- **調查回歸**。使用 `picus eval` 執行內建演練題或重播匯出的調查，比較更換模型、調整提示詞前後的結果。
- **延遲類故障取傳輸層證據**：延遲類告警進來，系統自動執行「介面延遲升高排查」技能自帶的唯讀指令碼，在呼叫端、接收端或代理段取 TCP RTT；Edge 每分鐘記錄各鏈路的 RTT，調查取故障前同一鏈路的逐分鐘歷史，按「持續偏離」判定，而不是看一眼就下結論；跨對端、連接埠聚合的資料只當旁證。呼叫端在容器裡看不到時，改在接收端取樣；主備代理取同一實例。驗收中 F-07（MySQL 網路延遲 300ms）根因判對。
- **取證交給指令碼，不靠提示詞叮嚀**：模型容易漏做的診斷動作，改成技能指令碼加「按條件自動執行」；Edge 內建的技能指令碼按 SHA-256 白名單預設放行，只執行雜湊一致的內建唯讀指令碼，自訂指令碼仍要明確開啟 `--allow-skill-scripts`。
- **補查證據**。調查引擎根據已收集的證據找出關鍵缺口，在預算允許時補查。模型無法使用時保留演算法報告，並標註時序缺口。

### 框選曲線，帶著慢請求一起追問

在 P99 曲線上拖曳選取時段，再按住 Shift 選取表格裡的兩筆慢請求。輸入框會同時引用這 20 個取樣點和兩筆請求紀錄。可以移除單筆引用，或清空後重選，點選傳送才會送出追問。

![Picus 中的 DeepSeek 回答，已框選延遲峰值與兩筆請求，等待送出追問](docs/images/zh-TW/interactive-ui.png)

*本機示範使用合成延遲資料，圖表與表格由 Picus 根據 DeepSeek Flash 的實際回應呈現。*

### 頁面產物：報告就是頁面，匯出即可貼 PPT

![調查報告與指標趨勢](docs/images/zh-TW/report.png)

[查看 16:9 投影片預覽](docs/images/zh-TW/slides.png)

| | |
|---|---|
| ![報告畫廊](docs/images/zh-TW/reports.png) | ![呼叫鏈瀑布圖](docs/images/zh-TW/traces.png) |

- **痛點**：調查結論散在聊天記錄和長文裡，寫週報要重新整理，貼進 PPT 還得手工截圖。
- **做法**：調查報告、簡報和對話裡生成的看板，都做成由積木塊拼成的結構化頁面；標題就是結論，依據帶真實查詢結果。頁面進畫廊，可比對版本差異、訂閱、存成個人範本。
- **匯出**：單個面板可匯出 2x PNG 或 SVG；整份可匯出 16:9 多頁 HTML 或 PDF，淺色主題，直接貼進 PPT。
- **差異**：頁面由工作流的「生成頁面」步驟與簡報預設按計畫產出，不用人手排版；內容來自查詢結果，不是模型自由發揮的文字。

### 有跡可循：每個說法都能追到出處

| | |
|---|---|
| ![知識中心](docs/images/zh-TW/knowledge.png) | ![服務 APM](docs/images/zh-TW/service.png) |

- **引用號**：調查報告與對話回答裡，事實後面跟 `[E4]` 這樣的證據號，對應本次取回的原始工具結果，可展開核對。
- **知識庫只作參考**：Runbook、SOP、歷史案例可檢索，命中後讀出整節；AI 被要求拿這次的指標、日誌、呼叫鏈去核對，與證據衝突時以證據為準。支援 Markdown、純文字、Word、PDF，離線關鍵字檢索，可選向量語意檢索。
- **程式碼圖譜與版本追溯**：程式碼倉庫作為唯讀來源，建 Go、Python、JavaScript、TypeScript、Java 的程式碼圖譜，可查定義、查引用，依版本即時讀取原始碼，做版本比較與引入、修復追溯；報告依提交、檔案與行號連結回出處。
- **復盤沉澱**：事件恢復後可寫復盤，AI 起草、人確認，再存為知識庫案例，下一次調查會檢索到相似歷史。

### 終端申請、審批與錄影回放

![遠端終端](docs/images/zh-TW/terminal.png)

- **申請 → 審批 → 時間窗**：在已開啟終端的 Edge 主機上申請一個時間窗，審批通過後才開出互動式 shell；可依 Edge 的設定允許上傳、下載。
- **全程錄製、可回放**：每個會話都被錄製，可回放，管理員也可強制結束會話。
- **root 有專門的把關**：登入使用者是 root、或屬於 docker、wheel 這類等同 root 的群組時，必須明確勾選「允許 root」，列表上以 root 標記顯示；預設禁止自批，申請 root 的終端即使開啟自批也不能自己批。
- **審批中心統一管理**：目錄動作（重啟服務、清理舊檔案、收集診斷資訊）、終端申請、外部 MCP 寫工具呼叫，都在同一處審批，24 小時未處理自動過期，並記入稽核。

### Edge 原生唯讀技能工具：不裝用戶端，依版本自適應

![排查技能](docs/images/zh-TW/skills.png)

- **不用在主機上裝 mysql、redis-cli、kafka 命令列**：Edge 程序內建 Redis、MySQL 協定、PostgreSQL、Kafka、ZooKeeper 與 HTTP 的原生用戶端。元件跑在容器裡、主機很精簡，也能連。
- **依版本區間維護**：操作是「元件 → 操作 → 變體」，變體帶版本區間與特徵（如 MySQL / MariaDB / Galera、Redis / Valkey、Kafka KRaft / ZooKeeper）；Edge 取一次版本後選變體，結果頭寫明元件、版本與所選變體。
- **模型可以自己寫查詢，但邊界由框架守**：每個元件有診斷查詢入口；SQL 只放行 SELECT、列出的 SHOW 與不帶 ANALYZE 的 EXPLAIN；HTTP 只放行登記的唯讀路徑；不讀業務資料，密碼與權杖被遮蔽；連續失敗 3 次後直接「寫進缺口」，不死循環。
- **只連登記過的位址**：位址比對在 DNS 解析之前進行，平台下發的工具只能說元件和連線名，給不了位址。
- **43 個內建技能**，依 Agent Skills 規範以目錄載入，可上傳自建技能包。

### 主機安全與巡檢：只偵測、不處置

![主機安全](docs/images/zh-TW/security.png)

- Edge 依規則唯讀地掃描主機，分安全、故障、異常、惡意程式四類，涵蓋 OOM 殺程序、敏感連接埠對外監聽、作業系統已停止維護、SSH 允許 root 直接登入等；每條隱患帶證據與基線，可「確認為正常」「忽略」或複查。
- 回報門檻與定級可在介面調整，也可寫進 `catalog.d/host-checks/`。
- 定時巡檢與報告、工作流（手動 / 事件 / 定時觸發，動作走審批）、IM 機器人（釘釘、飛書、企業微信）。

![工作流程](docs/images/zh-TW/workflows.png)

### 設定提案、權限與回復

- **外部 MCP 寫入工具（開發版）**。對話助手和預先設定提案步驟的工作流可以提交呼叫申請。事件調查須同時獲准使用 MCP 和提出動作候選。每次呼叫都要在審批中心獲准後才執行。管理員和維運（`operator`）可核對參數與理由，唯讀帳號（`viewer`）看不到這些內容。請勿在工作流的觸發輸入中填寫密碼、權杖或金鑰。
- **[入站 MCP 權杖](docs/使用手册.md#入站令牌)** 預設只有 `read_only`，升級前的權杖也維持唯讀。admin 產生權杖時可加授 `propose_rules`，用戶端只能提交待審批的配置提案。撤銷權限時刪除該權杖，仍需查詢時另發唯讀權杖。
- **[配置提案](docs/使用手册.md#配置提案)** 在「告警規則 → 待審批提案」由人工審核。`approved` 代表已核准，看到 `applied` 才能確認已套用。`failed` 時查看原因，版本衝突時需比對最新設定後重新送審。`uncertain` 時依執行編號核對實際結果，避免重複執行。
- **[噪聲治理](docs/使用手册.md#噪声治理)** 預設由 Picus 統計。主動選擇「AI 解讀」（`use_ai=true`）才會將臨時序號、觸發次數、平均時長、調查與無故障次數及噪聲分數傳給預設對話模型。主控台最多 20 項，API 可指定最多 50 項。規則名稱、運算式、修補內容和原始紀錄都不會傳給模型。
- **[回復檢查](docs/部署.md#升级回退检查)** 只要資料來源使用 `api_key` 或 `extra` 非空，Elasticsearch / OpenSearch 遷移的 `Down` 就會中止。Compose 站台依升級前的快照回復，請先另存升級後寫入的資料。

### 不挑環境

- **純內網離線安裝**。Kubernetes 版 Edge 隨附 amd64 與 arm64 映像檔。平台離線安裝前需自行封裝第三方映像檔。
- **Edge 相容多種 Linux**：主機版支援 CentOS 7 等舊系統，也支援新系統；按能力探測，不依賴某個發行版的特性。
- **複用你已有的監控**：專業指標取自你的 Prometheus 與 Grafana，Picus 不打包也不重寫採集套件。
- **三語介面**：簡體中文、繁體中文、English。

## 截圖

| 值班總覽（深色） | 值班總覽（淺色，簡體中文） |
|---|---|
| ![值班總覽（深色）](docs/images/zh-TW/overview.png) | ![值班總覽（淺色，簡體中文）](docs/images/overview-light.png) |
| **主機與資源用量** | **服務監控** |
| ![主機與資源用量](docs/images/zh-TW/devices.png) | ![服務監控](docs/images/zh-TW/services.png) |

[介面導覽](docs/product-tour.zh-TW.md) · 畫面取自 `v0.1.5` 主控台，支援深淺兩種主題。演練資料已去識別化，敏感情境使用模擬範例。

## 支援的元件與版本

Edge 原生唯讀技能工具涵蓋 **33 個元件目錄、510 項唯讀操作**（含 MariaDB、Percona、Valkey、OpenSearch 等衍生版本）。下表的版本是在容器中**逐個變體實跑通過**的版本，沒有實測的元件和版本不在表中；已納入目錄但尚未補齊容器實測的 SQL Server、Oracle、MongoDB、etcd、RocketMQ 暫未列入下表。完整清單與每個元件的操作數見[支援的元件與版本](docs/components.zh-TW.md)。

| 類別 | 元件 | 實測版本 |
|---|---|---|
| 資料庫 | MySQL | 5.7、8.0、8.4、9.7、26.7 |
| | MariaDB / PXC（Galera） | MariaDB 10.6、11.4，PXC 8.0 |
| | PostgreSQL | 13、16、17、18（含 16 級聯備庫） |
| | TiDB + PD | 7.5、8.5 |
| | StarRocks | 3.3、4.0 |
| | ClickHouse | 22.8、25.8 |
| | ProxySQL / MySQL Router / Orchestrator | ProxySQL 2.7；Router 8.0.32、8.4.10、9.5.0；Orchestrator 3.1.4、3.2.4 |
| 快取與訊息 | Redis / Valkey | Redis 6、7、8（含叢集）；Valkey 8.1、9.0 |
| | Kafka | 3.7（ZooKeeper 模式）、3.9（KRaft）、4.1 |
| | RabbitMQ | 3.8、3.12、4.1 |
| | ZooKeeper（含 AdminServer） | 3.9 |
| 搜尋 | Elasticsearch / OpenSearch | ES 7.17、8.19；OpenSearch 1.3、2.19 |
| 閘道與註冊 | nginx | 1.20、1.28 |
| | HAProxy | 2.2、3.0、3.1 |
| | Nacos | 1.4.7、2.4.3、3.0.3 |
| | Eureka | eureka-core 1.10（Boot 2.7）、2.0（Boot 3.3） |
| | keepalived | 1.3.9、2.2.8 |
| 排程 | DolphinScheduler | 3.1.9、3.2.2、3.3.2 |
| 可觀測 | Prometheus | 2.45、3.5 |
| | Alertmanager | 0.25、0.28 |
| | Grafana | 9.5、11.0 |
| | Loki | 2.9、3.4 |
| | Tempo | 2.3、2.7 |
| | OpenTelemetry Collector | 0.96、0.158 |
| 執行環境 | Docker | 20.10、27.5 |

Doris 目前**沒有**原生唯讀操作；SQL Server、Oracle、MongoDB、etcd、RocketMQ 的容器實測版本待補，見[路線圖](#路線圖)與[支援的元件與版本](docs/components.zh-TW.md)。

## 快速開始

**Compose 安裝條件** · Linux（x86_64 或 aarch64）、Docker Engine 20.10+ 與 compose 外掛 2.24+。記憶體 4 GB（不裝內建可觀測堆疊時 2 GB），資料碟可用 20 GB。被管機器不需要開任何入站連接埠，只需能連到主控台位址。

從 [v0.1.7 發行頁面](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.7) 下載 Linux amd64 平台套件及對應的 `.sha256`。arm64 平台套件需[自行建置](docs/部署.md#2-拿到发布包)。線上安裝會下載第三方映像檔。

```bash
sha256sum -c picus-0.1.7-linux-amd64.tar.gz.sha256
tar xzf picus-0.1.7-linux-amd64.tar.gz && cd picus-0.1.7-linux-amd64
sudo sh install.sh install
```

**離線安裝**。GitHub 未提供包含第三方資料庫和可觀測堆疊的 `images` 套件。在與目標機器同架構的連網機器上驗證並解壓縮平台套件，略過線上安裝指令，在解壓縮目錄執行以下指令。

```bash
sh install.sh bundle --output ../picus-0.1.7-images-amd64.tar.gz
```

將平台套件、剛產生的 `images` 套件和兩份 `.sha256` 檔案複製到內網同一目錄，再執行以下指令。

```bash
sha256sum -c picus-0.1.7-linux-amd64.tar.gz.sha256
sha256sum -c picus-0.1.7-images-amd64.tar.gz.sha256
tar xzf picus-0.1.7-linux-amd64.tar.gz && cd picus-0.1.7-linux-amd64
sudo sh install.sh install --bundle ../picus-0.1.7-images-amd64.tar.gz
```

裝好後，瀏覽器開啟 `http://<伺服器位址>:5280`，以 `admin` 登入。`application.yaml` 裡的 `security.initial_admin_password` 留空時，初始密碼是產品預設值 `123456`，**請登入後立刻修改**。接著在「設定 → Edge 代理」產生一次性權杖，在被管機器上執行頁面給出的安裝命令；在「設定 → 模型」設定大模型，調查與對話才會啟用。

Kubernetes 節點可用 DaemonSet 部署 Edge，離線映像為 `picus-edge-0.1.7-oci.tar`，步驟見 [docs/Edge-Kubernetes.md](docs/Edge-Kubernetes.md)。同一節點可同時裝主機版和 DaemonSet 版，平台歸成一台裝置並自動分工，見[同一節點裝兩種 Edge](docs/部署.md#同一节点装两种-edge)。連接埠、資料目錄、備份與還原、升級、解除安裝、TLS、Edge 安裝參數見 [docs/部署.md](docs/部署.md)（簡體中文）。

**升級到 v0.1.7 與原生安裝**

從 v0.1.6 升級 Compose 站台前，請保留舊映像、設定和可還原的備份。在解壓縮後的 v0.1.7 平台套件目錄執行 `sudo sh install.sh upgrade-check --dir /opt/picus`。預檢只讀取檔案和磁碟可用空間，離線升級須同時指定 `--bundle`。請依[升級與回復說明](docs/部署.md#9-升级)執行升級，再用 [`sudo /opt/picus/bin/picus doctor`](docs/部署.md#7-日常运维) 和 `/readyz` 檢查站台。回復會遺失升級後寫入的資料。外部資料庫須另行備份和還原。

[Linux 原生套件](docs/部署.md#原生部署)僅支援全新安裝。執行時需要 systemd 和獨立的 PostgreSQL 14 或更新版本，向量檢索另需相容的 pgvector 0.8.0 或更新版本。原生套件不含資料庫和可觀測堆疊，也不支援 Compose 的備份、升級與回復指令。

從原始碼起開發堆疊：

```bash
docker compose -f deploy/compose.yaml --env-file deploy/config/dev/compose.env --profile demo up -d --build
```

主控台在 `http://127.0.0.1:5280`；`--profile demo` 會多起示範負載與模擬交換器。

## 架構

```mermaid
flowchart LR
  subgraph Managed[被管環境]
    EH[Edge 主機版<br/>systemd]
    EK[Edge Kubernetes 版<br/>DaemonSet]
    SW[網路設備<br/>SNMP / LLDP]
    APP[業務服務<br/>OTLP]
  end
  subgraph Picus[Picus 平台 · Docker Compose]
    PS[picus<br/>API · 調查 · 融合 · 拓樸 · 主控台]
    PG[(PostgreSQL)]
    OBS[Prometheus · Alertmanager<br/>Loki · Tempo · Grafana]
    OC[OTel Collector]
  end
  EH -->|出站連線 · 回報與任務| PS
  EK -->|出站連線 · 回報與任務| PS
  EH -.->|唯讀採集| SW
  APP --> OC --> OBS
  OBS -->|告警 webhook| PS
  PS --> PG
  PS -->|查詢| OBS
  PS -->|對話與調查| LLM[[大模型服務]]
  PS --> IM[釘釘 · 飛書 · 企業微信]
  User[瀏覽器 / MCP 用戶端] --> PS
```

- **平台**：Go 服務，內嵌建置好的 React 主控台，預設一個連接埠（5280）；中繼資料、記憶、案例都存 PostgreSQL。
- **Edge**：被管機器主動向平台發起出站連線，不需要入站連接埠；平台經 Edge 下發唯讀技能工具、動作與終端。
- **可觀測堆疊**：內建 Prometheus、Alertmanager、Loki、Tempo、Grafana 與 OTel Collector；也可以不裝，接入你已有的（`--no-observability`）。
- 詳見 [docs/蓝图.md](docs/蓝图.md) 與 [docs/设计/](docs/设计/)（簡體中文）。

## 設定要點

Compose 站台的通用設定都在一個 `application.yaml` 裡（安裝目錄下，權限 600），改完執行 `sudo sh /opt/picus/install.sh apply` 生效。規則類的現場補充放 `catalog.d/` 目錄，不進 compose 與 `.env`。

| 想做的事 | 在哪裡 |
|---|---|
| 換連接埠、綁定位址、資料目錄、內網映像倉庫 | `install.sh install` 的 `--port`、`--data-dir`、`--registry` 等選項，詳見 [docs/部署.md](docs/部署.md) 第 3 節 |
| 初始管理員密碼、告警 webhook 權杖 | `security.initial_admin_password`、`security.alert_webhook_token` |
| 告警融合的計分與門檻 | `fusion` 一節；現場覆蓋放 `catalog.d/fusion/` |
| 自動調查的級別、等待時間 | 「設定 → 自動調查」與 `investigation` 一節 |
| 是否允許自批 | `approval.allow_self_approval`（預設關閉） |
| 主機安全的總開關、事件級別、保留天數 | `host_security` 一節 |
| 補充 SNMP 廠商檔案、主機檢查、元件識別、技能操作 | `catalog.d/snmp-profiles/`、`host-checks/`、`components/`、`skill-ops/` |
| 模型 | 「設定 → 模型」 |

完整設定項見 [docs/部署.md](docs/部署.md) 第 16、18 節。

## 已知限制

以下限制適用於 **0.1.7**。

- 鏈路 RTT 的「持續升高」判定依賴故障前至少 30 分鐘的同鏈路歷史；短連線鏈路歷史稀疏時判為基準不足，此時依靠現場取樣與模型推理。
- 工具會依需要載入。若調查預算用盡後仍缺少關鍵證據，報告會保留缺口，可能無法判定根因。
- 異常規則需要至少半天的歷史資料才開始判定；新接入的服務在此之前只有靜態告警。
- 內建規則名稱和註解支援三種語言，在地覆寫的內容保留原文。
- 在未關聯事件的對話裡提出的處置不會出現在該事件的複盤裡。
- 磁碟寫滿時，`HostDiskSpaceCritical` 觸發偏晚（驗收中 10 分鐘內只觸發了 `HostDiskSpaceLow`）；調查的根因缺少檔案級明細。
- 同一台主機上並行的技能工具呼叫會被拒絕，模型會自行重試。
- P4 級別事件（例如 Pod 持續重啟）預設不觸發自動調查。
- 主機檢查產生的事件標題目前只有中文。
- Kubernetes 重建 Pod 後，拓樸可依歸屬將新舊 Pod 關聯至同一工作負載。查看個別 Pod 的歷史時仍須區分新舊執行個體。
- 沒有實測的元件與版本不提供原生唯讀操作，超出已核實範圍時退回診斷查詢；Doris 因測試宿主不滿足條件暫未涵蓋。
- 文件目前只有簡體中文，介面與本頁提供三語。
- 平台不做值班排班、不打包被管主機的指標採集套件，詳見 [docs/蓝图.md](docs/蓝图.md)。

## 文件

| 文件 | 給誰看 |
|---|---|
| [介面導覽](docs/product-tour.zh-TW.md) | 想先看看長什麼樣：每個主要頁面的截圖與說明 |
| [支援的元件與版本](docs/components.zh-TW.md) | 技能工具涵蓋哪些元件、哪些版本、各有多少操作 |
| [使用手冊](docs/使用手册.md) | 使用者：依角色和頁面說明在哪裡、能做什麼、要什麼權限（簡體中文） |
| [部署](docs/部署.md) | 實施與維運：安裝、離線安裝、升級、備份、設定項、Edge 安裝參數、告警規則、TLS（簡體中文） |
| [Edge on Kubernetes](docs/Edge-Kubernetes.md) | 在 Kubernetes 裡以 DaemonSet 部署 Edge（簡體中文） |
| [藍圖](docs/蓝图.md) | 系統架構、調查流程與使用邊界（簡體中文） |
| [技能編寫](docs/技能编写.md) | 編寫自己的技能包（簡體中文） |
| [技能工具邊界](docs/设计/技能工具边界.md) | 技能工具涵蓋清單與唯讀邊界設計（簡體中文） |
| [排障演算法](docs/设计/排障算法.md) | 從證據到根因候選再到報告校驗的完整鏈路（簡體中文） |
| [驗證清單](docs/验证清单.md) | 需要真實環境才能確認的條目與驗證步驟（簡體中文） |
| [更新日誌](CHANGELOG.md) | 每個版本的變化 |

## 路線圖

後續工作朝以下方向推進，版本與日期待定。

- **降低調查成本**。減少重複的上下文與工具結果，讓調查預算優先用於關鍵證據。
- **補齊元件容器實測**：完成 SQL Server、Oracle、MongoDB、etcd、RocketMQ（及 Doris 准入核實）的容器變體實測並納入支援表。
- **首頁最近變更**。補充 Kubernetes 工作負載的版本變更記錄。

## 授權條款

[Apache-2.0](LICENSE)
