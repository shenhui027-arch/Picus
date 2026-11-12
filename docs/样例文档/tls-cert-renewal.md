---
type: SOP
owner: 运维部
updated: 2026-03-18
---

# TLS 证书续期操作步骤

本 SOP 规定内部服务与对外域名 TLS 证书的续期流程。适用于 Nginx 终止 TLS 的主机，以及 Kubernetes 集群内由 Ingress 使用的证书。证书到期前 30 天开始处理，到期前 14 天仍未完成视为紧急。

## 1. 适用范围与角色

| 角色 | 职责 |
| --- | --- |
| 变更申请人 | 提交续期变更单，确认业务影响 |
| 执行人 | 按本文操作，记录每一步结果 |
| 复核人 | 续期前后检查单复核，必须与执行人不同 |
| 内部 CA 管理员 | 负责内部 CA 的签发审批 |

域名一律使用 `example.internal` 子域，如 `api.example.internal`、`console.example.internal`。

> 注意：证书文件与私钥属于敏感资产。不要把私钥通过聊天工具、邮件或工单附件传递；私钥文件权限必须为 `600`，属主为 root。

## 2. 续期前检查单

在执行前逐项确认：

| 序号 | 检查项 | 命令或方法 | 通过标准 |
| --- | --- | --- | --- |
| 1 | 当前证书有效期 | 见 2.1 | 记录 `notAfter` 到期日 |
| 2 | 证书覆盖的域名 | 见 2.1 的 SAN | 与新证书一致 |
| 3 | 证书使用位置清单 | CMDB 查询 | 所有使用点均已列出 |
| 4 | 旧证书备份 | `cp -a` | 备份目录已存在 |
| 5 | 变更窗口 | 变更单 | 已审批 |
| 6 | 回滚方案 | 第 8 节 | 已演练或确认 |

### 2.1 用 openssl 查看有效期

查看本地证书文件：

```bash
openssl x509 -in /etc/nginx/ssl/api.example.internal.crt -noout -subject -issuer -dates
openssl x509 -in /etc/nginx/ssl/api.example.internal.crt -noout -ext subjectAltName
```

查看线上正在使用的证书（更接近用户真实感知）：

```bash
echo | openssl s_client -connect api.example.internal:443 -servername api.example.internal 2>/dev/null \
  | openssl x509 -noout -dates -subject
```

计算剩余天数：

```bash
end=$(echo | openssl s_client -connect api.example.internal:443 -servername api.example.internal 2>/dev/null \
  | openssl x509 -noout -enddate | cut -d= -f2)
echo $(( ( $(date -d "$end" +%s) - $(date +%s) ) / 86400 )) days left
```

## 3. 备份旧证书

```bash
ts=$(date +%Y%m%d%H%M)
mkdir -p /etc/nginx/ssl/backup/$ts
cp -a /etc/nginx/ssl/api.example.internal.* /etc/nginx/ssl/backup/$ts/
ls -l /etc/nginx/ssl/backup/$ts/
```

备份内容必须包含证书、私钥、中间证书链。备份目录至少保留 90 天。

## 4. 获取新证书

### 4.1 自动签发：certbot renew

适用于有 ACME 服务（内部 ACME 或允许的公共 CA）的域名。

```bash
certbot certificates
certbot renew --dry-run
certbot renew --cert-name api.example.internal --deploy-hook "nginx -t && nginx -s reload"
```

要点：

1. 先 `--dry-run` 演练，演练失败不要继续。
2. 续期使用 HTTP-01 时，确认 80 端口的 `/.well-known/acme-challenge/` 可达。
3. 生成的文件位于 `/etc/letsencrypt/live/api.example.internal/`，其中 `fullchain.pem` 供 Nginx 使用。
4. `certbot.timer` 已启用时，可用 `systemctl list-timers | grep certbot` 查看下次执行时间。

### 4.2 内部 CA 签发

适用于仅内网使用的证书。

```bash
openssl req -new -newkey rsa:2048 -nodes \
  -keyout api.example.internal.key \
  -out api.example.internal.csr \
  -subj "/CN=api.example.internal" \
  -addext "subjectAltName=DNS:api.example.internal,DNS:api2.example.internal"
chmod 600 api.example.internal.key
```

将 `.csr`（只提交 CSR，不提交私钥）通过内部 CA 工单系统提交给内部 CA 管理员，获得 `.crt` 与中间证书后合并：

```bash
cat api.example.internal.crt intermediate-ca.crt > api.example.internal.fullchain.crt
```

## 5. 验证证书链与匹配

部署前必须验证：

```bash
# 验证证书链
openssl verify -CAfile /etc/pki/internal-ca/root-ca.crt -untrusted intermediate-ca.crt api.example.internal.crt

# 验证证书与私钥匹配（两个摘要必须一致）
openssl x509 -in api.example.internal.crt -noout -modulus | openssl md5
openssl rsa  -in api.example.internal.key -noout -modulus | openssl md5
```

两个 md5 不一致说明证书与私钥不是一对，禁止部署。

## 6. Nginx 部署与重载

```bash
cp api.example.internal.fullchain.crt /etc/nginx/ssl/api.example.internal.crt
cp api.example.internal.key /etc/nginx/ssl/api.example.internal.key
chmod 600 /etc/nginx/ssl/api.example.internal.key
nginx -t && nginx -s reload
```

配置片段：

```yaml
# 仅作说明，实际为 nginx 配置项
ssl_certificate:     /etc/nginx/ssl/api.example.internal.crt
ssl_certificate_key: /etc/nginx/ssl/api.example.internal.key
ssl_protocols:       TLSv1.2 TLSv1.3
```

> 注意：必须先 `nginx -t` 成功再 `nginx -s reload`，二者用 `&&` 连接。`reload` 是平滑重载，不会中断现有连接，不要用 `restart`。

重载后立即用 2.1 的 `openssl s_client` 命令确认线上 `notAfter` 已更新。多台 Nginx 逐台执行，每台验证通过后再做下一台。

## 7. Kubernetes 中的证书

### 7.1 手动更新 Secret

```bash
kubectl -n prod create secret tls api-example-tls \
  --cert=api.example.internal.fullchain.crt \
  --key=api.example.internal.key \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl -n prod get secret api-example-tls -o jsonpath='{.data.tls\.crt}' | base64 -d | openssl x509 -noout -dates
```

Ingress 控制器通常会自动热加载 Secret，无需重启。

### 7.2 cert-manager 自动续期

```bash
kubectl get certificate -A
kubectl -n prod describe certificate api-example-tls
kubectl -n prod get certificaterequest,order,challenge
```

`Ready=True` 且 `Not After` 日期靠后表示正常。cert-manager 默认在到期前 30 天（`renewBefore`）自动续期，若 Challenge 一直 `pending`，检查 Ingress 路径与 DNS 解析。

## 8. 续期后检查与回滚

续期后检查：

1. 外部访问：`curl -vI https://api.example.internal 2>&1 | grep -E 'expire date|subject'`。
2. 浏览器与客户端（Java、Python、移动端）均可正常握手，特别关注使用私有 CA 信任库的老客户端。
3. 监控中的证书到期探针（`probe_ssl_earliest_cert_expiry`）已刷新。
4. 在 CMDB 更新证书到期日。

回滚步骤（出现握手失败、链不完整等问题时，10 分钟内执行）：

```bash
cp -a /etc/nginx/ssl/backup/$ts/* /etc/nginx/ssl/
nginx -t && nginx -s reload
```

回滚后在工单中记录失败原因，并重新走第 4、5 节。Kubernetes 场景则用备份的旧 Secret `kubectl apply -f` 恢复。
