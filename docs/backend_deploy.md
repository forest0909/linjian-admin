# 后端项目部署

> **执行目录约定**：本文所有相对路径命令（`./scripts/...`、`make ...`、`docker compose ...`）
> 一律在 **`backend/` 目录**下执行——仓库根目录没有 Makefile，脚本也不在根目录。

- Docker Compose 文件和后端 Dockerfile 在`backend`目录下，前端 Dockerfile 和 nginx 配置在`frontend/admin/react/scripts/deploy/`。
- 所有的部署脚本都在`backend/scripts`目录下。

> 详细的脚本使用说明请参考：[scripts/README.md](../backend/scripts/README.md)

Shell脚本需要赋予执行权限（`scripts/` 下含多级子目录，`**` 在多数 shell 里不会递归，用 `find`）：

```bash
cd backend
find ./scripts -name '*.sh' -exec chmod +x {} +
```

## 初始化操作系统环境

在我们拿到服务器后，首先要做的就是初始化操作系统环境。我们需要安装一些必要的工具和软件包。

> 推荐使用项目提供的一键安装脚本，详见 [环境准备脚本](../backend/scripts/env/)

### Linux / macOS

**生产环境：**

```bash
./scripts/env/install_unix_prod.sh
```

**开发环境：**

```bash
./scripts/env/install_unix_dev.sh
```

### Windows（PowerShell 管理员）

```powershell
.\scripts\env\install_windows_dev.ps1
```

> 脚本用 `$MyInvocation` 解析自身所在目录来加载 `scripts/env/lib/*.ps1`（见 `install_windows_dev.ps1:13`），
> 因此**在哪个目录调用都一样**——从 `backend/` 用上面的相对路径，或从仓库根目录用
> `powershell -ExecutionPolicy Bypass -File backend\scripts\env\install_windows_dev.ps1`
> （[windows-startup-guide.md](./windows-startup-guide.md) 的方式）都成立。

## Docker Compose 部署

每个客户一套独立环境，一条 `docker compose up` 拉起：

| 服务 | 镜像 | 说明 |
|---|---|---|
| `postgres` | `postgres:17.6-alpine` | 数据库 `gwa` |
| `redis` | `redis:7.4.5-alpine` | 缓存和 asynq 任务队列，开了 AOF |
| `minio` | `pgsty/minio:RELEASE.2026-08-04T00-00-00Z` | 文件管理、头像、富文本图片。桶由后端第一次上传时自动创建。MinIO 官方已停止发布社区版镜像，这里用持续维护的社区 fork，命令和 S3 接口与原版一致 |
| `admin-service` | 本地构建（`backend/Dockerfile`） | REST `:7788`、SSE `:7789`，只在容器网络内可达 |
| `frontend` | 本地构建（`frontend/admin/react/scripts/deploy/Dockerfile`） | nginx 托管页面，并把 `/admin/` 反代到 7788、`/events` 反代到 7789。对外只开这一个端口 |

浏览器只访问 `frontend` 一个源，页面、接口、SSE 同源，不需要 CORS。依赖镜像都固定了版本号，不用 `latest`。

启动顺序靠健康检查串起来：postgres（`pg_isready`）、redis（`redis-cli ping`）、minio（`curl /minio/health/live`）都健康后才启动后端；后端 `/readyz` 返回 200 后才启动前端。

### 前置条件

- Docker Engine 和 Docker Compose v2（`docker compose version` 能出版本号）。
- 一台机器、80 端口空着（或在 `.env` 里换 `HTTP_PORT`）。
- 构建后端镜像要下载 Go 依赖，Dockerfile 用的是 `GOPROXY=https://goproxy.cn,direct`。
- 首次构建要几分钟（Go 编译和前端打包都在镜像里做），宿主机建议至少 4 GB 内存。

### 准备 `.env`

```bash
cd backend
cp .env.example .env   # 然后编辑 .env
```

| 变量 | 必填 | 用途 |
|---|---|---|
| `POSTGRES_PASSWORD` | 是 | PostgreSQL `postgres` 用户口令 |
| `REDIS_PASSWORD` | 是 | Redis 口令（缓存和 asynq 任务队列共用） |
| `MINIO_ROOT_USER` / `MINIO_ROOT_PASSWORD` | 是 | MinIO 账号（密码至少 8 位） |
| `GWA_ADMIN_INITIAL_PASSWORD` | 是 | 空库首次启动时播种的 `admin` 密码，须满足口令复杂度 |
| `GWA_AUTH_JWT_PRIVATE_KEY` | 是 | JWT 签名私钥，每个部署单独生成（命令见下）。填仓库 `configs/auth.yaml` 里的示例私钥会拒绝启动 |
| `GOWIND_CRYPTO_KEY` | 否 | 签名图片 URL 的 HMAC 密钥，不填则富文本图片无法内嵌预览 |
| `HTTP_PORT` | 否 | 前端 nginx 映射到宿主机的端口，默认 `80` |

- 每个客户的口令都要单独生成，不要复用示例或别的客户的值。可以用 `openssl rand -hex 16`。
- JWT 私钥也是每个部署单独生成。在 `backend/` 下执行（先删掉 `.env` 里那行空的 `GWA_AUTH_JWT_PRIVATE_KEY=`，再追加一个用双引号包住的多行 PEM）：

  ```bash
  sed -i.bak '/^GWA_AUTH_JWT_PRIVATE_KEY=/d' .env
  printf 'GWA_AUTH_JWT_PRIVATE_KEY="%s"\n' "$(openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048)" >> .env
  ```

  换私钥会让已签发的令牌全部失效，用户要重新登录。私钥丢了不影响数据，重新生成即可。
