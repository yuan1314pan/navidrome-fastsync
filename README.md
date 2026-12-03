# Navidrome FastSync Gateway

零侵入 Navidrome 旁路加速网关：将 `/rest/search3.view` 空查询全量分页变为**内存快照直出**（500 首/页预压缩 Gzip），支持 30+ 高并发极速同步数十万首曲库；其余所有接口（播放流、封面、搜索、Web UI 等）透明反向代理给原版 Navidrome，不影响原版升级。

## 核心特性

- **零侵入部署**：独立旁路运行，不修改原版 Navidrome 源码与数据，只读读取 `navidrome.db`。
- **内存快照 + 预压缩 Gzip**：无深分页 SQLite 扫描开销，30 万曲库常驻内存仅约 40–60 MB。
- **自动增量检测刷新**：后台默认每 60 秒检测曲库与收藏变更，无锁原子切换快照。
- **完整鉴权与多用户隔离**：复用原版 Navidrome `/rest/ping.view` 鉴权（短缓存 5 分钟），并自动叠加各用户的收藏、评分与播放次数。
- **幂等安装升级**：一键命令可重复执行，自动覆盖更新并重启，不会产生重复进程或端口冲突。

---

## 一、一键部署

### 方式 A：飞牛 fnOS 一键部署（应用商店版 Navidrome，推荐）

直接复制运行，自动定位飞牛 `/vol*/@app*` 下的 `navidrome.db`，采用 `--network host` 模式（无需手填目录和内网 IP，重复执行自动替换旧容器）：

```bash
DB=$(sudo find /vol*/@app* -name "navidrome.db" 2>/dev/null | head -n1); \
echo "找到数据库: $DB"; \
[ -n "$DB" ] || { echo "❌ 未找到 navidrome.db"; exit 1; }; \
docker rm -f navidrome-fastsync 2>/dev/null || true; \
docker run -d --name navidrome-fastsync --restart unless-stopped \
  --network host \
  -v "$(dirname "$DB"):/data" \
  -e LISTEN_ADDR=":4534" \
  -e UPSTREAM_URL="http://127.0.0.1:4533" \
  -e NAVIDROME_DB_PATH="/data/navidrome.db" \
  ghcr.io/yuan1314pan/navidrome-fastsync:latest && \
sleep 5 && docker logs navidrome-fastsync
```

> 提示：如果飞牛开启了防火墙，请在 **系统设置 → 安全性 → 防火墙** 中放行 **TCP 4534** 端口。

### 方式 B：通用 Docker 一键运行

将 `/你的Navidrome数据目录`（包含 `navidrome.db` 的目录，注意不是音乐文件目录）和 `你的Navidrome内网地址` 替换为实际值后执行（重复运行会自动替换旧容器）：

```bash
docker rm -f navidrome-fastsync 2>/dev/null || true; \
docker run -d --name navidrome-fastsync --restart unless-stopped \
  -p 4534:4534 \
  -v /你的Navidrome数据目录:/data \
  -e UPSTREAM_URL="http://你的Navidrome内网地址:4533" \
  -e NAVIDROME_DB_PATH="/data/navidrome.db" \
  ghcr.io/yuan1314pan/navidrome-fastsync:latest
```

> 如果 Navidrome 也是 Docker 容器运行，也可以把 `-v ...` 替换为 `--volumes-from 你的Navidrome容器名` 自动共享 `/data`。

### 方式 C：Linux 一键安装 / 升级（`systemd` 托管，无需 Docker）

自动识别 `amd64` / `arm64` 架构，重复执行即可一键升级：

```bash
UPSTREAM_URL="http://127.0.0.1:4533" \
NAVIDROME_DB_PATH="/var/lib/navidrome/navidrome.db" \
curl -fsSL https://raw.githubusercontent.com/yuan1314pan/navidrome-fastsync/main/install.sh | sudo -E bash
```

一键卸载：

```bash
curl -fsSL https://raw.githubusercontent.com/yuan1314pan/navidrome-fastsync/main/install.sh | sudo bash -s -- --uninstall
```

---

## 二、环境变量说明

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `LISTEN_ADDR` | `:4534` | 网关监听地址与端口 |
| `UPSTREAM_URL` | `http://127.0.0.1:4533` | 原版 Navidrome 地址 |
| `NAVIDROME_DB_PATH` | `/data/navidrome.db` | Navidrome 的 `navidrome.db` 路径 |
| `REFRESH_SECONDS` | `60` | 快照变更检测周期（秒） |
| `AUTH_CACHE_SECONDS` | `300` | 鉴权结果缓存时间（秒） |

---

## 三、接入与验证

1. 将反代（Nginx / Caddy / Lucky / 宝塔）或客户端连接的 Navidrome 端口指向 **`4534`**（建议开启 HTTP/2，并放开 `/rest/search3.view` 的频率限制）。
2. 检查服务健康状态与快照曲库数：
   ```bash
   curl -s http://127.0.0.1:4534/healthz
   # 返回示例: {"status":"ok","songs":30000}
   ```
3. 检查接口是否命中内存快照：
   ```bash
   curl -sI "http://127.0.0.1:4534/rest/search3.view?query=&songCount=1&songOffset=0&artistCount=0&albumCount=0&f=json&u=用户名&p=密码&v=1.16.1&c=Test" | grep -i x-fastsync
   # 返回: X-FastSync-Cache: HIT
   ```
4. **流云音乐客户端**：在同步选项弹窗中**长按 `🚀 快速同步（实验性）`**即可启用高并发快速同步模式（短按保持默认串行模式）。
