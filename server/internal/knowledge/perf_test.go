package knowledge

import (
	"fmt"
	"math/rand"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"
)

var syntheticSentences = []string{
	"MySQL 连接数打满时先看 max_connections 和 Threads_connected。",
	"磁盘使用率超过 90% 时执行 df -h 和 du -sh /var/log/*。",
	"Redis 内存使用率持续升高，检查 maxmemory 与淘汰策略 allkeys-lru。",
	"Kubernetes 节点 NotReady，排查 kubelet 和 containerd 的日志。",
	"nginx 返回 502 Bad Gateway，确认 upstream 的健康检查。",
	"主从延迟超过 30 秒时检查 Seconds_Behind_Master 与大事务。",
	"Kafka 消费积压，观察 consumer lag 和 max.poll.interval.ms。",
	"证书过期前 30 天续期，cert-manager 会自动轮换。",
	"慢查询日志里的 SQL 要加索引或改写，避免全表扫描。",
	"JVM Full GC 频繁，调整 -Xmx 并分析 heap dump。",
	"告警风暴时先按服务聚合，再定位根因。",
	"变更窗口内禁止重启核心数据库，除非审批通过。",
	"网络丢包排查用 mtr 和 tcpdump，关注 10.0.0.1 网关。",
	"Elasticsearch 集群变黄，检查未分配的分片。",
	"值班交接要写清楚未关闭的事件和临时措施。",
	"容量规划按峰值的 1.5 倍预留 CPU 与内存。",
	"日志轮转由 logrotate 负责，配置在 /etc/logrotate.d。",
	"DNS 解析失败时先 dig 一下，再看 resolv.conf。",
	"备份恢复演练每季度一次，记录 RTO 与 RPO。",
	"Prometheus 抓取超时，调大 scrape_timeout 或拆分 job。",
}

var syntheticHeadings = []string{"现象", "影响范围", "排查步骤", "处置", "根因分析", "改进措施", "参考命令", "附录"}

// syntheticDocs builds n Markdown documents of 5 to 8 sections, mixing Chinese and English.
func syntheticDocs(n int) []testFile {
	rng := rand.New(rand.NewSource(7))
	types := []string{"sop", "runbook", "case", "manual"}
	docs := make([]testFile, n)
	for i := range docs {
		var b strings.Builder
		fmt.Fprintf(&b, "---\ntype: %s\nupdated: 2026-%02d-%02d\n---\n# 合成文档 %d：%s\n\n", types[i%4], 1+i%10, 1+i%28, i, string([]rune(syntheticSentences[i%len(syntheticSentences)])[:8]))
		for s := 0; s < 5+rng.Intn(4); s++ {
			fmt.Fprintf(&b, "## %d. %s\n\n", s+1, syntheticHeadings[rng.Intn(len(syntheticHeadings))])
			for p := 0; p < 2; p++ {
				for k := 0; k < 3; k++ {
					b.WriteString(syntheticSentences[rng.Intn(len(syntheticSentences))])
				}
				b.WriteString("\n\n")
			}
		}
		docs[i] = testFile{path: fmt.Sprintf("synthetic/doc-%04d.md", i), data: b.String()}
	}
	return docs
}

func TestSearchSpeedOnAFewThousandDocuments(t *testing.T) {
	env := newTestEnv(t)
	if testing.Short() {
		t.Skip("slow: imports 1500 documents")
	}
	docs := syntheticDocs(1500)
	started := time.Now()
	for i := 0; i < len(docs); i += 100 {
		if response := env.upload("operator", docs[i:min(len(docs), i+100)], nil); response.Failed != 0 {
			t.Fatalf("import failed: %+v", response.Items[0])
		}
	}
	var chunks int
	_ = env.pool.QueryRow(t.Context(), `SELECT count(*) FROM knowledge_chunks`).Scan(&chunks)
	t.Logf("imported %d documents, %d chunks in %v", len(docs), chunks, time.Since(started).Round(time.Millisecond))
	if _, err := env.pool.Exec(t.Context(), `ANALYZE knowledge_chunks`); err != nil {
		t.Fatal(err)
	}

	queries := []string{"连接数", "磁盘", "磁", "max_connections", "max_conn", "MySQL 连接数 打满", "NotReady", "/var/log",
		"nginx 502", "主从延迟", "10.0.0.1", "证书 续期", "MySQL 火星", "完全没有的词"}
	var all []time.Duration
	for _, query := range queries {
		var times []time.Duration
		var total int
		for range 5 {
			begin := time.Now()
			recorder := env.do("viewer", http.MethodGet, "/api/v1/knowledge/search?"+q(query), nil, "")
			times = append(times, time.Since(begin))
			if recorder.Code != http.StatusOK {
				t.Fatalf("%s: %d", query, recorder.Code)
			}
			var response searchResponse
			decode(t, recorder, &response)
			total = response.Total
		}
		all = append(all, times...)
		t.Logf("%-20q %5d documents  median %v", query, total, median(times).Round(100*time.Microsecond))
	}
	m := median(all)
	t.Logf("median over all queries: %v (max %v)", m.Round(100*time.Microsecond), slowest(all).Round(100*time.Microsecond))
	if m >= 100*time.Millisecond {
		t.Fatalf("median search time %v, want under 100ms", m)
	}
}

func median(times []time.Duration) time.Duration {
	sorted := append([]time.Duration(nil), times...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return sorted[len(sorted)/2]
}

func slowest(times []time.Duration) time.Duration {
	var m time.Duration
	for _, d := range times {
		m = max(m, d)
	}
	return m
}