- 口令只用字母和数字：它们会被拼进数据库 DSN 和 `redis://` URI。
- 必填项缺失时 `docker compose` 直接报错退出（`${VAR:?...}`）。
- `.env` 已在 `backend/.dockerignore` 里，不会进镜像。
- 后端容器拿到的是同一份口令：Compose 把它们以 `GWA_DB_PASSWORD`、`GWA_REDIS_PASSWORD`、`GWA_MINIO_ACCESS_KEY`、`GWA_MINIO_SECRET_KEY` 传进容器，`configs/data.yaml`、`server.yaml`、`oss.yaml` 里的 `${GWA_XXX:默认值}` 占位符读取它们（见下文「配置里的环境变量占位符」）。

### 启动

```bash
cd backend
docker compose up -d --build --wait
```

`--wait` 等到所有服务都健康才返回。首次启动后端要建表、播种默认数据、同步接口和权限点，健康检查给了 180 秒的启动宽限。然后浏览器打开 `http://<服务器地址>/`。

`./scripts/docker/full_deploy.sh` 也能启动，它会先检查 `.env` 必填项，但不会重新构建已有镜像；改过代码后用上面的命令。

### 首次登录

用户名 `admin`，密码是 `.env` 里的 `GWA_ADMIN_INITIAL_PASSWORD`。**登录后立即在个人中心改密码。** 这个变量只在空库首次播种时生效，之后再改 `.env` 不会改 admin 的密码。

### 配置覆盖

镜像里带着 `backend/app/admin/service/configs/` 的默认配置，大部分不用改。要改的东西按下面的方式覆盖：

- 口令和密钥：走 `.env`（上表）。
- 其他配置项：在宿主机建一个目录，放同名 yaml，只写要改的键，挂到容器的 `/app/configs/local`。例如在 `docker-compose.yaml` 的 `admin-service` 下加：

  ```yaml
      volumes:
        - admin-data:/app/data
        - ./deploy-local:/app/configs/local:ro
  ```

  合并规则见下文「本地覆盖配置」。常见的有：SMTP/短信（`mail.yaml`）、微信小程序（`wechat.yaml`）、收窄可信代理（`server.yaml`）。

### 反向代理、客户端 IP 与 HTTPS

`frontend` 的 nginx 配置在 `frontend/admin/react/scripts/deploy/nginx.conf`：

- 找不到的路径回退到 `index.html`，由前端路由处理；`/assets/` 下带哈希的文件长期缓存，`index.html` 不缓存。
- `/admin/` 反代到 REST，读写超时 300 秒，上传请求体上限 80 MB（后端上传接口约 70.7 MiB）。
- `/events` 反代到 SSE，关闭缓冲和压缩，超时 24 小时。
- 转发 `X-Forwarded-For`（追加对端地址）、`X-Real-IP`、`X-Forwarded-Proto`。前面已有一层代理传了 `X-Forwarded-Proto` 就原样转给后端，后端据此给 refresh token cookie 加 `Secure`。

后端只在容器网络内可达，nginx 和同机的外层代理都落在默认的可信网段（私网和回环）里，所以不用改 `trusted_proxies` 就能拿到真实客户端 IP。外层代理在别的机器、用的是公网地址时，要把它的地址写进 `trusted_proxies`（见下文「可信反向代理」），否则后端把它当成客户端。

**HTTPS**：这套 Compose 本身只提供 HTTP。在前面再挂一层终止 TLS 的反代，把流量转给 `HTTP_PORT`。以宿主机上的 nginx 为例（`.env` 里设 `HTTP_PORT=8080`，并把 compose 里的端口映射改成 `"127.0.0.1:${HTTP_PORT:-80}:8080"`，只让本机代理访问）：

```nginx
server {
  listen 443 ssl;
  server_name admin.example.com;
  ssl_certificate     /etc/ssl/admin.example.com.pem;
  ssl_certificate_key /etc/ssl/admin.example.com.key;
  client_max_body_size 80m;

  location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_set_header Host              $host;
    proxy_set_header X-Forwarded-For   $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto https;
    # SSE（/events）要求不缓冲、长超时
    proxy_buffering off;
    proxy_read_timeout 86400s;
  }
}
```

也可以直接改 `frontend` 的 nginx 配置监听 443、把证书挂进容器，二选一。

### 升级

```bash
cd backend
git pull
docker compose up -d --build --wait
```

镜像在本机构建，不从仓库拉。数据库结构由后端启动时自动迁移，接口表、权限点在启动时自动同步，不用手工执行 SQL。升级前先按下一节备份。

升级依赖镜像（postgres、redis、minio）时改 compose 里的版本号。PostgreSQL 跨大版本（比如 17 → 18）不能直接换镜像，要先 `pg_dump` 导出，换版本后用空卷导入。

### 备份与恢复

数据在 Compose 具名卷里：`postgres-data`、`redis-data`、`minio-data`、`admin-data`（审计归档）。`docker compose down` 再 `up` 数据还在；**`docker compose down -v` 会删掉所有卷，生产上不要用。**

数据库备份（在 `backend/` 下执行）：

```bash
docker compose exec -T postgres pg_dump -U postgres -Fc gwa > gwa-$(date +%F).dump
```

恢复到同版本的空库：

```bash
docker compose exec -T postgres pg_restore -U postgres -d gwa --clean --if-exists < gwa-2026-01-01.dump
```

