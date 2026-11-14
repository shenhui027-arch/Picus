嵌入：bge-m3 @ host.docker.internal:11434；381 个片段建索引用了 550 秒（每秒 0.7 条）

| 方法 | 第 1 名（53） | 前 5 名（53） | MRR@10 | nDCG@10 | 零结果 | 负例返回空（3） | 丢掉关键词前 5 的命中 | 原词 / 智能体查询名次变差 | 查询中位耗时 | 实际重排的查询 |
|---|---|---|---|---|---|---|---|---|---|---|
| hybrid | 42 | 53 | 0.875 | 0.845 | 0 | 0 | 0 | 1 | 253 ms | 0 |
| hybrid+rerank | 39 | 52 | 0.834 | 0.818 | 0 | 0 | 1 | 1 | 5030 ms | 22 |
| keyword | 33 | 42 | 0.679 | 0.649 | 7 | 0 | 0 | 0 | 10 ms | 0 |
| keyword+rerank | 30 | 41 | 0.653 | 0.617 | 7 | 0 | 1 | 3 | 1203 ms | 41 |

逐条名次（0 = 前 10 名里没有答案）：
- A原词 `Too many connections`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- A原词 `max_connections`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- A原词 `innodb_buffer_pool_size`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- A原词 `lsof +L1`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- A原词 `mem_fragmentation_ratio`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- A原词 `NotReady kubelet`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=2
- A原词 `certbot renew`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- A原词 `1040`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- A原词 `LAG rebalance`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- A原词 `10.20.1.11`: hybrid=5 hybrid+rerank=5 keyword=3 keyword+rerank=1
- A原词 `SET PERSIST`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=2
- B口语整句 `数据库连接满了怎么办`: hybrid=2 hybrid+rerank=2 keyword=0 keyword+rerank=0
- B口语整句 `磁盘满了`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- B口语整句 `redis 内存快满了`: hybrid=1 hybrid+rerank=2 keyword=1 keyword+rerank=1
- B口语整句 `证书快过期了怎么换`: hybrid=2 hybrid+rerank=2 keyword=0 keyword+rerank=0
- B口语整句 `节点挂了`: hybrid=2 hybrid+rerank=4 keyword=0 keyword+rerank=0
- B口语整句 `消息堆积消费不过来`: hybrid=1 hybrid+rerank=1 keyword=0 keyword+rerank=0
- B口语整句 `下单接口超时`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- B口语整句 `删了文件空间没释放`: hybrid=1 hybrid+rerank=1 keyword=0 keyword+rerank=0
- B口语整句 `pod 一直被驱逐`: hybrid=2 hybrid+rerank=1 keyword=2 keyword+rerank=1
- C同义 `MySQL 连接耗尽`: hybrid=4 hybrid+rerank=2 keyword=0 keyword+rerank=0
- C同义 `硬盘空间不足`: hybrid=1 hybrid+rerank=1 keyword=0 keyword+rerank=0
- C同义 `缓存内存超限`: hybrid=2 hybrid+rerank=5 keyword=0 keyword+rerank=0
- C同义 `SSL 证书更新`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- C同义 `Kafka 消费延迟`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- C同义 `数据库上线变更流程`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- D缩写 `k8s 节点不可用`: hybrid=5 hybrid+rerank=1 keyword=0 keyword+rerank=0
- D缩写 `OOM`: hybrid=2 hybrid+rerank=2 keyword=4 keyword+rerank=4
- D缩写 `DDL`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=2
- D缩写 `Kubernetes`: hybrid=1 hybrid+rerank=7 keyword=1 keyword+rerank=6
- E中英混用 `redis 大key 怎么查`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- E中英混用 `kafka rebalance 频繁`: hybrid=1 hybrid+rerank=2 keyword=1 keyword+rerank=2
- E中英混用 `mysql 慢查询 kill`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- E中英混用 `nginx reload 证书`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- F错别字 `msyql 连接数`: hybrid=1 hybrid+rerank=3 keyword=1 keyword+rerank=3
- F错别字 `kubelte 重启`: hybrid=1 hybrid+rerank=3 keyword=5 keyword+rerank=3
- F错别字 `磁盘写慢`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- F错别字 `证书续其`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- F错别字 `redis 内纯`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- G跨语言 `disk full`: hybrid=1 hybrid+rerank=1 keyword=3 keyword+rerank=1
- G跨语言 `certificate renewal`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- G跨语言 `consumer lag`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- G跨语言 `node not ready`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- G跨语言 `database connection pool exhausted`: hybrid=1 hybrid+rerank=1 keyword=3 keyword+rerank=1
- H告警原文 `主机 10.0.3.7 磁盘 /data 空间不足`: hybrid=4 hybrid+rerank=4 keyword=10 keyword+rerank=10
- H告警原文 `主机 10.0.3.7 的 /data inode 不足`: hybrid=1 hybrid+rerank=1 keyword=5 keyword+rerank=5
- H告警原文 `主机 10.0.3.7 磁盘 /var 即将写满`: hybrid=1 hybrid+rerank=1 keyword=4 keyword+rerank=4
- H告警原文 `服务 order-api 延迟升高`: hybrid=2 hybrid+rerank=2 keyword=0 keyword+rerank=0
- H告警原文 `服务 order-api 错误率升高`: hybrid=1 hybrid+rerank=1 keyword=2 keyword+rerank=2
- I智能体关键词 `mysql 连接数 打满`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- I智能体关键词 `磁盘 inode`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- I智能体关键词 `redis 内存 淘汰`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=2
- I智能体关键词 `order-api 超时 慢查询`: hybrid=1 hybrid+rerank=1 keyword=1 keyword+rerank=1
- J负例 `交换机端口 down`: hybrid=0 hybrid+rerank=0 keyword=0 keyword+rerank=0
- J负例 `elasticsearch 集群变红`: hybrid=0 hybrid+rerank=0 keyword=0 keyword+rerank=0
- J负例 `主机 10.0.3.7 内存使用率过高`: hybrid=0 hybrid+rerank=0 keyword=0 keyword+rerank=0
