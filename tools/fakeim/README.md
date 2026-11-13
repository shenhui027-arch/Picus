# fakeim：验收用的模拟 IM 平台

**这不是真实平台**，是本地扮演飞书、钉钉、企业微信三家服务端的小服务，用来在不连接任何真实平台的前提下验证 `server/internal/imbot`。
只依赖 `github.com/coder/websocket` 与 `google.golang.org/protobuf/encoding/protowire`，其余为标准库。不进产品镜像，不属于 `server/` 模块。

它做三件事：像平台一样接收机器人的调用（发消息、发卡片、更新卡片，全部记入 outbox）；像平台一样把用户的消息与按钮点击推给 Picus（长连接或 HTTP 回调）；
提供一组控制接口，让验收脚本注入消息、点按钮、重放、伪造，并读取 outbox。

## 运行

```
go run . -listen :8090 -picus http://localhost:8080 -public http://localhost:8090
docker build -t fakeim . && docker run --rm -p 8090:8090 fakeim -picus http://picus:8080
```

| 参数 | 环境变量 | 默认 |
|---|---|---|
| `-listen` | `FAKEIM_LISTEN` | `:8090` |
| `-picus` | `FAKEIM_PICUS_URL` | `http://picus:8080`（HTTP 回调打到这里） |
| `-public` | `FAKEIM_PUBLIC_URL` | `http://fakeim:8090`（返回给 Picus 的 ws 地址用它） |
| `-feishu-app-id` / `-feishu-app-secret` | `FAKEIM_FEISHU_APP_ID` / `_APP_SECRET` | `cli_fakeim0001` / `fake-feishu-secret` |
| `-feishu-verify-token` / `-feishu-encrypt-key` | `FAKEIM_FEISHU_VERIFY_TOKEN` / `_ENCRYPT_KEY` | `fake-feishu-verify-token` / `fake-feishu-encrypt-key` |
| `-dingtalk-app-key` / `-dingtalk-app-secret` | `FAKEIM_DINGTALK_APP_KEY` / `_APP_SECRET` | `dingfakeim0001` / `fake-dingtalk-secret` |
| `-dingtalk-robot-code` | `FAKEIM_DINGTALK_ROBOT_CODE` | `dingfakeim0001` |
| `-wecom-corp-id` / `-wecom-agent-id` / `-wecom-secret` | `FAKEIM_WECOM_CORP_ID` / `_AGENT_ID` / `_SECRET` | `wwfakeim0000001` / `1000002` / `fake-wecom-secret` |
| `-wecom-token` / `-wecom-aes-key` | `FAKEIM_WECOM_TOKEN` / `_AES_KEY` | `FakeWecomToken` / `abcdefghijklmnopqrstuvwxyz0123456789ABCDEFA`（43 字符） |
| `-feishu-ping` | `FAKEIM_FEISHU_PING` | `30`（下发给客户端的 PingInterval，秒） |
| `-dingtalk-ping` | `FAKEIM_DINGTALK_PING` | `30`（SYSTEM ping 的间隔，秒） |

以上凭据全是仅供本地模拟的假值。

## 在 Picus 里怎么配

| 平台 | 接口地址 | 其它 |
|---|---|---|
| 飞书 | `http://fakeim:8090/feishu` | App ID / App Secret 如上；回调模式再填 Verification Token、Encrypt Key |
| 钉钉 | `http://fakeim:8090/dingtalk` | AppKey / AppSecret / RobotCode 如上；卡片模板 ID 随便填非空串（为空则走文本降级） |
| 企业微信 | `http://fakeim:8090/wecom` | CorpID、AgentID、Secret、Token、EncodingAESKey 如上；回调 URL 在 fakeim 侧已知，无需在此配置 |

长连接（飞书、钉钉的 stream 模式）：Picus 启用后会主动连到 fakeim。`GET /sim/state` 的 `connected` 为 true 才能用 `via=ws` 注入。

## 覆盖的协议