上传的文件在 MinIO 的 `minio-data` 卷里（本地存储模式下在 `admin-data` 卷的 `storage/` 目录，见「文件存储」），要和数据库一起备份（例如停服后打包卷目录，或用 `mc mirror`）。

需要临时连库时用 `docker compose exec postgres psql -U postgres gwa`。

### 从旧版 Compose 迁移

旧版用 Bitnami 镜像。各卷能不能直接接着用：

| 卷 | 旧挂载点 | 新挂载点 | 处理 |
|---|---|---|---|
| `postgres-data` | `/bitnami/postgresql`（数据在卷内 `data/` 子目录） | `/var/lib/postgresql/data`（数据在卷根） | **不兼容**，要导出、换空卷、导入 |
| `minio-data` | `/data` | `/data` | 保留，不动 |
| `admin-data` | `/app/data` | `/app/data` | 保留，不动 |
| `redis-data` | `/bitnami/redis/data` | `/data` | 目录结构相同（AOF 都在 `appendonlydir/`），保留。例外见第 7 步 |

**不要用 `docker compose down -v`**：它会把 MinIO 上传的文件、审计归档、Redis 里的待执行任务一起删掉，而 `pg_dump` 只备份数据库。下面只替换 PostgreSQL 一个卷。命令都在 `backend/` 下执行。

1. **用旧版 Compose 导出数据库**（旧容器还在跑的时候）。先看旧库主版本：

   ```bash
   docker compose exec -T -e PGPASSWORD='<.env 里的 POSTGRES_PASSWORD>' postgres \
     psql -h 127.0.0.1 -U postgres -d gwa -Atc 'show server_version'
   docker compose exec -T -e PGPASSWORD='<.env 里的 POSTGRES_PASSWORD>' postgres \
     pg_dump -h 127.0.0.1 -U postgres -Fc gwa > gwa-before-upgrade.dump
   ```

   旧库主版本高于 17 时，新版不能降级导入：先停下来，把 compose 里的 `postgres` 镜像换成同主版本再继续（PostgreSQL 18 起官方镜像的数据目录改为 `/var/lib/postgresql`，挂载点要跟着改）。

2. **校验备份**：文件不为空，且能列出表数据。用新镜像自带的 `pg_restore` 读，宿主机不用装 PostgreSQL：

   ```bash
   ls -l gwa-before-upgrade.dump
   docker run --rm -i postgres:17.6-alpine pg_restore --list < gwa-before-upgrade.dump | grep -c 'TABLE DATA'
   ```

   第二条输出的是表数，应当是几十张。为 0 或报错就不要往下做。

3. **停服**（不带 `-v`）：`docker compose down`

4. **定位并只删 PostgreSQL 卷**：

   ```bash
   docker volume ls --filter name=postgres-data
   ```

   名字形如 `<项目名>_postgres-data`，项目名默认是目录名，即 `backend_postgres-data`；启动时用过 `-p` 或 `COMPOSE_PROJECT_NAME` 的以实际为准。确认只有这一个之后：

   ```bash
   docker volume rm backend_postgres-data
   ```

5. **换成新版文件，补齐 `.env`**：`git pull`，再对照 `.env.example` 补上新增的必填项（`GWA_AUTH_JWT_PRIVATE_KEY`，生成方法见文件里的注释）。原有口令不变。

6. **先只起数据库，导入，再起全部**（后端不能先启动，否则它会往空库里播种默认数据，和导入的数据冲突）：

   ```bash
   docker compose up -d --wait postgres
   docker compose exec -T postgres pg_restore -U postgres -d gwa --no-owner < gwa-before-upgrade.dump
   docker compose exec -T postgres psql -U postgres -d gwa -Atc 'select count(*) from sys_users'
   docker compose up -d --build --wait
   ```

   最后一条查询应当返回旧库的用户数。备份文件留着，确认新环境正常后再删。

7. **Redis 例外**：旧 Bitnami Redis 是 8.x 时，新的 7.4 读不了它写的 RDB/AOF，`redis` 容器起不来，日志里会有 `Can't handle RDB format version`。Redis 里只有缓存和 asynq 任务：旧环境停服前让队列里的任务跑完，然后像第 4 步一样只删 `backend_redis-data` 这一个卷再启动。登录会话也在 Redis 里，删卷后所有用户要重新登录。

## Docker 依赖模式（本地开发）

只起 PostgreSQL、Redis、MinIO，后端在本机 IDE 里跑。用 `backend/docker-compose.libs.yaml`，镜像和版本与完整部署相同，端口 5432 / 6379 / 9000 / 9001 只绑 `127.0.0.1`。

同样需要 `.env` 里的四个依赖口令。本机后端要用同一份口令：在 `configs/local/` 里写，或者在启动后端的 shell 里导出 `GWA_DB_PASSWORD` 等同名变量。

**Linux / macOS：**

```bash
./scripts/docker/libs_only.sh
```

**Windows (PowerShell)：**

```powershell
.\scripts\docker\libs_only.ps1
```

然后本地运行后端服务：

```bash
make -C app/admin/service run
```

## PM2 进程管理（生产环境物理机部署）

```bash
./scripts/deploy/pm2_service.sh
```

## SSE 反向代理网关（可选）

> Docker Compose 部署不需要这一节：`frontend` 的 nginx 已经把 `/events` 反代到后端。下面的独立网关只用于前端和 SSE 分开部署的拓扑。

