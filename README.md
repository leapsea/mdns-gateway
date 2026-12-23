# mDNS Gateway

**简体中文** | [English](README.en.md)

为内网服务提供易记的 `.local` 域名，支持 HTTP、WebSocket 和 SSH 转发。

通过 Web 界面统一管理站点、mDNS 广播和 OpenResty 配置，适用于家庭 NAS、实验室及小型办公局域网。后端采用 Go 和 SQLite，前端采用 Vue 3、TypeScript 和 Pinia。

[![Build and publish](https://github.com/leapsea/mdns-gateway/actions/workflows/release.yml/badge.svg)](https://github.com/leapsea/mdns-gateway/actions/workflows/release.yml)

[快速开始](#快速开始) · [站点使用](#站点使用) · [配置说明](#配置说明) · [账户与数据](#账户与数据) · [常见问题](#常见问题) · [开发与发布](#开发与发布) · [项目结构](#项目结构)

## 功能概览

| 功能 | 说明 |
| --- | --- |
| 域名访问 | 将 `media.local` 等域名广播到局域网，指向网关地址 |
| 协议转发 | HTTP / WebSocket 按域名分流；SSH 使用独立监听端口 |
| 站点管理 | 添加、编辑、停用和删除站点；支持 mDNS 冲突提示 |
| 访问入口 | 点击站点卡片访问域名；SSH 卡片提供客户端连接链接 |
| 公开浏览 | 默认进入控制台，未登录可查看站点和运行状态 |
| 管理认证 | TOTP 验证器登录、一次性恢复码和 IP 失败封禁 |
| 配置发布 | 发布前验证完整 OpenResty 配置，失败时保留或恢复上一份配置 |

## 快速开始

### 1. 准备环境

- Linux 主机，已安装 Docker Engine 和 Docker Compose 插件。
- 网关与客户端位于同一局域网链路。
- 网关的 TCP 80、管理端口和 UDP 5353 可用；SSH 站点还需独立 TCP 端口。

Compose 使用 `network_mode: host`，不需要 `ports` 映射。macOS Docker Desktop 的说明见[常见问题](#常见问题)。

### 2. 下载并配置

```sh
git clone https://github.com/leapsea/mdns-gateway.git
cd mdns-gateway
cp deploy/.env.example deploy/.env
ip -4 -br addr
```

编辑 `deploy/.env`，填写网关的真实局域网 IPv4 和未被占用的管理端口：

```dotenv
GATEWAY_IPV4=192.168.50.30
GATEWAY_HTTP_PORT=8082
```

`GATEWAY_IPV4` 应为网关主机的地址，不能填写 Docker bridge 地址或被代理服务的地址。

### 3. 启动服务

```sh
docker compose -f deploy/compose.yml up --build -d --wait
curl --noproxy '*' http://127.0.0.1:8082/health
```

浏览器打开 `http://<网关IP>:8082/`。首次点击右上角“登录”时，创建管理员并绑定验证器；保存绑定后显示的一次性恢复码。

默认 Compose 从源码构建镜像，数据保存在 `deploy/data/`。服务日志：

```sh
docker compose -f deploy/compose.yml logs -f --tail=50
```

## 站点使用

登录后点击“添加站点”，填写名称、域名、协议和目标主机端口。

| 协议 | 示例配置 | 客户端访问方式 |
| --- | --- | --- |
| HTTP | `media.local` → `192.168.50.21:2030` | 浏览器打开 `http://media.local/` |
| WebSocket | `socket.local` → `192.168.50.22:3000` | 应用连接 `ws://socket.local/`；卡片打开 HTTP 入口 |
| SSH | `shell.local:2222` → `192.168.50.23:22` | `ssh -p 2222 user@shell.local` |

- 域名格式为 `<名称>.local`，解析结果为网关的局域网 IPv4。
- HTTP / WebSocket 统一使用网关 TCP 80，支持自动生成或自定义 OpenResty 配置。
- 自动生成的 HTTP 配置已支持协议升级（WebSocket）、不限上传大小并流式转发请求体；WebSocket 协议额外将读超时延长至 1 小时。
- SSH 仅支持自动配置。监听端口需避开 TCP 80、管理端口及其他启用站点的监听端口；认证和主机密钥由目标 SSH 服务提供。
- 已启用站点的卡片主体可点击。HTTP / WebSocket 在新标签页打开；SSH 使用 `ssh://` 链接，需要系统配置对应客户端。停用站点不提供跳转。

## 配置说明

### Compose 配置

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `GATEWAY_IPV4` | 空 | mDNS 使用的真实局域网 IPv4，多网卡主机应显式设置 |
| `GATEWAY_HTTP_PORT` | `8082` | 管理界面与 API 端口，同时用于 Compose 健康检查 |

### 程序环境变量

以下为程序默认值。Compose 会将 `GATEWAY_LISTEN` 设置为 `:<GATEWAY_HTTP_PORT>`；其他覆盖项需加入服务的 `environment`。

| 变量 | 程序默认值 | 说明 |
| --- | --- | --- |
| `GATEWAY_LISTEN` | `:8080` | 管理界面与 API 监听地址 |
| `GATEWAY_DATA_DIR` | `/data` | 数据目录 |
| `GATEWAY_OPENRESTY_BIN` | `openresty` | OpenResty 可执行文件 |
| `GATEWAY_IPV4` | 空 | mDNS 网卡 IPv4 |
| `GATEWAY_SESSION_TTL_SECONDS` | `43200` | 会话有效期，单位为秒，默认 12 小时 |
| `GATEWAY_MDNS_PROBE_SECONDS` | `2` | mDNS 冲突探测超时，单位为秒 |
| `GATEWAY_OPENRESTY_STOP_SECONDS` | `10` | 在运行状态页重启 OpenResty 时，等待旧进程退出的上限，单位为秒 |

### 网络端口

| 端口 | 用途 |
| --- | --- |
| TCP 80 | HTTP / WebSocket 代理 |
| TCP 8082 | Compose 默认管理端口，可配置 |
| UDP 5353 | mDNS 组播；对临时端口发起的查询（如 Android 系统解析器）单播应答 |
| 每站点指定的 TCP 端口 | SSH 转发 |

## 账户与数据

### 访问权限

未登录用户可以读取站点名称、域名、目标地址和运行状态。登录后开放站点管理与账户信息；写操作和完整站点配置读取均由后端校验会话，公开列表不包含自定义配置内容。

会话仅保存在内存中，服务重启后失效。退出登录或会话失效后，界面恢复只读浏览。

### 验证器恢复

丢失验证器时，可在登录窗口使用一次性恢复码。验证成功后直接绑定新验证器，并生成新的恢复码。

无可用恢复码时，通过 CLI 重置账户的验证器；将 `admin` 替换为实际账户名：

```sh
docker compose -f deploy/compose.yml exec mdns-gateway user reset-2fa admin
```

确认重置后，原 TOTP 和已有会话失效。下次打开登录窗口时，输入账户名即可开始重新绑定。

**CLI 重置后，仅凭账户名即可绑定。** 知道账户名且能访问后台的人也能发起绑定，应在可信网络中执行重置并立即完成绑定。

### 备份与安全边界

- 数据卷包含 `gateway.db`、`master.key` 和 `openresty/` 配置发布记录。
- 数据库与 `master.key` 应一同备份。丢失密钥后，现有 TOTP 密文无法恢复。
- 每两次认证失败触发下一等级的 IP 封禁：10、30、60、120、240 分钟，之后倍增，最长七天。成功登录不清零历史；连续七天无新失败后清零。
- 当前不提供 HTTPS、证书管理或全局限流，管理界面应部署在可信局域网中。
- 数据库只支持当前表结构，不自动迁移旧库。不兼容时启动报错；重新初始化前需停止服务并移走旧数据库及其 WAL / SHM 文件。
- 不支持多个网关实例共享同一数据卷。

## 常见问题

### 服务健康，但 `.local` 无法访问

先在网关主机的项目根目录检查容器、上游连通性和域名代理。将示例替换为实际站点：

```sh
sh scripts/diagnose-network.sh media.local http://192.168.50.21:2030/
```

随后在客户端验证：

```sh
curl --noproxy '*' http://media.local/
```

若绕过域名解析的代理请求成功，而客户端解析失败，检查以下项目：

1. 启动日志 `mdns interface selected` 是否显示正确的局域网网卡和 IPv4。
2. 防火墙是否允许 UDP 5353、TCP 80、管理端口及所需的 SSH 端口。
3. 网关与客户端之间是否存在 VLAN、访客 Wi-Fi 或 AP 隔离；跨网段需要额外的 mDNS 转发设施。
4. 客户端系统解析器是否支持 mDNS，尤其是 Linux 客户端。

主机本地健康检查通过，不代表其他局域网客户端已能解析域名或访问代理。

### macOS Docker Desktop 无法访问后台

在 Docker Desktop 的 **Settings → Resources → Network** 中启用 **Enable host networking**，应用设置并重启。容器需要访问其他局域网主机时，还需允许 Docker Desktop 的 macOS“本地网络”权限。

完整 mDNS 组播功能应在目标 Linux Docker 主机和实际客户端上验证。Docker Desktop 后台可访问不能替代局域网验收。

## 开发与发布

### 本地验证

源码检查需要 Go 1.25、Node.js 22 和 npm；镜像检查需要 Docker。首次执行需能够下载依赖。以下命令均在项目根目录运行：

| 命令 | 用途 |
| --- | --- |
| `sh scripts/check-local.sh` | Go 格式、`go vet`、Go 测试和前端构建 |
| `sh build/build-local-image.sh` | 构建本地镜像 `mdns-gateway:local` |
| `sh scripts/check-container.sh` | 构建镜像并检查容器启动、健康接口和 OpenResty 配置 |

容器检查默认使用主机网络和 TCP 8080。局域网解析、真实上游转发及客户端连接需在目标网络中单独验证。

### GitHub Actions

发布镜像路径为 `ghcr.io/leapsea/mdns-gateway`，支持 `linux/amd64` 和 `linux/arm64`。

| 触发方式 | 行为 |
| --- | --- |
| Pull Request | 检查源码、前端和镜像构建，不发布镜像 |
| 推送到 `main` | 验证后发布 `latest` 和 `sha-<完整提交SHA>` |
| 推送 `v*` 标签 | 发布版本标签及 SHA 标签；不含 `-` 的稳定标签同时更新 `latest` |
| 手动运行 | 选择 `main` 时更新 `latest`，其他分支仅发布 SHA 标签 |

发布流程先检查源码，再构建并检查两个架构；全部通过后推送同一份已检查镜像。发布串行执行，并使用 GitHub Actions 构建缓存。

发布使用仓库的 `GITHUB_TOKEN`，仅发布任务具有 `packages: write`。仓库需启用 Actions，并允许该任务写入目标 GHCR 包；匿名拉取需要将包设为 Public。

### 使用发布镜像

在 `deploy/compose.yml` 中将 `image` 改为 `ghcr.io/leapsea/mdns-gateway:latest`，并删除 `build` 字段，再执行：

```sh
docker compose -f deploy/compose.yml pull
docker compose -f deploy/compose.yml up -d --wait
```

新镜像发布不会自动更新已运行的容器。

## 项目结构

```text
backend/
├── cmd/mdns-gateway/    进程入口、CLI 与内嵌前端
└── internal/
    ├── api/            HTTP 路由、鉴权与统一响应
    ├── auth/           TOTP、恢复码、会话与 IP 封禁
    ├── config/         环境变量配置
    ├── database/       SQLite 表结构与初始化
    ├── mdns/           mDNS 广播、应答与冲突监测
    ├── openresty/      配置生成、验证、发布与回退
    └── sites/          站点模型与操作编排
web/                    Vue 3 管理界面
build/                  本地镜像构建入口
deploy/                 Compose 与环境变量示例
scripts/                源码、容器与网络检查
docs/                   架构文档
```

站点变更沿 `API → Site Service → SQLite / mDNS / OpenResty` 流转。保存后生成完整候选配置，通过 `openresty -t` 后原子切换并重载；验证失败保留旧配置，重载失败回退上一份发布。

启动时加载已发布配置，默认保留最近五份发布记录，并保护当前与上一份。详细设计见[工程架构](docs/ARCHITECTURE.md)。