- **飞书**：`tenant_access_token`、`bot/v3/info`、`im/v1/messages`（text、interactive）、`PATCH im/v1/messages/{id}`（要求 `update_multi` 为 true）、`/callback/ws/endpoint`、
  WebSocket protobuf Frame（ping/pong、`type=event` 数据帧、分片、响应帧）、`im.message.receive_v1`、`card.action.trigger`（响应里的 toast 与 `card.raw` 会被记录）、
  `im.chat.member.bot.added_v1`（某群第一次收到带 `chat_name` 的消息时先发一次）、`contact/v3/users/{open_id}`（显示名，没见过的用户返回 41050）、HTTP 回调（Encrypt Key 加密 + `X-Lark-Signature`）与 `url_verification`。
- **钉钉**：`oauth2/accessToken`、`gateway/connections/open`（一次性 ticket）、WebSocket JSON 帧（SYSTEM ping 并检查应答回显、机器人消息 CALLBACK、卡片回调 CALLBACK）、
  `robot/groupMessages/send`、`robot/oToMessages/batchSend`（≤20 人）、`card/instances/createAndDeliver`（`cardParamMap` 必须全是字符串）、`PUT card/instances`（按 `updateCardDataByKey` 合并或整体覆盖）、
  只有 Stream，没有 HTTP 回调。
- **企业微信**：`gettoken`、`user/get`（显示名；没见过的用户返回 60111）、`message/send`（text、markdown、template_card；校验 task_id、按钮数、`card_action` 等）、`message/update_template_card`（`response_code` 必须存在且未用过，整卡替换或 `button.replace_name` 置灰）、
  入站只走 HTTP 回调（XML 加密、`msg_signature`、32 字节块填充）、GET URL 验证。企业微信没有群：`chat` 必须为空。

fakeim 会在 outbox 的 `warnings` 里提示可疑输出：未转义的 `@all` / `@所有人`、飞书文本或卡片里的裸 `<at>`、不可更新的飞书卡片、`callbackType` 不是 STREAM、企业微信超长标题等。

## 控制接口

```
curl -s -XPOST localhost:8090/sim/feishu/message -d '{"user":"ou_alice","text":"绑定"}'
curl -s -XPOST localhost:8090/sim/feishu/message -d '{"user":"ou_alice","chat":"oc_ops","chat_name":"运维群","text":"查一下 api 错误率","mention":true}'
curl -s -XPOST localhost:8090/sim/wecom/message -d '{"user":"alice","text":"帮助"}'
curl -s -XPOST localhost:8090/sim/dingtalk/message -d '{"user":"staff1","name":"Alice","text":"hi"}'
curl -s -XPOST localhost:8090/sim/feishu/click -d '{"user":"ou_alice","message":"om_xxx","button":0}'
curl -s -XPOST localhost:8090/sim/dingtalk/click -d '{"user":"staff1","message":"<outTrackId>","button":"incident:12:acknowledge"}'
curl -s -XPOST localhost:8090/sim/feishu/replay -d '{"event_id":"ev_xxx"}'
curl -s -XPOST localhost:8090/sim/wecom/stale -d '{"user":"alice","text":"十分钟前的消息"}'
curl -s -XPOST localhost:8090/sim/feishu/forged -d '{}'
curl -s -XPOST localhost:8090/sim/feishu/verify
curl -s -XPOST localhost:8090/sim/feishu/expire-tokens
curl -s 'localhost:8090/sim/outbox?platform=feishu&since=0'
curl -s -XDELETE localhost:8090/sim/outbox
curl -s localhost:8090/sim/state
```

- `message` 与 `stale` 的字段：`user`（必填）、`name`（显示名，钉钉随消息带昵称；飞书、企业微信的通讯录接口按用户记住最近一次）、`chat`（空 = 私聊）、`chat_name`、`text`、`mention`（群里是否 @ 了机器人）、`via`（`ws` 默认 / `http`；企业微信恒为 http；钉钉只有 Stream，`via=http` 返回 400）、`split`（仅飞书 ws：把事件拆成 N 个分片下发）。返回 `{event_id, via, acked, status, code, body}`；`stale` 把事件时间戳设为 10 分钟前（HTTP 回调的签名仍然有效）。
  `event_id`：飞书为 `header.event_id`，钉钉为 `messageId`（与 `msgId` 同值），企业微信为 `msg_signature`。