SSE 推送链路在生产拓扑中由一个独立的 nginx 反向代理网关承载，把 `/events` 透传至后端 admin-service 的 SSE transport（默认 `7789`）。该网关不随 docker-compose 启动，需单独构建与运行。

构建镜像并运行容器：

```bash
bash scripts/deploy/sse/build-local-docker-image.sh

# 先查出网络的真名（见下），再用它启动
docker network ls --filter name=app-tier
docker run -d -p 8013:8080 --network <上面查到的网络名> --name sse-gateway-local sse-gateway-local
```

说明：

- 网关必须与 admin-service 共处同一 Docker 网络才能访问后端。
- **`--network app-tier` 不能照抄**：`backend/docker-compose.yaml:1-3` 只声明了
  `networks: app-tier: {driver: bridge}`，没写 `name:`，所以 Compose 建出的真实网络名带项目名前缀
  （默认项目名取 compose 文件所在目录名，即形如 `<目录名>_app-tier`；用了 `-p` / `COMPOSE_PROJECT_NAME`
  则是另一个前缀）。**具体名字无法凭文档断定，用 `docker network ls --filter name=app-tier` 现场查**。
  想钉死成 `app-tier`，在 compose 的该网络下加一行 `name: app-tier` 后 `docker compose up -d` 重建。
  同样的照抄问题也存在于 `scripts/deploy/sse/build-local-docker-image.sh` 结尾打印的示例命令里
  （脚本只是 echo 一个 sample，不代为执行），以本节为准。
- 配置文件 `scripts/deploy/sse/nginx.conf` 已针对 SSE 关闭 gzip 与一切代理缓冲（`proxy_buffering off` / `proxy_cache off` / `proxy_request_buffering off`），并使用 HTTP/1.1 与长连接保活；这些是 SSE 实时性的必要配置，勿随意回退。
- TLS 终止由外层负载均衡负责，与前端静态站点部署一致，网关自身仅监听 HTTP。
- 独立部署时如后端地址变更，需修改 `nginx.conf` 中的 `upstream`。

## 可信反向代理（客户端 IP）

登录限流和审计日志按客户端 IP 记账。只有当 TCP 直连对端属于可信代理时，后端才采信 `X-Forwarded-For` / `X-Real-IP`，否则一律用对端地址。

默认信任 RFC1918 私网和回环（`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`、`127.0.0.0/8`、`::1/128`、`fc00::/7`）。docker 网络里的 nginx、同机反向代理都落在这些网段，所以不配置也能拿到真实 IP。代价是：任何能从内网直连后端的客户端都能伪造 XFF，躲过按 IP 的限流。

后端端口只对反向代理开放时，建议在 `configs/server.yaml` 里收窄到实际代理地址：

```yaml
server:
  rest:
    trusted_proxies:
      cidrs:
        - "172.18.0.2"      # 反向代理容器地址，或其网段 "172.18.0.0/16"
```

- 不写 `trusted_proxies`：保持上面的默认网段。
- 写了 `trusted_proxies` 但 `cidrs` 为空：不信任任何代理，始终用 TCP 对端地址（后端直接对外、前面没有代理时用）。
- 支持 CIDR，也支持单个 IP。非法条目会被跳过。

## 微信小程序登录

小程序登录由 `configs/wechat.yaml` 控制，`app_id` 留空表示未启用（app 登录和微信接口全部拒绝）。接入流程、验收清单见 [miniapp.md](./miniapp.md)。

| 环境变量 | 用途 |
|---|---|
| `GWA_WECHAT_MINIAPP_APP_ID` | 小程序 AppID，优先于 `wechat.yaml` |
| `GWA_WECHAT_MINIAPP_APP_SECRET` | 小程序 Secret，优先于 `wechat.yaml`。**生产用环境变量注入，不要写进提交的 yaml** |

- Compose 部署：这两个变量加进 `backend/.env`，并在 `docker-compose.yaml` 的 `admin-service` 的 `environment` 里透传；或用 `configs/local/wechat.yaml` 覆盖层（`.env` 之外的配置走挂载，见「配置覆盖」）。
- 配了 `app_id` 没配 `app_secret` 启动报错（开着 mock 的开发构建除外）；文件存在但解析失败启动报错。开发用环境变量 `GWA_WECHAT_MINIAPP_MOCK` 也能打开 mock，同样只在带 `miniapp_mock` 标签的构建里有效。启动时读一次，改了要重启。
- **多实例开启顺序**：先让所有实例升级到能识别令牌 `ct` 声明的版本，再填 `app_id`。
- **mock 不能进生产**：`wechat.yaml` 的 `mock: true` 只在带 `miniapp_mock` 编译标签的开发构建里有效。正式制品（`make build`、Docker 镜像）不带这个标签，读到 `mock: true` 会拒绝启动。`run-miniapp-mock` 构建只连本机的开发库和开发 Redis。
- 后端要能访问微信服务端 `api.weixin.qq.com`（`jscode2session`、`getuserphonenumber`、`stable_token`），超时 5 秒。access_token 缓存在 Redis 的 `gowind:wechat:miniapp:access_token:{appid}`。
- 小程序前端的合法域名要填后端的 HTTPS 域名；小程序的 H5 产物同样走同源相对路径，不改后端 CORS。
- 更换 AppID 后旧绑定全部失效，要手工清理 `provider='wechat_miniapp'` 的行（见 miniapp.md 2.3）。

## 生产环境密钥配置

### 初始管理员密码

