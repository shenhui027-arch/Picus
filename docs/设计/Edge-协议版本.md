# 平台与 Edge 的协议版本

平台和 Edge 各自发版，两者之间靠隧道协议的版本和功能声明对齐，不靠发布版本号是否相同。定义在 `server/internal/edgeproto/protocol.go`。

## 握手

1. Edge 连上后首帧发 `hello`，上报 Edge 版本、协议范围 `protocol {min, max}` 和本构建实现的功能组 `features`。每条连接只接受一次 `hello`，显式版本范围须满足 `1 <= min <= max`。
2. 平台回 `hello_ack`：取两边范围的最高交集 `protocol`；没有交集时 `status` 为 `edge_outdated`（Edge 太旧）或 `server_outdated`（平台太旧）。
3. 收到 `hello` 之前，平台不发任何请求、不开任何流。没有交集的设备仍显示在线、身份和版本，但只放行 `ping`，其余调用直接返回「需要升级 Edge」或「平台版本过旧」，不发出。
4. 不带 `protocol` 的 `hello` 按协议范围不相交处理：`status` 为 `edge_outdated`，设备照常显示在线、身份和版本，但不放行任何调用。从 v0.1.0 起所有 Edge 都带协议范围。

## 功能组

一个功能组是一起存在或一起缺失的一组方法和流（`FeatureOf`）：`topology`、`snmp`、`kube`、`action`、`inspect`、`restarts`、`terminal`、`file`、`security`、`skilltool`、`snmp.profile`、`managed`。平台每次调用或开流前按当前会话的功能声明检查；具体单元、路径、终端用户等权限仍由 Edge 本地授权决定。

平台按上报顺序保留前 64 个不同的名称，每个名称限 1 到 64 字节。设备接口展示筛选后的功能组，包括平台尚未认识的名称。

Edge 遇到不认识的方法回 `code=unimplemented`，遇到不认识且带 ID 的帧回 `error` 帧。平台只在 `Ref` 指向开流帧且 ID 命中对应流时结束该流，其他回错只记录日志和更新在线时间。Edge 收到 `error` 帧时保持静默。平台按 `code` 识别拒绝和繁忙。

## 演进规则

- 已发布的功能组含义冻结。新增方法或流时使用新功能组或带版本后缀的组名，并由实现该组的 Edge 声明。平台只向声明了该组的 Edge 发出调用或开流。
- 协议版本只在安全要求或语义确实无法与老对端并存时才提高；提高平台的下限 `ProtocolMin` 之前，必须先发布能讲新版本的 Edge，保证每台设备都有升级路径。
- 两端解析都忽略未知字段，缺字段取零值；新增字段不得改变老字段的含义。
- 两端从 v0.1.0 起同时发布。以后发布新版本时，用 `tools/verify-edge-compat.sh` 验证上一正式版的 Edge 连新平台；为旧版本保留的分支，写明保留到哪个协议版本或哪个发布为止。
