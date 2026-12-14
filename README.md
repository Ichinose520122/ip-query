# IP Query

基于 Go、Gin 和 IPinfo 的 IP 信息查询页面，支持查询客户端 IP 和指定 IP，并展示最近 10 条查询记录。页面、样式及站点图标资源嵌入可执行文件，服务监听 `:3000`。

## 功能与边界

- 查询 IP 地理位置、网络运营商等 IPinfo 返回的信息。
- 支持 IPv4 和 IPv6 查询；查询参数交由 IPinfo 处理，不在应用中执行域名解析，域名输入是否受支持取决于上游接口。
- 查询历史保存在进程内存中，全站共享，最多保留 10 条；容器重启后清空。
- IPinfo Token 仅由服务端使用，通过运行时环境变量配置。
- 提供不访问 IPinfo 的健康检查端点。

页面和 API 默认公开，无用户登录与访问限流。访问者的查询消耗同一个 IPinfo 账户配额，历史查询也对所有访问者可见。面向公网部署时，可在现有反向代理或访问控制层按需配置身份验证和访问限制。

## Docker 镜像

镜像仓库：[`ghcr.io/ichinose520122/ip-query`](https://github.com/Ichinose520122/ip-query/pkgs/container/ip-query)，提供 `linux/amd64` 架构。

```bash
docker pull ghcr.io/ichinose520122/ip-query:latest
```

`latest` 对应 `main` 分支最近一次成功发布；`sha-<完整提交 SHA>` 对应具体提交，可用于固定部署版本。

## 部署

部署需要 Docker Compose，并支持以下两种入口方式。两种 Compose 文件独立使用，按现有入口选择其一。

| 入口方式 | Compose 文件 | 后端连接方式 |
| --- | --- | --- |
| Docker 中的 Caddy | `compose.yaml` | 通过外部网络 `ichinose-proxy` 访问 `ip-query:3000`，不映射宿主机端口。 |
| 安装在宿主机上的 Nginx | `compose.nginx.yaml` | 通过 `127.0.0.1:3000` 访问后端，端口仅绑定宿主机回环地址。 |

```bash
git clone https://github.com/Ichinose520122/ip-query.git
cd ip-query
cp .env.example .env
```

在 `.env` 中填写 IPinfo Token：

```dotenv
IPINFO_TOKEN=your_ipinfo_token
```

| 环境变量 | 必填 | 说明 |
| --- | --- | --- |
| `IPINFO_TOKEN` | 是 | IPinfo 访问 Token；为空时 Compose 拒绝启动，直接运行程序或镜像时程序退出。 |

`.env` 不应提交到版本库。Token 不写入前端文件、Dockerfile 或镜像构建参数。

### Caddy 入口

确认现有 Caddy 已加入 `ichinose-proxy` 网络：

```bash
docker network inspect ichinose-proxy
```

如果该网络尚不存在，先创建，并将现有 Caddy 服务加入该外部网络：

```bash
docker network create ichinose-proxy
```

拉取镜像并启动：

```bash
docker compose pull
docker compose up -d
docker compose logs --tail=100 ip-query
```

使用 [ichinose-blog](https://github.com/Ichinose520122/ichinose-blog) 统一代理时，在博客目录的 `.env` 中选择空闲编号，添加或更新以下条目。镜像内置 HTML、样式和 API，整个域名直接代理至容器内部的 3000 端口。

```dotenv
SITE_1=ip.example.com,ip-query,3000
```

在博客目录执行 `sh deploy/proxy.sh reload` 使修改生效。不要在 Caddyfile 或 `sites/*.caddy` 重复声明该域名。更新旧部署的外部网络后，在 IP 查询项目目录执行 `docker compose up -d` 使容器接入新网络。

若遇到 502，在博客目录运行以下命令。第一条通过容器网络检查上游，第二条检查实际域名。两次检查均不消耗 IPinfo 配额。

```sh
docker compose exec -T caddy wget -qO- http://ip-query:3000/health
curl -fsS https://ip.example.com/health
```

使用手工维护的 Caddyfile 时，可将以下站点配置合并到现有文件，替换域名后校验并重载。项目不启动额外的 Caddy 服务。

```caddyfile
ip.example.com {
    reverse_proxy ip-query:3000 {
        header_up X-Forwarded-For {remote_host}
    }
}
```

以上配置适用于客户端直接连接 Caddy：Caddy 用连接来源地址覆盖 `X-Forwarded-For`，应用据此识别客户端。禁止将应用端口直接暴露到公网或信任任意客户端提交的转发头。

域名使用 Cloudflare 代理时，Caddy 的直接连接来源是 Cloudflare 节点，不能直接套用上述真实 IP 处理方式。应先在现有 Caddy 中限定可信 Cloudflare 代理来源，再将校验后的客户端地址传入应用；仅根据请求中的 `CF-Connecting-IP` 或 `X-Forwarded-For` 取值而不校验来源会允许地址伪造。

### Nginx 前端与 Docker 后端

此方式适用于 Nginx 直接安装在宿主机上的部署。`compose.nginx.yaml` 使用与上述配置相同的镜像、环境变量和容器安全选项，将后端映射到 `127.0.0.1:3000`，不依赖 `ichinose-proxy` 网络。

```bash
docker compose -f compose.nginx.yaml pull
docker compose -f compose.nginx.yaml up -d
docker compose -f compose.nginx.yaml logs --tail=100 ip-query
```

将仓库的 `public` 目录作为 Nginx 站点目录，或将其中全部文件复制到现有站点目录，并确保 Nginx 运行用户具有读取权限。该目录包含首页、样式、站点图标和网站清单。

将以下配置合并到现有 HTTPS `server` 块；`root` 应替换为实际前端目录。已有相同路径的 `location` 应修改原配置，避免重复定义。完整片段见 [`nginx.conf.example`](nginx.conf.example)。

```nginx
location / {
    root /opt/ip-query/public;
    index index.html;
    try_files $uri $uri/ =404;
}

location /api/ {
    proxy_pass http://127.0.0.1:3000;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Forwarded-For $remote_addr;
    proxy_connect_timeout 5s;
    proxy_read_timeout 15s;
}
```

`proxy_pass` 地址末尾不添加 `/`，以保留后端所需的 `/api/` 路径。Nginx 覆盖客户端提交的 `X-Forwarded-For`；前方存在 Cloudflare 或其他反向代理时，应先配置可信代理与真实客户端地址解析。不得直接使用未经校验的转发头。

校验并重新加载 Nginx：

```bash
sudo nginx -t && sudo systemctl reload nginx
```

Nginx 在容器中运行时，容器内的 `127.0.0.1` 不指向宿主机，此示例不适用，应改用共享 Docker 网络连接后端。HTTPS 证书和 HTTP 跳转由现有 Nginx 站点负责。

## 更新与本地构建

使用 Caddy 入口时，更新已部署的镜像：

```bash
docker compose pull
docker compose up -d
```

使用 Nginx 入口时：

```bash
docker compose -f compose.nginx.yaml pull
docker compose -f compose.nginx.yaml up -d
```

Nginx 提供的前端文件需单独更新：执行 `git pull` 更新仓库；如前端曾复制到其他目录，还需将更新后的 `public` 文件同步到站点目录。

如需固定版本，可将所选 Compose 文件中镜像标签改为对应的 `sha-<完整提交 SHA>`。

从当前源码构建并启动：

```bash
docker compose -f compose.yaml -f compose.build.yaml build --pull
docker compose -f compose.yaml -f compose.build.yaml up -d --pull never
```

以上本地构建命令适用于 Caddy 入口。使用 Nginx 入口时，将其中的 `-f compose.yaml` 替换为 `-f compose.nginx.yaml`。两种方式均通过 `.env` 提供运行时 Token。

## 接口

| 方法与路径 | 说明 |
| --- | --- |
| `GET /` | 查询页面。 |
| `GET /style.css` | 页面样式。 |
| `GET /health` | 返回 `{"ok":true}`，不访问 IPinfo、不消耗查询配额。 |
| `GET /api/ip?query=<IP>` | 查询参数交由 IPinfo 处理；`query` 为空时查询客户端 IP。 |
| `GET /api/history` | 返回全站共享的最近 10 条内存查询历史。 |

## 开发与持续集成

构建工具链为 Go `1.26.10`，使用 `GOTOOLCHAIN=local`，禁用 CGO。Docker 采用多阶段构建，运行镜像包含 CA 证书，并以非 root 用户启动。

```bash
go test ./...
go vet ./...
```

GitHub Actions 在推送到 `main` 和提交 Pull Request 时运行测试、静态检查及 Docker 冒烟测试。镜像测试使用假 Token，仅检查健康端点、页面、样式和缺少 Token 时拒绝启动，不调用真实 IPinfo API。

只有 `main` 分支推送通过全部检查后，工作流才将已验证的同一镜像发布到 GHCR，生成 `latest` 与 `sha-<完整提交 SHA>` 标签。Pull Request 只验证，不发布。首次发布后需将 GHCR 软件包可见性设为 **Public**，以支持匿名 `docker pull`。

## 许可与署名

项目采用 [Apache License 2.0](LICENSE)。页面保留原始署名：© 2026 Crafted with ❤️ by 一ノ瀬林檎 ♐ & ✨ Gemini ♊。
