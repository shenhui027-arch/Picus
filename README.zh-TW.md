# Picus

**自架式 AI 維運平台。** 收到告警時，在同一個事件頁面查看受影響的服務、調查過程與原始證據。AI 提出可能的根因，由值班人員決定是否確認。

[简体中文](README.md) · [English](README.en.md) · **繁體中文**

[介面導覽](docs/product-tour.zh-TW.md) · [快速開始](#快速開始) · [支援的元件](docs/components.zh-TW.md) · [部署手冊](docs/部署.md) · [更新紀錄](CHANGELOG.md) · [Apache-2.0](LICENSE)

![Picus 深色總覽，顯示請求與失敗趨勢、事件、服務及資產健康狀態](docs/images/zh-TW/overview.png)

**0.1.4 發布基準** · 導覽取自 `0.1.4-rc.42`，正式版尚未發布。主控台支援深色與[淺色](docs/images/overview-light.png)兩種主題。

## 一次慢請求，三項證據

估價介面的回應時間從約 5 ms 增至 324 ms，仍然回傳 HTTP 200。若只看錯誤率，很容易錯過這次異常。

1. **沿著拓撲找出下游。** 從 `estimate` 追蹤到 `quote`，分別檢視服務相依性、部署位置與近期流量。
2. **開啟呼叫鏈。** 在同一筆請求中，用戶端等待了 324 ms，伺服器端處理只花了 0.01 ms。[查看瀑布圖](docs/images/zh-TW/traces.png)
3. **核對調查證據。** 目標連線的 TCP 往返時間達 160.5 ms，未觀察到重傳。現有證據指向傳輸延遲，仍無法定位到確切的網路節點。事件頁保留這項證據缺口，供人員覆核。

![AI 調查中的根因候選、證據缺口、工具查詢與事件時間軸](docs/images/zh-TW/incident.png)

這是經過去識別化的網路延遲演練。[完整導覽](docs/product-tour.zh-TW.md)示範如何從服務圖表進入調查、向助理追問，再將已確認的結論整理成案例。

## 快速開始

在隔離的開發環境中，從儲存庫根目錄執行下列指令。需要 Docker 與 Compose 外掛，首次建置會下載相依套件與映像檔。

```bash
docker compose -f deploy/compose.yaml --env-file deploy/config/dev/compose.env --profile demo up -d --build
```

開啟[本機主控台](http://127.0.0.1:5280)，依照[部署手冊第 5 節](docs/部署.md)首次登入並立即變更初始密碼。示範設定會產生模擬流量，預設連接埠可能對區域網路開放。正式安裝、離線部署、升級及回復請依部署手冊操作。

## 如何接入

| 元件 | 用途 |
| --- | --- |
| 平台 | Go 服務內嵌 React 主控台，使用 PostgreSQL 儲存事件、報告和設定。 |
| 可觀測資料 | 可使用隨附的 Prometheus、Alertmanager、Loki、Tempo、Grafana 與 OpenTelemetry Collector，或接入現有資料來源。 |
| Edge | 從受管主機主動連線至平台，收集資源與拓撲資訊。主機無須為 Edge 開放入站連接埠。 |
| AI 與審批 | 在設定中選擇模型。啟用前請確認哪些查詢結果可以傳給供應商。寫入操作須經審批，執行過程留有稽核紀錄。 |

## 已知限制

- 若近期沒有呼叫鏈樣本，流量可能顯示為未知。請搭配主機心跳和收集器狀態判斷服務是否離線。
- 缺少歷史基準、指標或目標連線時，調查可能無法得出結論。AI 建議須由人員覆核。
- 原生唯讀工具受元件版本限制，詳見[實測範圍](docs/components.zh-TW.md)。介面支援三種語言，部分內建規則與維運文件仍為簡體中文。

## 文件

[使用手冊](docs/使用手册.md) · [部署與備份](docs/部署.md) · [Kubernetes 上的 Edge](docs/Edge-Kubernetes.md) · [撰寫技能](docs/技能编写.md) · [調查取證](docs/设计/RC42调查取证.md) · [開發約定](docs/开发约定.md)

Picus 採用 [Apache License 2.0](LICENSE)。第三方相依套件與隨附資料保留各自的授權條款。