- `click` 的 `message` 是 outbox 里卡片的 `id` 或 `ref`（企业微信 `ref` 为 task_id）；`button` 是从 0 起的序号或 token 字符串；`user` 省略时取该卡片的收件人。返回 `{click, message, changes}`：`click` 含 toast、`card_updated`、原始响应；`message` 是点击后卡片的当前内容；
  `changes` 是点击期间 outbox 的全部新增/更新（企业微信的 toast 以文本消息出现在这里）。
- `replay` 把此前推过的事件字节级原样再发一次；`forged`（仅飞书、企业微信；钉钉返回 400）发一个签名错误的 HTTP 回调并返回 Picus 的 HTTP 状态码（Picus 对「未配置 / 验签失败」统一回 401，错误码 `imbot.callback_refused`；飞书可加 `"missing":true` 表示不带签名头）。
- `verify`：飞书发加密的 `url_verification`，企业微信发 GET 验证；返回 `match` 表示 Picus 是否原样回了 challenge / echostr。
- `expire-tokens`：让已发出的 access token 全部失效，用来验证连接器会刷新并重试。
- `outbox` 的 `since` 是序号：只返回此序号之后新增或更新过的消息；响应里的 `seq` 是当前序号。每条含 `id`、`ref`、`kind`（text / markdown / card）、`chat` 或 `user`（收件人）、`title`、`tone`、`fields`、`text`、`buttons`（序号、文字、token、是否置灰）、`footer`、`link`、`updates`（更新次数）、`toasts`、`warnings`、`raw`（当前原始内容）。
- `GET /`：只读网页，按平台、会话列出机器人发的消息与卡片及其当前状态，每 2 秒刷新。

## 与真实平台的差异 / 未确认点

fakeim 按三份协议说明实现；说明里标「未能确认」的地方，按 imbot 设计里 Picus 一侧的行为配合，列在这里，真实平台上需要实测：

- 错误应答的形状是假设：飞书的凭据错误（10014）和 token 失效（99991663）用 HTTP 200 + 业务码；钉钉凭据错误 HTTP 400 `invalidClientIdOrSecret`、token 失效 HTTP 401 `InvalidAuthentication`；企业微信一律 HTTP 200 + `errcode`（40001、40013、40014、40058 等），重复或不存在的 `response_code` 用 84064，该码为猜测。
- 飞书 `/callback/ws/endpoint` 凭据错误返回非重试类业务码 1000040345（真实码值未知）；ws 握手只校验 `device_id`，不校验 `service_id`；不强制读超时。
- 飞书 `bot/v3/info` 的响应字段 `bot.open_id` 来自记忆（说明中标未能确认）。群消息里 @ 机器人用 `mentions[]` + `@_user_1` 占位。
- 飞书卡片回调按说明走 `type=event` 的数据帧；响应帧沿用收到的 Frame，payload 为 `{"code":200,"data":base64(JSON)}`。分片只在 `split` 时发，且对整条消息等待一次响应。回调响应里 `card.data` 既可是对象也可是字符串。
- 飞书 PATCH：只接受 1.0 / 2.0 卡片 JSON 字符串，要求 `update_multi` 为 true（2.0 默认 true）；不模拟 14 天、频率和 230xxx 以外的错误码；`230002`、`230099` 等码值是占位。
- 钉钉：`ticket` 一次性且 2 分钟有效（真实行为未确认）；`createAndDeliver` 与 `PUT` 的响应体是假设；卡片按钮的回传参数名固定为 `token`，`actionIds` 为 `btn1`、`btn2`…；`userId` 恒为 staffId、`userIdType` 为 1；
  `conversationId` 群里为 `cid<chat>`、私聊为 `cid_p2p_<user>`；SYSTEM ping 的 data 为 `{"opaque":…}`，应答须回显，否则记入 `ping_bad`；没有实现 sessionWebhook（消息里的该字段指向一个不存在的路径）。
- 企业微信：`send` 返回的 `response_code` 与点击事件里的 `ResponseCode` 都当成「只能用一次、可更新这张卡」；不区分只更新点击者还是全部接收人；不校验 IP 白名单；不模拟 5 秒超时重试与 1 秒 GET 时限；文本不做 2048 字节截断，只给 warning；`touser` 里的多个用户记为一条 outbox 消息。
- 不模拟限流、14 天更新期限、权限范围、消息撤回、群成员关系。