空库首次启动时自动播种 `admin` 账号。设置了 `GWA_ADMIN_INITIAL_PASSWORD` 就用它作初始密码（须满足口令复杂度）；没设置时沿用仓库公开的默认密码（见 `pkg/constants/default_data.go`），启动日志会打 WARN。完整 Compose 部署把这个变量设成了必填。它只影响首次播种，库里已有用户后再改它不会改 admin 的密码。

### JWT 密钥

后端 JWT 签名密钥支持通过环境变量注入，优先级高于 `configs/auth.yaml`：

| 环境变量 | 用途 |
|---------|------|
| `GWA_AUTH_JWT_PRIVATE_KEY` | 非对称算法（RS256 / ES256 / Ed25519 等）的 PEM 私钥 |
| `GWA_AUTH_JWT_PUBLIC_KEY` | 非对称算法的 PEM 公钥 |
| `GWA_AUTH_JWT_KEY` | 对称算法（HS256 等）的共享密钥 |

`configs/auth.yaml` 内置的是开发示例密钥，生产环境必须通过上述环境变量替换为自有密钥：

- 只从 `auth.yaml` 读到示例私钥（本地开发，没设环境变量）：照常启动，打 WARN。
- 通过 `GWA_AUTH_JWT_PRIVATE_KEY` 注入的正是这把示例私钥（比如从 yaml 照抄过去）：拒绝启动。
- 完整 Compose 部署把 `GWA_AUTH_JWT_PRIVATE_KEY` 设成了必填。

- 只设置 `GWA_AUTH_JWT_PRIVATE_KEY`、不设公钥时，公钥由新私钥派生，yaml 里的示例公钥不再使用。
- 启动时会用当前密钥签一个探针令牌再验签；公私钥不配对直接启动失败，不会等到上线后令牌全部验签失败。

生成命令：

```bash
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out jwt_private_key.pem
openssl pkey -in jwt_private_key.pem -pubout -out jwt_public_key.pem
```

## pprof

`configs/server.yaml` 里 `server.rest.enable_pprof` 默认是 `false`。pprof 路由不经过登录鉴权，任何能访问 7788 的人都能读到内存、协程和命令行信息，还能触发 CPU profiling。

关闭时 7788 和 7789 上的 `/debug/*` 都返回 404。REST 和 SSE 的未匹配路由都是明确的 404/405，不会回退到 Go 的全局 `http.DefaultServeMux`（`net/http/pprof` 会在那里自动注册 `/debug/pprof/*`）。打开后路由注册在 7788 的服务路由上：标准路径 `/debug/pprof/`（`heap`、`goroutine`、`allocs` 等按名字访问）、`/debug/pprof/cmdline`、`/debug/pprof/profile`、`/debug/pprof/symbol`、`/debug/pprof/trace`，可以直接用 `go tool pprof http://<host>:7788/debug/pprof/heap`；原来的 `/debug/heap` 等别名也还在。SSE 端口不提供 pprof。

需要排查时，在 `configs/local/server.yaml` 里写：

```yaml
server:
  rest:
    enable_pprof: true
```

重启后生效。只在内网或本机可达的环境打开，用完删掉这段再重启。

## 监控

### 指标（Prometheus）

`configs/server.yaml` 里 `server.rest.enable_metrics` 默认 `false`，此时 `/metrics` 返回 404，不多开端口、不多采集。打开方式同 pprof，在 `configs/local/server.yaml` 里写 `server.rest.enable_metrics: true` 后重启。

`GET /metrics` 注册在 7788 上，和 `/healthz` 一样不经过认证、授权、访问日志和审计，**没有任何鉴权**，只应在内网可达：不要通过公网反向代理转发它，Prometheus 直接抓内网地址即可。

关键指标：

- `http_requests_total{route,method,code}`：请求数。统计在 REST 服务最外层，`code` 是客户端实际收到的最终状态码（错误映射后的 404/409、panic 后的 500、路由 404、请求解码 400、401 都按真实结果计一次）。`route` 是路由模板（如 `/admin/v1/users/{id}`），没匹配到路由的请求固定为 `unmatched`，不会出现原始 URL，不会因 ID 或随意路径产生新序列。
- `http_request_duration_seconds_bucket|sum|count{route,method}`：请求耗时（秒）。
- `go_*`、`process_*`：Go runtime 和进程默认指标（协程数、GC、内存、CPU、文件描述符）。

`/healthz`、`/readyz`、`/metrics` 本身不计入请求指标。

### 链路追踪（OTLP）

追踪中间件由 `server.rest.middleware.enable_tracing` 控制，默认已开，但没有配置 exporter 时是空操作。要上报，在 `configs/local` 的任一配置文件里加 `trace` 段，例如上报到 Jaeger 或 Tempo 的 OTLP 端口：

```yaml
trace:
  exporter: otlp-grpc        # 或 otlp-http；zipkin、std（标准输出，调试用）也可用
  endpoint: "jaeger:4317"    # otlp-http 默认端口 4318
  insecure: true             # 内网明文；上云用 TLS 时去掉
  sampler: 0.1               # 采样率，不写按 1.0
```

配置后每个请求产生 span，访问日志会带 `trace_id`、`span_id`，可凭它到 Jaeger/Tempo 查链路。不写 `trace` 段或不写 `endpoint` 时不上报，也不会报错。

## 文件存储

文件管理、头像、富文本图片存在哪里由 `configs/oss.yaml` 的 `oss.storage` 决定，每个部署选一种：

