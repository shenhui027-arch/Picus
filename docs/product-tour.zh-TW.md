# Picus · 介面導覽

[Picus](../README.zh-TW.md) · [简体中文](界面导览.md) · [English](product-tour.en.md) · **繁體中文**

以下畫面使用 `v0.1.5` 主控台在 1920 × 945 的瀏覽器視窗中擷取。演練資料在本機去識別化後重播，對話、呼叫鏈、終端機與主機安全等情境使用模擬範例。部分說明依介面語言改寫。

[值班總覽](#值班總覽) · [觀測總覽](#觀測總覽) · [服務拓撲](#服務拓撲) · [服務詳情](#服務詳情) · [呼叫鏈瀑布圖](#呼叫鏈瀑布圖) · [事件與 AI 調查](#事件與-ai-調查) · [報告匯出與投影片預覽](#報告匯出與投影片預覽) · [AI 助理](#ai-助理) · [知識中心](#知識中心) · [工作流程](#工作流程)

## 值班總覽

先看請求量、錯誤率與 P99 延遲，再對照進行中的事件和資產健康狀態。即使沒有處理中的事件，也能從服務清單發現異常。

![值班總覽](images/zh-TW/overview.png)

<details>
<summary>檢視淺色總覽（簡體中文）</summary>

![檢視淺色總覽（簡體中文）](images/overview-light.png)

</details>

## 觀測總覽

對照流量高峰與服務健康狀態，先判斷變化是否影響多個服務，再選定調查對象。

![觀測總覽](images/zh-TW/observe.png)

## 服務拓撲

點選服務，在右側查看上下游與指標趨勢。切換到架構檢視，核對共用相依元件。近期沒有流量的連線須搭配收集器狀態判讀。

![服務拓撲](images/zh-TW/topology.png)

[查看分層架構圖](images/zh-TW/layers.png)

## 服務詳情

在相同時間範圍內比較吞吐量、錯誤、延遲百分位與 Apdex。切換到端點或執行個體，進一步縮小範圍。

![服務詳情](images/zh-TW/service.png)

## 呼叫鏈瀑布圖

開啟同一筆請求的用戶端與伺服器端跨度。估價請求共耗時 324 ms，其中報價服務的處理時間僅為 0.01 ms。選取跨度可核對操作、位址與回應碼。

![呼叫鏈瀑布圖](images/zh-TW/traces.png)

## 事件與 AI 調查

先讀取根因候選，再核對證據 E22 的 TCP 往返時間。連線延遲升高了，但仍需補查發生在哪個節點。事件復原與人工確認是兩個獨立狀態。

![事件與 AI 調查](images/zh-TW/incident.png)

## 報告匯出與投影片預覽

開啟已發布的調查報告，選擇 16:9 演示預覽。先核對封面、時間範圍與證據，再匯出 PPTX。範例中有三個區塊缺少資料，預覽頁會提醒你在分享前核對。

![報告匯出與投影片預覽](images/zh-TW/slides.png)

## AI 助理

助理隨回答串流生成互動式介面（GenUI），涵蓋 Hero 摘要與 KPI、語意呼叫拓樸、支援雙向跨元件聯動高亮的趨勢圖、多維切換（`ViewSwitch` / `CompareCard`）、參數推演滑桿（`WhatIf`）、受控快捷動作列（`ActionBar`）以及沙箱隔離的自包含機理畫布（`VisualCanvas`），並可一鍵凍結為結構化報告。

![AI 助理](images/zh-TW/assistant.png)

想看完整互動流程？[下載 DeepSeek Flash 對話實錄](https://github.com/shenhui027-arch/Picus/raw/refs/heads/master/docs/images/picus-v0.1.5-deepseek.mp4)，檢視總覽、智慧互動面板、即時 `What-If` 推演、`VisualCanvas` 狀態切換與報告匯出的完整過程。影片介面為簡體中文。

## 知識中心

查看文件來源、檢索片段成長趨勢及已確認的歷史案例。索引狀態會標示目前使用的檢索方式。

![知識中心](images/zh-TW/knowledge.png)

## 工作流程

從預設簡報或工作流程範例開始，檢查觸發條件和後續步驟。寫入操作仍須經過審批。

![工作流程](images/zh-TW/workflows.png)

[Picus](../README.zh-TW.md) · [支援的元件](components.zh-TW.md) · [查看登入頁](images/zh-TW/login.png)
