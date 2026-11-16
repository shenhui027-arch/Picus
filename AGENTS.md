# Picus

基于运维的智能管理平台，从零开始、自行开发的新产品。产品是什么、技术怎么选、分几步做，见 [docs/蓝图.md](docs/蓝图.md)。

## 第一准则

**尽快把产品做完、做好用。** 其余规则都为它服务；一条规则挡了路又说不出它防的是什么，就改掉它。

## 仓库地图

| 路径 | 内容 |
|---|---|
| `server/cmd/picus` | 服务端入口：读配置、连数据库、起 HTTP 服务 |
| `server/internal/<包>` | 一个能力一个包：`config`、`store`（连接池与迁移）、`auth`、`httpapi`、`web`（内嵌控制台） |
| `server/internal/store/migrations` | 数据库迁移，goose 格式，全库一条链 |
| `web/src/app` | 控制台的框架：侧栏、导航表 |
| `web/src/pages` | 页面；`web/src/lib` 是接口客户端与会话 |
| `web/src/styles.css` | 设计 token，全站唯一一份，取值来自原型 |
| `deploy/` | 一键栈：`compose.yaml`、`Dockerfile` 和各组件配置；`install.sh` 一键安装，见 docs/部署.md |
| `docs/蓝图.md`、`docs/原型/` | 产品蓝图与界面原型 |
| `tools/gate.sh` | 合并前门禁 |
| `tools/release.sh` | 出发布包（`dist/`），用法见 docs/部署.md |

## 常用命令

```bash
# 整套环境，控制台在 http://127.0.0.1:5280；平台读 deploy/config/dev/application.yaml，compose 读同目录的 compose.env
docker compose -f deploy/compose.yaml --env-file deploy/config/dev/compose.env up -d --build

# 初始账号 admin，初始密码 123456，首次登录后会提示修改；可用 application.yaml 的 security.initial_admin_password 指定别的初始密码

# 控制台开发（在 web/），接口转发到本机 8080
pnpm install && pnpm dev
pnpm build        # 类型检查 + 构建

# 合并前跑一次：密钥扫描、Go 格式 / vet / 测试、控制台构建、依赖许可证、compose 配置
tools/gate.sh
```

本机不需要装 Go：门禁和镜像构建都在容器里编译。

## 怎么做事

工作原则：**用户体验是第一性原理；前端的质感和丝滑的动效是核心要求；不重复造轮子；不过度开发，以优雅为准。**
界面少写字，让布局和主操作自己说明。细则见 [docs/开发约定.md](docs/开发约定.md) 第 0 节和第 3 节。

1. **先原型，后代码。** 界面和交互以 `docs/原型/` 为准；要改界面，先改原型。
2. **复用优先。** 标准库、成熟的第三方组件、仓库里已有的模块，按这个顺序找；找得到就不手写。
3. **改完即净。** 一次改动里把因此失去调用方的代码一起删掉，不留兼容垫片。
4. **一个校验只做一次。** 输入在边界校验，里面的代码信任它。
5. **测行为，不测文本。** 只跑与改动相关的测试，合并前全量跑一次。
6. **真实环境看一眼。** 界面在整套环境里打开看，接口实际调一次。
7. **完全自研，自主可控。** 仓库里的代码都自己写，不拷贝任何项目的源码（自己的项目除外）；依赖只经包管理器引用，且只用 MIT / BSD / ISC / Apache-2.0；其它项目只借鉴设计和经验。细则见 [docs/开发约定.md](docs/开发约定.md)。提交信息用中文。

## 不能破坏的五件事

1. 默认只读。写操作和远程命令必须过审批门，并写审计。
2. 仓库里不放密钥和凭据。
3. 被管机器不开入站端口：Edge 只主动外连。
4. 缺数据如实显示缺失，不用假数据冒充成功。
5. AI 的输出是候选，结论由人确认。
