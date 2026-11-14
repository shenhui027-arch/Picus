// Negation probe for the reranker: 6 pairs of passages that differ in one word (禁止 / 允许, 关闭 / 开启, …).
// For each query the reranker should score the passage that answers it above its opposite.
// A probe written for this PR, not an evaluation set.
//   RERANK_URL=http://127.0.0.1:11435/v1 RERANK_MODEL=bge-reranker-v2-m3 node rerank-negation-probe.mjs > rerank-negation.json
const base = process.env.RERANK_URL || 'http://127.0.0.1:11435/v1';
const model = process.env.RERANK_MODEL || 'bge-reranker-v2-m3';
// [query, the passage that answers it, the passage that says the opposite]
const probes = [
  ['高峰期禁止重启数据库', '业务高峰期禁止重启数据库服务，需走变更审批。', '业务高峰期允许重启数据库服务，需走变更审批。'],
  ['节点需要关闭 swap', 'Kubernetes 节点要关闭 swap，否则 kubelet 无法启动。', 'Kubernetes 节点要开启 swap，否则 kubelet 无法启动。'],
  ['使用率高于90%告警', '磁盘使用率高于 90% 时触发告警。', '磁盘使用率低于 90% 时触发告警。'],
  ['连接数打满要减少 max_connections', '连接数打满时应减少 max_connections。', '连接数打满时应增加 max_connections。'],
  ['证书已经过期了怎么办', '证书已过期时需要立即续期并重载服务。', '证书未过期时不需要续期，定期检查即可。'],
  ['不能直接删除正在写入的日志', '不可以直接删除 /var/log 下正在写入的日志文件。', '可以直接删除 /var/log 下正在写入的日志文件。'],
];
const lead = '运维规范 › 运维规范\n\n'; // the title line every passage carries, as the platform sends it
const out = [];
for (const [query, right, wrong] of probes) {
  const res = await fetch(`${base}/rerank`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ model, query, documents: [lead + right, lead + wrong] }),
  });
  const scores = {};
  for (const r of (await res.json()).results) scores[r.index] = r.relevance_score;
  out.push({ query, right, wrong, right_score: scores[0], wrong_score: scores[1], right_first: scores[0] > scores[1] });
}
console.log(JSON.stringify({ model, right_first: out.filter(o => o.right_first).length, pairs: out.length, probes: out }, null, 1));
