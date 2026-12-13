FROM alpine:3.21
RUN apk add --no-cache git git-daemon && mkdir -p /lab/cgi-bin /src && chown -R 65534:65534 /lab /src
RUN apk add --no-cache busybox-extras && mkdir -p /www/cgi-bin && chown -R 65534:65534 /www
USER 65534:65534
RUN cd /src && git init -b main && git config user.name 'Picus Lab' && git config user.email 'preview@example.invalid' && \
  printf '# Checkout 演练仓库\n\n只读界面与历史查询样本，不含业务数据。\n' >README.md && git add README.md && git commit -m '建立演练文档' && \
  mkdir checkout && printf 'package checkout\n\n// Ready reports the state of the demonstration.\nfunc Ready() bool { return true }\n' > checkout/status.go && git add . && git commit -m '加入结算状态示例' && git tag 1.0.0 && \
  git clone --bare /src /lab/checkout.git && git -C /lab/checkout.git config uploadpack.allowFilter true && git -C /lab/checkout.git config uploadpack.allowAnySHA1InWant true && git -C /lab/checkout.git config http.receivepack false && \
  printf '%s\n' '#!/bin/sh' 'export GIT_PROJECT_ROOT=/lab GIT_HTTP_EXPORT_ALL=1' 'exec git http-backend' > /www/cgi-bin/repo && chmod 755 /www/cgi-bin/repo
WORKDIR /www
CMD ["httpd","-f","-p","8070"]
