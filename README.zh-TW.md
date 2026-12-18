<div align="center">

<img src="web/public/favicon.svg" alt="" width="72" height="72">

# Picus

[English](README.en.md) | [简体中文](README.md) | 繁體中文

**告警一響，AI 沿著拓樸取證，把「根因、證據、還缺什麼」擺到你面前。結論人工確認，操作人工審批。**

[![version](https://img.shields.io/badge/version-v0.1.3-2EA44F?style=flat)](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.3)
[![server](https://img.shields.io/badge/server-Go%201.27-00ADD8?style=flat&logo=go&logoColor=white)](server/go.mod)
[![web](https://img.shields.io/badge/web-React%2019%20%C2%B7%20TypeScript-2F74C0?style=flat&logo=react&logoColor=white)](web/package.json)
[![database](https://img.shields.io/badge/database-PostgreSQL-4169E1?style=flat&logo=postgresql&logoColor=white)](docs/蓝图.md)
[![observability](https://img.shields.io/badge/observability-Prometheus%20%C2%B7%20Loki%20%C2%B7%20Tempo-E6522C?style=flat&logo=prometheus&logoColor=white)](docs/部署.md)
[![edge](https://img.shields.io/badge/edge-systemd%20%C2%B7%20Kubernetes-326CE5?style=flat&logo=kubernetes&logoColor=white)](docs/Edge-Kubernetes.md)
[![deploy](https://img.shields.io/badge/deploy-Docker%20Compose%20%C2%B7%20offline-2496ED?style=flat&logo=docker&logoColor=white)](docs/部署.md)
[![i18n](https://img.shields.io/badge/UI-%E7%AE%80%E4%BD%93%20%C2%B7%20%E7%B9%81%E9%AB%94%20%C2%B7%20English-8A63D2?style=flat)](docs/product-tour.zh-TW.md)

[從告警到處置](#從告警到處置) · [為什麼選 Picus](#為什麼選-picus) · [特色能力](#特色能力) · [截圖](#截圖) · [支援的元件與版本](#支援的元件與版本) · [快速開始](#快速開始) · [架構](#架構) · [已知限制](#已知限制) · [文件](#文件) · [路線圖](#路線圖) · [更新日誌](CHANGELOG.md)

</div>

Picus（啄木鳥）是自架、純內網可用的智慧維運平台。它接入你已有的 Prometheus、Loki、Tempo、Alertmanager、Grafana，把主機、容器、Kubernetes、網路設備、資料庫與中介軟體、服務**自動連成一張即時拓樸**；告警一來，AI 沿著拓樸與證據一路查下去，給出**帶引用號的根因報告**；證據不夠時，它直接寫出「還缺什麼」，而不是編一個答案。

![事件詳情：根因報告、根因候選、推翻嘗試與帶引用號的證據，右上角標明用時、工具呼叫次數與 token](docs/images/zh-TW/incident.png)

> [!NOTE]
> Picus 目前最新正式發布為 **v0.1.3**（平台與 Edge 同為 `0.1.3`，主分支正持續推進 `0.1.4-rc` 迭代）：真實模型 17 題回放通過率已升至 **95.8%**（根因命中 42/42），支援調查中即時併入新事件與模型不可用時的「僅演算法」報告；拓樸提供架構（含編輯模式）、鏈路、部署三類視圖；Edge 依機器自動合併並支援容器內 RTT 取樣；新增變更沉澱成技能、週期基準與緩慢成長異常規則包、呼叫鏈火焰圖與跨主機終端工作台（60 秒斷線續連、廣播輸入）。變更見[更新日誌](CHANGELOG.md)，安裝包見 [Releases](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.3)。介面提供簡體中文、繁體中文與 English 三種語言。`docs/` 下的產品文件目前為簡體中文，截圖中的報告與對話內容是模型輸出的簡體中文。

## 從告警到處置

Picus 把一次故障處理拆成四段，每一段都有據可查。

| 發現 | 關聯 | 調查 | 處置 |
|---|---|---|---|
| **拓樸自動生成**<br>呼叫鏈、Edge、SNMP / LLDP / ARP、Kubernetes 四類來源融合成一張圖；服務下線立刻顯示「斷開」，影響面一眼可見。不用手工畫圖，也不用維護 CMDB。 | **一個故障只查一次**<br>相關告警依拓樸、呼叫依賴、同主機等關係**融合成故障組**，一組只調查一次；報告給出根因物件、候選排序，並交代同期告警的關係。 | **有證據才下結論**<br>每條依據帶引用號，可展開原始結果；AI 先嘗試**推翻**排第一的候選，證據不足就寫「無法確定」並列出缺口。 | **改動全部人工審批**<br>清理檔案、重啟服務、遠端終端都是審批單；終端按時間窗開出，**全程錄製、可回放**，申請 root 的終端不能自批。 |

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

### 拓樸：自動識別，斷開即顯示

![拓樸呼叫流視圖：沿呼叫方向由左到右排布，連線上的數字是承載的呼叫數，紅色高亮是影響鏈路，虛線表示已斷開](docs/images/zh-TW/topology.png)

![拓樸分層視圖：按主機分組的服務、中介軟體與工作負載，應用分組框內的元件按層擺放](docs/images/zh-TW/topology-layers.png)

- **四類來源，自動融合**：呼叫鏈服務圖、Edge 回報（程序、監聽連接埠、連線、LLDP、ARP、容器）、SNMP、Kubernetes。同一個中介軟體被呼叫鏈和 Edge 同時看到，會合併成一個節點。
- **斷開即顯示**：超過來源新鮮度視窗沒再被看到的連線立刻變成灰色虛線並標「下線」；來源本身看不了（Edge 離線、查詢失敗）時標「無法確認」，而不是誤報斷開。
- **影響面**：從任意節點查看上下游，節點面板直達指標、日誌與呼叫鏈；承載流量的連線會顯示「最後一次流量」。
- **多種視圖，同一份資料**：提供架構視圖（支援拖曳版面配置、改名、隱藏、合併與歸入應用的編輯模式）、鏈路視圖與部署視圖，健康分正常、異常、無法確認三檔，沒有呼叫關係的孤立元件可摺疊收起；不同視圖的影響鏈路來自同一份計算，切換視圖不會得出兩種結論。
- **廠商檔案**：SNMP / LLDP 識別的設備依內建廠商檔案歸類，現場可用 `catalog.d/snmp-profiles/` 補充。

### AI 調查：告警融合 + RCA 演算法 + 多專家取證

![另一起事件的根因報告：定位到被拒絕的 webhook 通知，並逐條列出帶引用號的依據](docs/images/zh-TW/incident-2.png)

- **先演算法、後模型**：告警進來先不呼叫模型，系統把日誌、指標、呼叫鏈提煉成證據，用 RCA 演算法排出**根因候選**（含異常起點、呼叫鏈錯誤摘要），模型在候選上解釋、取捨、補查，最後由系統**校驗**模型提交的報告。
- **故障組**：同一物件、拓樸相鄰、呼叫依賴、同一主機、網路相連、標籤與時間接近，各有分數，夠了併入同組；自動調查以組為單位，並先等相關告警到齊再開始。報告裡的「同期告警」寫明它們與這次故障的關係：起因、同一根因的表現、無關、判斷不了。
- **多專家取證**：協調者加 SRE、網路、資料庫三個專家智慧體，呼叫的每個工具都留痕。
- **不確定就說不確定**：基線不足、證據衝突或演算法候選沒命中時，報告寫「根因不在演算法候選中」或「無法確定」，並給出缺口，人工決定下一步。
- **結論人工確認**：報告標「待確認」，點「確認根因」「不是這個原因」或「重新分析」；確認後的報告還能存為知識庫案例。
- **可回歸**：`picus eval` 用內建的 12 道模擬題與匯出的真實調查回放，改了提示詞或換了模型之後可以回歸調查品質。
- **延遲類故障取傳輸層證據**：延遲類告警進來，系統自動執行「介面延遲升高排查」技能自帶的唯讀指令碼，在呼叫端、接收端或代理段取 TCP RTT；Edge 每分鐘記錄各鏈路的 RTT，調查取故障前同一鏈路的逐分鐘歷史，按「持續偏離」判定，而不是看一眼就下結論；跨對端、連接埠聚合的資料只當旁證。呼叫端在容器裡看不到時，改在接收端取樣；主備代理取同一實例。驗收中 F-07（MySQL 網路延遲 300ms）根因判對。
- **取證交給指令碼，不靠提示詞叮嚀**：模型容易漏做的診斷動作，改成技能指令碼加「按條件自動執行」；Edge 內建的技能指令碼按 SHA-256 白名單預設放行，只執行雜湊一致的內建唯讀指令碼，自訂指令碼仍要明確開啟 `--allow-skill-scripts`。
- **品質有數**：真實模型 17 題回放通過率由 84.3% 升至 95.8%，根因命中 42/42；工具透過 `search_tools` 依需載入。時序證據會標出資料缺口並禁止跨缺口推斷；調查進行中新併入故障組的告警會即時送進正在跑的調查，模型不可用時仍會給出「僅演算法」報告。

### 頁面產物：報告就是頁面，匯出即可貼 PPT

![報告看板：標題即結論，下面是依據、缺口、核驗數，以及排序、時間線與屬性面板](docs/images/zh-TW/report.png)

| | |
|---|---|
| ![報告畫廊：調查報告、簡報、對話生成的看板集中在一處，每張卡片是頁面縮圖](docs/images/zh-TW/reports.png) | ![16:9 匯出視圖：一頁一個結論，淺色主題，可下載離線 HTML 或另存為 PDF](docs/images/zh-TW/report-slides.png) |

- **痛點**：調查結論散在聊天記錄和長文裡，寫週報要重新整理，貼進 PPT 還得手工截圖。
- **做法**：調查報告、簡報和對話裡生成的看板，都做成由積木塊拼成的結構化頁面；標題就是結論，依據帶真實查詢結果。頁面進畫廊，可比對版本差異、訂閱、存成個人範本。
- **匯出**：單個面板可匯出 2x PNG 或 SVG；整份可匯出 16:9 多頁 HTML 或 PDF，淺色主題，直接貼進 PPT。
- **差異**：頁面由工作流的「生成頁面」步驟與簡報預設按計畫產出，不用人手排版；內容來自查詢結果，不是模型自由發揮的文字。

### 有跡可循：每個說法都能追到出處

![AI 助手：唯讀技能工具查詢 MySQL，回答裡的每個數字都帶 [E4] 這樣的引用號，並單列「未能確認的部分」](docs/images/zh-TW/assistant.png)

| | |
|---|---|
| ![文件檢索：關鍵字命中 Runbook，右側讀出整節](docs/images/zh-TW/docsearch.png) | ![知識庫問答：回答依 Runbook 步驟列出，事實帶 [E1] 引用號，並要求補充應用名稱與時間窗](docs/images/zh-TW/assistant-kb.png) |

- **引用號**：調查報告與對話回答裡，事實後面跟 `[E4]` 這樣的證據號，對應本次取回的原始工具結果，可展開核對。
- **知識庫只作參考**：Runbook、SOP、歷史案例可檢索，命中後讀出整節；AI 被要求拿這次的指標、日誌、呼叫鏈去核對，與證據衝突時以證據為準。支援 Markdown、純文字、Word、PDF，離線關鍵字檢索，可選向量語意檢索。
- **程式碼圖譜與版本追溯**：程式碼倉庫作為唯讀來源，建 Go、Python、JavaScript、TypeScript、Java 的程式碼圖譜，可查定義、查引用，依版本即時讀取原始碼，做版本比較與引入、修復追溯；報告依提交、檔案與行號連結回出處。
- **復盤沉澱**：事件恢復後可寫復盤，AI 起草、人確認，再存為知識庫案例，下一次調查會檢索到相似歷史。

### 終端申請、審批與錄影回放

![遠端終端：每個申請顯示設備、申請人、審批人、登入使用者（root 有醒目標記）、時間窗與會話數](docs/images/zh-TW/terminal.png)

| | |
|---|---|
| ![審批中心：目錄動作與終端申請在同一處審批，狀態一目了然](docs/images/zh-TW/approvals.png) | ![錄影回放：依時間軸重放會話裡敲過的命令與輸出](docs/images/zh-TW/terminal-replay.png) |

- **申請 → 審批 → 時間窗**：在已開啟終端的 Edge 主機上申請一個時間窗，審批通過後才開出互動式 shell；可依 Edge 的設定允許上傳、下載。
- **全程錄製、可回放**：每個會話都被錄製，可回放，管理員也可強制結束會話。
- **root 有專門的把關**：登入使用者是 root、或屬於 docker、wheel 這類等同 root 的群組時，必須明確勾選「允許 root」，列表上以 root 標記顯示；預設禁止自批，申請 root 的終端即使開啟自批也不能自己批。
- **審批中心統一管理**：目錄動作（重啟服務、清理舊檔案、收集診斷資訊）、終端申請、外部 MCP 寫工具呼叫，都在同一處審批，24 小時未處理自動過期，並記入稽核。

### Edge 原生唯讀技能工具：不裝用戶端，依版本自適應

![技能：43 個內建技能，每張卡片列出它會用到的工具與啟用狀態](docs/images/zh-TW/skills.png)

- **不用在主機上裝 mysql、redis-cli、kafka 命令列**：Edge 程序內建 Redis、MySQL 協定、PostgreSQL、Kafka、ZooKeeper 與 HTTP 的原生用戶端。元件跑在容器裡、主機很精簡，也能連。
- **依版本區間維護**：操作是「元件 → 操作 → 變體」，變體帶版本區間與特徵（如 MySQL / MariaDB / Galera、Redis / Valkey、Kafka KRaft / ZooKeeper）；Edge 取一次版本後選變體，結果頭寫明元件、版本與所選變體。
- **模型可以自己寫查詢，但邊界由框架守**：每個元件有診斷查詢入口；SQL 只放行 SELECT、列出的 SHOW 與不帶 ANALYZE 的 EXPLAIN；HTTP 只放行登記的唯讀路徑；不讀業務資料，密碼與權杖被遮蔽；連續失敗 3 次後直接「寫進缺口」，不死循環。
- **只連登記過的位址**：位址比對在 DNS 解析之前進行，平台下發的工具只能說元件和連線名，給不了位址。
- **43 個內建技能**，依 Agent Skills 規範以目錄載入，可上傳自建技能包。

### 主機安全與巡檢：只偵測、不處置

![主機安全：依級別與類別列出隱患，點開看證據、基線與關聯拓樸](docs/images/zh-TW/security.png)

- Edge 依規則唯讀地掃描主機，分安全、故障、異常、惡意程式四類，涵蓋 OOM 殺程序、敏感連接埠對外監聽、作業系統已停止維護、SSH 允許 root 直接登入等；每條隱患帶證據與基線，可「確認為正常」「忽略」或複查。
- 回報門檻與定級可在介面調整，也可寫進 `catalog.d/host-checks/`。
- 定時巡檢與報告、工作流（手動 / 事件 / 定時觸發，動作走審批）、IM 機器人（釘釘、飛書、企業微信）、MCP（接入外部服務，本平台的唯讀工具也以 MCP 對外提供）。

![工作流執行：手動觸發，並行查裝置與事件，再由 AI 彙總成簡報；每個節點顯示執行狀態](docs/images/zh-TW/workflow-run.png)

### 不挑環境

- **純內網離線安裝**：平台與 Edge 都有離線包；K8s 版 Edge 映像（amd64 與 arm64）隨發布包提供。
- **Edge 相容多種 Linux**：主機版支援 CentOS 7 等舊系統，也支援新系統；按能力探測，不依賴某個發行版的特性。
- **複用你已有的監控**：專業指標取自你的 Prometheus 與 Grafana，Picus 不打包也不重寫採集套件。
- **三語介面**：簡體中文、繁體中文、English。

## 截圖

| 首頁 | 拓樸 |
|---|---|
| ![首頁：進行中的事件、活躍告警、資產健康與最近變更](docs/images/zh-TW/home.png) | ![拓樸：多源融合的服務、中介軟體與連線](docs/images/zh-TW/topology.png) |
| **事件與調查報告** | **AI 助手** |
| ![事件詳情中的根因報告](docs/images/zh-TW/incident.png) | ![對話回答帶引用號與缺口](docs/images/zh-TW/assistant.png) |
| **主機詳情** | **服務監控** |
| ![主機詳情：指標趨勢、事件、重啟記錄、主機安全與最近變更](docs/images/zh-TW/host.png) | ![服務監控：請求量、錯誤率、P99 延遲與未接入呼叫鏈的元件存活判斷](docs/images/zh-TW/services.png) |
| **Kubernetes** | **遠端終端** |
| ![Kubernetes 概覽：節點就緒、Pod、工作負載健康與近期警告事件](docs/images/zh-TW/kube.png) | ![遠端終端：審批時間窗與 root 標記](docs/images/zh-TW/terminal.png) |
| **技能** | **主機安全** |
| ![43 個內建技能](docs/images/zh-TW/skills.png) | ![主機安全隱患列表](docs/images/zh-TW/security.png) |
| **呼叫鏈** | **登入頁** |
| ![呼叫鏈：依服務、狀態、耗時篩選，下方展示跨度瀑布](docs/images/zh-TW/traces.png) | ![登入頁](docs/images/zh-TW/login.png) |
| **知識庫** | **文件檢索** |
| ![知識庫：匯入的 Runbook 與 SOP，顯示類型、維護人與索引狀態](docs/images/zh-TW/knowledge.png) | ![文件檢索：關鍵字命中，右側讀出整節](docs/images/zh-TW/docsearch.png) |
| **審批中心** | **工作流執行** |
| ![審批中心：待審、已完成與已過期的動作和終端申請](docs/images/zh-TW/approvals.png) | ![工作流：手動觸發、並行取數、AI 彙總，節點顯示執行狀態](docs/images/zh-TW/workflow-run.png) |
| **終端會話** | **錄影回放** |
| ![終端會話：申請、審批、登入使用者與終端線上狀態](docs/images/zh-TW/terminal-session.png) | ![錄影回放：依時間軸重放會話](docs/images/zh-TW/terminal-replay.png) |
| **報告畫廊** | **報告看板** |
| ![報告畫廊：調查報告、簡報與對話看板的縮圖](docs/images/zh-TW/reports.png) | ![報告看板：結論、依據、缺口、排序與時間線](docs/images/zh-TW/report.png) |
| **16:9 匯出視圖** | **服務 APM** |
| ![16:9 匯出視圖：一頁一個結論，可下載離線 HTML 或另存為 PDF](docs/images/zh-TW/report-slides.png) | ![服務 APM：請求、錯誤率、P95 延遲、Apdex、延遲熱力圖與端點排行](docs/images/zh-TW/apm.png) |
| **觀測總覽** | **拓樸分層視圖** |
| ![觀測總覽：拓樸、服務健康與資料來源的概況](docs/images/zh-TW/overview.png) | ![拓樸分層視圖：按主機與層分帶的服務、中介軟體與工作負載](docs/images/zh-TW/topology-layers.png) |

每個主要頁面的說明見[介面導覽](docs/product-tour.zh-TW.md)。截圖取自一套真實的驗收環境，主機名稱與 IP 已替換；主控台介面目前只有深色主題，報告匯出為淺色主題。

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

前置條件：Linux（x86_64 或 aarch64）、Docker Engine 20.10+ 與 compose 外掛 2.24+；記憶體 4 GB（不裝內建可觀測堆疊時 2 GB），資料碟可用 20 GB。被管機器不需要開任何入站連接埠，只需能連到主控台位址。

從 [Releases](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.3) 下載 `picus-0.1.3-linux-amd64.tar.gz`，用附件裡的 `.sha256` 核對，然後：

```bash
tar xzf picus-0.1.3-linux-amd64.tar.gz && cd picus-0.1.3-linux-amd64
sudo sh install.sh install
```

**純內網離線**：把 `picus-0.1.3-linux-amd64.tar.gz`、`picus-0.1.3-images-amd64.tar.gz` 及它們的 `.sha256` 拷進內網，執行：

```bash
sudo sh install.sh install --bundle picus-0.1.3-images-amd64.tar.gz
```

裝好後，瀏覽器開啟 `http://<伺服器位址>:5280`，以 `admin` 登入。`application.yaml` 裡的 `security.initial_admin_password` 留空時，初始密碼是產品預設值 `123456`，**請登入後立刻修改**。接著在「設定 → Edge 代理」產生一次性權杖，在被管機器上執行頁面給出的安裝命令；在「設定 → 模型」設定大模型，調查與對話才會啟用。

Kubernetes 節點可用 DaemonSet 部署 Edge，離線映像為 `picus-edge-0.1.3-oci.tar`，步驟見 [docs/Edge-Kubernetes.md](docs/Edge-Kubernetes.md)。同一節點可同時裝主機版和 DaemonSet 版，平台歸成一台裝置並自動分工，見[同一節點裝兩種 Edge](docs/部署.md#同一节点装两种-edge)。連接埠、資料目錄、備份與還原、升級、解除安裝、TLS、Edge 安裝參數見 [docs/部署.md](docs/部署.md)（簡體中文）。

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

所有通用設定都在一個 `application.yaml` 裡（安裝目錄下，權限 600），改完執行 `sudo sh /opt/picus/install.sh apply` 生效；規則類的現場補充放 `catalog.d/` 目錄，不進 compose 與 `.env`。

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

以下是目前版本（0.1.3+ / 0.1.4-rc 基線）已知的限制：

- 鏈路 RTT 的「持續升高」判定依賴故障前至少 30 分鐘的同鏈路歷史；短連線鏈路歷史稀疏時判為基準不足，此時依靠現場取樣與模型推理。
- 工具已改為依需載入並將單次調查平均輸入壓縮到約 32 萬 token（含快取），但仍高於 25 萬以下的目標；個別調查首輪會在 token 預算內得不出結論，由補充調查補上；`v0.1.3` 在首輪前依模型上下文進一步裁剪預取內容，持續最佳化中。
- 異常規則需要至少半天的歷史資料才開始判定；新接入的服務在此之前只有靜態告警。
- 內建規則包的名稱與註解只有簡體中文。
- 在未關聯事件的對話裡提出的處置不會出現在該事件的複盤裡。
- 磁碟寫滿時，`HostDiskSpaceCritical` 觸發偏晚（驗收中 10 分鐘內只觸發了 `HostDiskSpaceLow`）；調查的根因缺少檔案級明細。
- 同一台主機上並行的技能工具呼叫會被拒絕，模型會自行重試。
- P4 級別事件（例如 Pod 持續重啟）預設不觸發自動調查。
- 主機檢查產生的事件標題目前只有中文。
- Kubernetes 裡 Deployment 的 Pod 重建後，拓樸中出現新節點，舊節點顯示下線，前後的歷史不連在一起。
- 沒有實測的元件與版本不提供原生唯讀操作，超出已核實範圍時退回診斷查詢；Doris 因測試宿主不滿足條件暫未涵蓋。
- 主控台介面目前只有深色主題（報告匯出為淺色主題）。
- 文件目前只有簡體中文，介面與本頁提供三語。
- 平台不做值班排班、不打包被管主機的指標採集套件，詳見 [docs/蓝图.md](docs/蓝图.md) 第 8 節。

## 文件

| 文件 | 給誰看 |
|---|---|
| [介面導覽](docs/product-tour.zh-TW.md) | 想先看看長什麼樣：每個主要頁面的截圖與說明 |
| [支援的元件與版本](docs/components.zh-TW.md) | 技能工具涵蓋哪些元件、哪些版本、各有多少操作 |
| [使用手冊](docs/使用手册.md) | 使用者：依角色和頁面說明在哪裡、能做什麼、要什麼權限（簡體中文） |
| [部署](docs/部署.md) | 實施與維運：安裝、離線安裝、升級、備份、設定項、Edge 安裝參數、告警規則、TLS（簡體中文） |
| [Edge on Kubernetes](docs/Edge-Kubernetes.md) | 在 Kubernetes 裡以 DaemonSet 部署 Edge（簡體中文） |
| [藍圖](docs/蓝图.md) | 產品定位、架構、里程碑與現況（簡體中文） |
| [技能編寫](docs/技能编写.md) | 編寫自己的技能包（簡體中文） |
| [技能工具邊界](docs/设计/技能工具边界.md) | 技能工具涵蓋清單與唯讀邊界設計（簡體中文） |
| [排障演算法](docs/设计/排障算法.md) | 從證據到根因候選再到報告校驗的完整鏈路（簡體中文） |
| [驗證清單](docs/验证清单.md) | 需要真實環境才能確認的條目與驗證步驟（簡體中文） |
| [更新日誌](CHANGELOG.md) | 每個版本的變化 |

## 路線圖

`v0.1.2` 與 `v0.1.3` 已落地變更沉澱成技能、依需工具載入、Edge 依機合併與容器內 RTT 取樣、週期基準與緩慢成長異常規則包、呼叫鏈火焰圖、跨主機終端工作台及自動化資料保留。下一階段（`0.1.4` 方向，只列方向，不承諾日期）：

- **繼續壓縮調查成本**：進一步收緊上下文與工具結果，目標是將單次調查平均輸入降至 25 萬 token 以下，並減少首輪預算耗盡情況。
- **規則包多語言**：為內建異常規則包的名稱與註解補充繁體中文與英文文案。
- **補齊元件容器實測**：完成 SQL Server、Oracle、MongoDB、etcd、RocketMQ（及 Doris 准入核實）的容器變體實測並納入支援表。
- **生態與記錄完善**：補充「最近變更」對 Kubernetes 工作負載版本變化的記錄，並支援在審批門控制下於工作流與事件調查中呼叫外部 MCP 寫工具。
