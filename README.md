# Picus

基于运维的智能管理平台：集成 Prometheus / Loki / Tempo / Grafana，监控服务与设备，自动识别网络拓扑，
告警来了由 AI 自动调查并给出根因；内置知识库和离线文档检索。

```bash
cp deploy/.env.example deploy/.env      # 填两个密码
docker compose -f deploy/compose.yaml --env-file deploy/.env up -d --build
```

控制台在本机的 5280 端口（http://127.0.0.1:5280 ）。**这个端口对局域网开放**，而初始账号是 admin、初始密码 123456：
起来之后请马上登录并修改密码（首次登录会提示），或者事先在 `.env` 里用 `PICUS_ADMIN_PASSWORD` 指定别的初始密码。
只要还有账号在用初始密码，服务端启动时会打一条 WARN 日志。

从更早的版本升级上来的安装不受影响：管理员密码还是当时自动生成的那个，仍在数据卷的 `/data/admin_password` 里。

当前进度：M1 骨架（登录、控制台框架、一键栈）。蓝图与里程碑见 [docs/蓝图.md](docs/蓝图.md)，
界面原型见 [docs/原型/](docs/原型/)，开发约定见 [AGENTS.md](AGENTS.md)。
