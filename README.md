# 啄木鸟（Picus）

基于运维的智能管理平台：集成 Prometheus / Loki / Tempo / Grafana，监控服务与设备，自动识别网络拓扑，
告警来了由 AI 自动调查并给出根因；内置知识库和离线文档检索。

```bash
cp deploy/.env.example deploy/.env      # 填两个密码
docker compose -f deploy/compose.yaml --env-file deploy/.env up -d --build
```

控制台在 http://127.0.0.1:5280 ，用户名 admin。没有在 `.env` 里指定管理员密码时，首次启动会自动生成：

```bash
docker compose -f deploy/compose.yaml --env-file deploy/.env exec picus cat /data/admin_password
```

当前进度：M1 骨架（登录、控制台框架、一键栈）。蓝图与里程碑见 [docs/蓝图.md](docs/蓝图.md)，
界面原型见 [docs/原型/](docs/原型/)，开发约定见 [AGENTS.md](AGENTS.md)。