| 取值 | 存储 | 说明 |
|---|---|---|
| `minio`（默认，留空同此） | MinIO | 用 `oss.minio` 的连接配置，桶由第一次上传时自动创建 |
| `local` | 本地磁盘 | 文件放在 `oss.local.root_dir/{bucket}/{object}`。目录不存在会自动创建，不可写时启动失败。选它时不连 MinIO。读写删都限制在根目录内，路径上出现符号链接一律拒绝（根目录本身可以是链接），所以不要用符号链接把子目录挪到别处，要换位置就整体改 `root_dir` 或挂载 |

环境变量 `GWA_OSS_STORAGE`、`GWA_OSS_LOCAL_ROOT_DIR` 对应这两项（见 `oss.yaml` 的占位符）。完整 Compose 切到本地：在 `docker-compose.yaml` 里取消 `admin-service` 下两行注释，设成 `local` 和 `/app/data/storage`，文件就落在 `admin-data` 卷里；再去掉 `depends_on` 里的 minio，不需要 MinIO 时可以把 `minio` 服务和 `minio-data` 卷一起删掉。

两种存储下，下载、头像和富文本图片都经后端读出，浏览器不直接访问 MinIO 或磁盘：

- 文件下载走 `GET /admin/v1/file/download?fileId=`（要登录），响应一律 `Content-Disposition: attachment` 加 `X-Content-Type-Options: nosniff`，浏览器不会在本站内联渲染上传的内容。
- 头像地址存成 `/admin/v1/avatars/{userId}/{文件名}`，免登录读取，只能读头像目录下的图片，文件名是随机 UUID。旧版本把头像存成 `{download_host}/images/avatar/...`（没有协议头、指向私有桶，显示不出来），升级时由升级步骤 v3 按当前的 `oss.minio.download_host` 改写成新地址；当时用别的 `download_host` 上传的、或通过外链设置的头像不改。
- 富文本图片沿用签名地址 `/admin/v1/file/image`。
- 头像和签名图片这两个免登录地址只返回 png / jpeg / gif / webp / bmp 位图（按文件内容判断，不看扩展名），SVG、HTML、文本等一律 404；头像上传也只收这五种。本地存储不保存 Content-Type，读取时按文件头重新判断，和上传校验用的是同一个函数。

**本地目录备份**：本地模式下要备份 `root_dir` 整个目录（Compose 里是 `admin-data` 卷的 `storage/` 目录），和数据库一起备份、一起恢复，文件表记录和磁盘上的文件才对得上。直接复制目录即可（例如 `tar czf storage.tgz -C <root_dir> .`）；写入是先写临时文件再改名，不会复制到写了一半的文件。恢复后目录的属主要是运行后端的用户（镜像里是 `appuser`）。

**中途切换存储的后果**：不提供迁移工具。切换后旧存储里的文件仍在原处，但系统不再读它：

- 文件管理里已有的记录（`provider` 是原来的存储）下载、删除都会报「文件存放在其他存储中，与当前存储配置不一致」，记录不会被删；
- 已上传的头像、富文本图片显示不出来（新存储里找不到对象，返回 404），用户重新上传头像即可；
- 新上传的文件记成新的 `provider`。

确实要换，就自己把旧存储里的对象按同样的 `{bucket}/{object}` 结构拷到新存储，并把 `files` 表的 `provider` 改成新值（`MINIO` / `LOCAL`）。

## 上传限制与超时

- REST 服务最外层（早于 CORS、路由、JSON 解码和鉴权）统一限制请求体大小：文件上传 `/admin/v1/file/upload` 约 70.7 MiB（50 MiB 文件经 base64 膨胀后再加 4 MiB 余量），其他接口约 7.7 MiB（按头像上限 5 MiB 的 base64 再加 1 MiB）。`Content-Length` 超限时一个字节都不读直接返回 413；没有 `Content-Length` 的分块请求最多读到上限加 1 字节就返回 413。前置反向代理的 body 上限不要低于上传接口的值。
- REST 端口（7788）底层设了 `ReadHeaderTimeout=10s`、`ReadTimeout=5m`、`IdleTimeout=2m`，不设写超时，大文件下载和审计导出不受影响。SSE 在 7789，是单独的服务，不受这些超时影响。

## 审计归档目录

审计归档任务每天把超过保留期的审计日志导出到 `AUDIT_ARCHIVE_DIR`（默认 `./data/audit-archive`）后从库里删除。镜像里预建了 `/app/data` 并交给运行用户 `appuser`；完整 Compose 设置 `AUDIT_ARCHIVE_DIR=/app/data/audit-archive` 并把 `/app/data` 挂到 `admin-data` 卷。某张表查询、写文件或删除失败时，其他表照常处理，任务最后返回错误，asynq 会记为失败并重试。

## 审计日志的 IP 归属地（可选）

登录日志和操作日志里的 IP 归属地查的是 MaxMind 的 `GeoLite2-City.mmdb`（约 60MB）。这个文件在仓库的 `backend/app/admin/service/data/geoip/` 下，不编进二进制，默认镜像里也没有。服务从 `GEOIP_DB_PATH` 读它，默认 `./data/geoip/GeoLite2-City.mmdb`（按进程工作目录解析，本地 `make run` 时正好是仓库里那份）。

文件不存在或读不了时服务照常启动，第一次写审计日志时打一条 warn（带路径和原始错误），之后归属地字段留空，内网 IP 也不再标「局域网」。

容器部署要开启：把文件放进 `admin-data` 卷的 `geoip/` 目录（容器里是 `/app/data/geoip/GeoLite2-City.mmdb`，正好是默认路径），或者设 `GEOIP_DB_PATH` 指到别处。例如：

