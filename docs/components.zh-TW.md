# 支援的元件與版本

[README](../README.zh-TW.md)

Edge 內建 33 個元件目錄、510 項唯讀操作。下表列出已有完整容器實測紀錄的 28 個目錄、371 項操作（含 MariaDB、Percona、Valkey、OpenSearch 等衍生版本）。「實測版本」是在容器中把目錄裡每個操作的每個變體都實跑通過的版本；沒有實測的版本不在表中，超出已核實範圍時，模型退回診斷查詢（同樣受唯讀策略約束）。涵蓋清單、來源與排除項的完整記錄見[技能工具邊界](设计/技能工具边界.md)（簡體中文）。

| 元件 | 操作數 | 實測版本 | 涵蓋與邊界 |
|---|--:|---|---|
| MySQL / MariaDB / Percona / Galera | 20 | MySQL 5.7, 8.0, 8.4, 9.7, 26.7; MariaDB 10.6, 11.4; PXC 8.0; MySQL 8.4 Group Replication (single member) | 連線、慢查詢與會話、鎖等待與死鎖、複製、緩衝池、表空間、關鍵參數；Galera 補充叢集狀態 |
| PostgreSQL | 20 | 13, 16 (with cascaded standby), 17, 18 | 連線、鎖、複製（主備分變體）、慢語句、膨脹與清理 |
| TiDB | 11 | 7.5, 8.5 | 叢集狀態、熱點、死鎖、慢查詢 |
| TiDB PD | 8 | 7.5, 8.5 | store、region、調度、熱點（路徑白名單） |
| StarRocks | 13 | 3.3, 4.0 | 查詢排隊與運行、匯入、Tablet、節點狀態 |
| ClickHouse | 29 | 22.8, 25.8 | system 表白名單：查詢、合併、複製佇列、磁碟、指標（伺服器端 readonly 不可靠，邊界由 Picus 的 SQL 白名單強制） |
| ProxySQL | 4 | 2.7 | stats / monitor 表白名單，口令表與 reset 表被拒絕 |
| MySQL Router (REST) | 16 | 8.0.32, 8.4.10, 9.5.0 | 程序、路由、中繼資料、連線池 |
| Orchestrator | 38 | 3.1.4, 3.2.4 | 拓樸、複製、復原狀態；會寫狀態的 GET 路徑被排除 |
| Redis / Valkey | 22 | Redis 6, 7, 8 (with cluster); Valkey 8.1, 9.0 | 記憶體與淘汰、慢命令、用戶端、複製、持久化、ACL 日誌；讀業務鍵的命令一律拒絕 |
| Kafka | 13 | 3.7 (ZooKeeper mode), 3.9 (KRaft), 4.1 | broker、controller、主題與分割區、ISR、消費組積壓；只有固定的唯讀管理請求，沒有讀訊息的請求 |
| RabbitMQ | 25 | 3.8, 3.12, 4.1 | 節點、佇列、連線、告警與健康檢查；不取訊息 |
| ZooKeeper | 2 | 3.9 | 四字命令狀態 |
| ZooKeeper AdminServer | 2 | 3.9 | 僅開放 srvr 時的後備 |
| Elasticsearch / OpenSearch | 34 | ES 7.17, 8.19; OpenSearch 1.3, 2.19 | _cat、_cluster、_nodes 類管理路由，強制欄位投影；不放行 _search |
| nginx | 1 | 1.20, 1.28 | stub_status（含 server_tokens off） |
| HAProxy | 3 | 2.2, 3.0, 3.1 | 頁頭版本與統計頁 |
| Nacos | 18 | 1.4.7, 2.4.3, 3.0.3 | 服務、實例、叢集與健康；不讀設定內容 |
| Eureka | 9 | eureka-core 1.10 (Boot 2.7), 2.0 (Boot 3.3) | 應用與實例註冊狀態（JSON / XML） |
| keepalived | 4 | 1.3.9, 2.2.8 | 本機唯讀；不發信號、不寫檔案，auth_pass 與通知腳本參數遮蔽 |
| DolphinScheduler | 12 | 3.1.9, 3.2.2, 3.3.2 | 工作流、任務實例、Worker 心跳 |
| Prometheus | 12 | 2.45, 3.5 | 目標、規則、TSDB 狀態、設定（遮蔽） |
| Alertmanager | 7 | 0.25, 0.28 | 告警、靜默狀態、叢集成員、通知失敗；不寫靜默、不重載 |
| Grafana | 10 | 9.5, 11.0 | 資料來源與儀表板中繼資料；不讀資料來源代理與憑據 |
| Loki | 9 | 2.9, 3.4 | 就緒、環、指標與標籤 |
| Tempo | 9 | 2.3, 2.7 | 就緒、環、狀態與指標 |
| OpenTelemetry Collector | 6 | 0.96, 0.158 | 自身指標與健康 |
| Docker | 14 | 20.10, 27.5 | 本機 socket，GET 白名單；不能 exec、attach、讀環境變數，容器詳情白名單投影 |
| **合計** | **371** | | |

## 通用邊界

- 只連登記過的位址：比對在 DNS 解析之前進行，平台下發的工具只能說元件和連線名。
- 唯讀：SQL 只放行 SELECT、列出的 SHOW 與不帶 ANALYZE 的 EXPLAIN；HTTP 只放行登記的唯讀路徑（GET 不等於唯讀）；讀取會歸零或改變狀態的介面一律拒絕。
- 不讀業務資料；密碼、權杖與金鑰遮蔽；每次呼叫有逾時、列數與位元組上限。
- 結果帶元件、版本與所選變體；「結果為空」與「資料來源未開啟，無法判斷」分開表達。
- 同一次調查、同一連線連續失敗 3 次後，直接寫進缺口。

## 暫未涵蓋

- Doris：測試主機不滿足 BE 的核心參數要求，操作沒有實跑核實，依准入規則暫不納入。
- 另有 139 項操作已納入目錄，尚未完成所有變體的容器驗證。 SQL Server (42), Oracle (42), MongoDB (16), etcd (10), RocketMQ (29).
- 各元件的「暫不涵蓋」細項（例如 Grafana 9.x 資料來源健康探測、Tempo 2.7 以前的 overrides、Loki 2.9 索引流量、keepalived 的 journald）見[技能工具邊界](设计/技能工具边界.md)。

## 現場補充

操作目錄可在 `catalog.d/skill-ops/` 下補充，格式與內建一致；不合規的變體會在載入時報出檔名與欄位。詳見[部署](部署.md)第 17、18 節與[技能編寫](技能编写.md)（簡體中文）。
