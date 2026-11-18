# 平台与 Edge 的协议版本

平台和 Edge 各自发版，两者之间靠隧道协议的版本和功能声明对齐，不靠发布版本号是否相同。定义在 `server/internal/edgeproto/protocol.go`。

## 握手

1. Edge 连上后第一帧 `hello`：Edge 版本、能讲的协议版本范围 `protocol {min, max}`、本构建实现的功能组 `features`。
2. 平台回 `hello_ack`：取两边范围的最高交集 `protocol`；没有交集时 `status` 为 `edge_outdated`（Edge 太旧）或 `server_outdated`（平台太旧）。
3. 收到 `hello` 之前，平台不发任何请求、不开任何流。没有交集的设备仍显示在线、身份和版本，但只放行 `ping`，其余调用直接返回「需要升级 Edge」或「平台版本过旧」，不发出。
4. 不带 `protocol` 的 `hello` 来自协商之前的 Edge，按协议 1、基线功能全部具备处理。

## 功能组

一个功能组是一起存在或一起缺失的一组方法和流（`FeatureOf`）：`topology`、`snmp`、`kube`、`action`、`inspect`、`restarts`、`terminal`、`file`。平台每次调用或开流前按当前会话的功能声明检查；具体单元、路径、终端用户等权限仍由 Edge 本地授权决定。

Edge 遇到不认识的方法回 `code=unimplemented`；遇到不认识、带 ID 的流帧回 `error` 帧，平台立即结束该流。程序只看 `code`，`error` 文字留给人和日志。

## 演进规则

- 新增方法或流：加进一个功能组（或新建一个），**不升协议版本**。平台按功能声明判断，对没有声明它的 Edge 不发。
- 协议版本只在安全要求或语义确实无法与老对端并存时才提高；提高平台的下限 `ProtocolMin` 之前，必须先发布能讲新版本的 Edge，保证每台设备都有升级路径。
- 两端解析都忽略未知字段，缺字段取零值；新增字段不得改变老字段的含义。