```bash
docker compose exec admin-service mkdir -p /app/data/geoip   # 卷是旧版镜像建的才需要
docker compose cp app/admin/service/data/geoip/GeoLite2-City.mmdb admin-service:/app/data/geoip/
docker compose restart admin-service
```

数据库在进程第一次用到时整个读进内存（约 60MB），放好或换掉文件后要重启服务才生效；运行中覆盖文件不影响正在跑的进程。只认城市库（GeoLite2-City / GeoIP2-City），放成别的库会当作加载失败处理。物理机（PM2）部署同理：放到服务工作目录下的 `data/geoip/`，或设 `GEOIP_DB_PATH`。

## 多实例部署

多个 admin 实例共享同一个数据库和同一个 Redis 时，下面这些跨实例协调都经 Redis 完成，不需要额外配置：

| 内容 | 做法 |
|---|---|
| 启动 | 自动迁移、版本化升级步骤、默认数据播种、接口/权限点/菜单同步、首次策略装载在 Redis 锁 `gowind:startup:migrate-and-seed` 内执行，并发启动的实例依次进行（最长等 10 分钟，超时启动失败）。持锁期间租约丢失（Redis 重启丢 key、断连超过 30 秒）时进程以退出码 1 退出，由编排重启。Redis 连不上时记 ERROR、不加锁继续启动 |
| 授权策略 | 任一实例改了角色/权限点/接口后 INCR `gowind:authz:policy_version` 并广播，其他实例重载；订阅断线重连时无条件重载，另外每 5 分钟全量重载一次（INCR 失败、版本号撞值时最多 5 分钟收敛） |
| 参数缓存 | 失效广播；订阅重连时清空本地缓存；每个条目最多缓存 5 分钟 |
| SSE 通知 | 经 Redis 频道转发，各实例投递给自己的连接 |
| 系统周期任务 | 审计归档同一轮只执行一次（见 [task_system.md](./task_system.md) 5.2） |

## 升级

换新版本的步骤：

1. **先备份数据库**（见下节「备份与恢复」）。升级步骤可能删表、删数据，没有回滚功能，出问题只能靠备份恢复。
2. 停旧进程（或滚动替换），用新镜像/新二进制启动。不需要手工跑 SQL。
3. 启动时，在多实例启动锁内依次执行：ent 自动迁移（只加表、加列、加索引）→ 版本化升级步骤 → 默认数据播种与接口/权限点/菜单同步。
   升级步骤定义在 `backend/app/admin/service/internal/data/schema_upgrade.go`，按版本号顺序执行，执行过的记在
   `sys_schema_upgrades` 表（版本号、名称、执行时间），以后不再执行。日志里每步有 `[UPGRADE] running step N ...` 和 `... done`。
   全新库同样会执行全部步骤（步骤对空库无副作用）。
4. `data.database.migrate: false` 时自动迁移和升级步骤都不执行，表结构由你自己维护。

升级步骤失败时进程启动失败，日志里有 `[UPGRADE] schema upgrade failed: schema upgrade step N <名称>: <原始错误>`：

- 失败的那一步不写记录，下次启动会从这一步重试，前面成功的步骤不会再跑；
- PostgreSQL / SQLite 下每一步在一个事务里，失败时这一步的改动整体回滚；MySQL 的 DDL（`DROP TABLE` 等）会隐式提交，
  含 DDL 的步骤失败后可能已经执行了一部分，步骤本身写成可以重复执行，修复原因后直接重启即可；
- 按错误信息处理（常见是权限不足、锁等待超时、库里有手工改过的结构）后重启；处理不了就用备份恢复到旧版本。
- `schema upgrade step 5 check_dict_entry_value_duplicates`：同一个字典类型下有值（`entry_value`）相同的字典项，
  新版本要在 `sys_dict_entries` 上建唯一索引 `uix_sys_dict_entries_type_id_entry_value`（同一类型下值不能重复，区分大小写）。
  错误信息列出重复的类型 ID、值和行数（最多 20 组）。这一步什么都没改；在字典管理里删掉或改掉多余的那几条后重启。

## 备份与恢复

程序内不提供数据库备份。用数据库自带工具（如 `pg_dump`）或运维平台做全量备份，并演练一次恢复。Docker Compose 部署的备份命令见上文「Docker Compose 部署 / 备份与恢复」。

## 本地覆盖配置

本机要连自己的数据库、Redis 或 MinIO 时，不要改 `backend/app/admin/service/configs/` 根下被 Git 跟踪的 yaml。在同级的 `configs/local/` 里放同名文件，只写要改的键，例如 `local/data.yaml` 里只保留 `data.database.source` 和 `data.redis`。

加载顺序：

1. 主配置目录。按目录读取时会跳过子目录，因此 `local/` 不会被主配置读两遍。
2. 若存在 `config.yaml`，远程配置源仍按原逻辑加载，并覆盖主配置里的同名键。
3. `configs/local/` 仅在目录存在时最后加载。合并是深度合并。这里显式写出的标量都会覆盖同名键，包括空字符串、false 和 0；没写的键保留前面的值。

`configs/local/` 在仓库根 `.gitignore` 里，也在 `backend/.dockerignore` 里，构建镜像时不会被打进去（Dockerfile 复制配置后还会再删一次 `local/`）。部署时可以把同名目录挂进容器的 `/app/configs/local`，用来覆盖镜像里的主配置，同样只放差异键。

### 配置里的环境变量占位符

配置加载时，所有 `GWA_` 开头的环境变量会按原名加入配置，yaml 里可以用 `${GWA_XXX:默认值}` 引用：设置了变量就用变量值，没设置用冒号后的默认值。目前用到的有：

| 占位符 | 位置 |
|---|---|
| `GWA_DB_PASSWORD` | `data.yaml` 的 `data.database.source` |
| `GWA_REDIS_PASSWORD` | `data.yaml` 的 `data.redis.password`、`server.yaml` 的 `server.asynq.uri` |
| `GWA_MINIO_ACCESS_KEY` / `GWA_MINIO_SECRET_KEY` | `oss.yaml` |
| `GWA_EXT_<NAME>_DSN` | `data.yaml` 的 `data.external_sources.<name>.dsn`（外部数据源，见下文） |

默认值和原来写死的开发口令一致，本地开发不设变量时行为不变。`configs/local/` 里写死的值同样会覆盖占位符。本地把主机名改成 `localhost` 的例子见 [windows-startup-guide.md](./windows-startup-guide.md) 第三步。

## 本地开发配置 hosts

完整模式下依赖服务不再映射宿主机端口，下面的 hosts 配置只对依赖模式（端口绑在 127.0.0.1）有意义。如需从宿主机访问，修改`hosts`文件（需要管理员权限）：

- Linux：`/etc/hosts`
- MacOS：`/private/etc/hosts`
- Windows：`C:\Windows\System32\drivers\etc\hosts`

增加以下内容——只对应 `docker-compose.yaml` 里**实际存在**的服务（postgres / redis / minio）：

```ini
127.0.0.1 postgres
127.0.0.1 redis
127.0.0.1 minio
```

> **沿革**：此处早期还列过 `consul` 与 `jaeger`，本仓现状没有这两种部署——`docker-compose.yaml` 里
> jaeger 整段（86 行起）是注释掉的，配置与代码里 `grep -i consul` 零命中，注册中心也未接入。
> 若二次开发自行引入 Consul，再按当时的形态补 hosts 与 `registry` 配置（历史坑：`consul` 作主机名会 502，
> 地址要写 `localhost:8500`）。
>
> **推荐做法**：本地开发使用依赖模式（libs_only），在 `configs/local/` 里把主机名覆盖成 `localhost`，无需修改 hosts，也不要改被跟踪的主配置
> （见 [windows-startup-guide.md](./windows-startup-guide.md) 第三步）。
>
> **与一键脚本的差异**：`scripts/env/install_windows_dev.ps1` 以管理员运行时写的是**带 `.local` 后缀**的
> 域名（其 50-51 行 `$services = @('postgres','mysql','redis','minio')` + `-DomainSuffix ".local"`，
> 由 `scripts/env/lib/host-utils.ps1:111,119-120` 拼成 `postgres.local` 等），与上面的裸主机名清单不一致；
> 其中 `mysql` 一项当前 compose 也未启用。两种写法各自自洽即可，**不要混用**：走脚本就在配置里写
> `postgres.local`，走本文清单就写 `postgres`，用 `localhost` 则两条都不需要。

## 上线前的访问日志

这次修复上线之前，访问日志会记下请求参数里的口令。登录请求是 AES 密文，密钥打在前端包的
`VITE_AES_KEY` 里，可以解回明文。创建用户当时是明文。这段时间产生的访问日志要清理，
或者限制访问。此期间新建过的用户，建议改一次密码。根因和修法见
`docs/plans/trim-and-own-deps.md` 的「字段隐藏、访问日志与创建用户口令」。

## 外部数据源

接客户已有的业务库（PostgreSQL / MySQL / SQL Server）时，在 `configs/data.yaml` 的 `data.external_sources` 下登记，写法和各项含义见 [crud_module_guide/external.md](./crud_module_guide/external.md)。部署时注意：

- **网络可达**：后端所在主机（Docker 部署时是 admin-service 容器）要能连到客户库的地址和端口，防火墙、白名单要提前开。
- **账号**：向客户要最小权限账号。只读模块用只读账号（只授 `SELECT`）；SQL Server 没有只读事务，只读完全靠账号权限，必须是只读账号。可写模块只授对应表的增删改查。
- **连接串放 `.env`**：每个源一个变量 `GWA_EXT_<NAME>_DSN`，`data.yaml` 里写 `dsn: "${GWA_EXT_<NAME>_DSN:}"`。Compose 部署还要在 `docker-compose.yaml` 的 `admin-service.environment` 里加一行 `- GWA_EXT_<NAME>_DSN=${GWA_EXT_<NAME>_DSN:-}`，变量才进得了容器（文件里有注释示例）。
- 连不上不影响启动，只记错误日志；`required: true` 的源参与 `/readyz`。
- 系统不会在外部库建表或改表，外部数据示例的表要用 `backend/sql/external_demo/` 里对应的脚本手动建。

## 健康检查

REST 服务（默认 `:7788`）提供两个免认证端点，供负载均衡、容器编排或监控探针使用：

- `GET /healthz`：存活探针，进程能响应就返回 200，不检查任何依赖。
- `GET /readyz`：就绪探针，依次 Ping 数据库、Redis 和 `required: true` 的外部数据源（各 2 秒超时；外部源失败时名字是 `external:<数据源名>`）。全部通过返回 200；任一失败返回 503，响应体只写失败的依赖名（`database unavailable` / `redis unavailable`），原始错误只记在服务端日志里，不返回连接信息。

两个端点手工注册在路由上，不经过认证、Casbin 鉴权、访问日志和审计日志中间件，高频探测不会写满日志。
