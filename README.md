# Navidrome FastSync Gateway

零侵入 Navidrome 旁路加速网关：将 `/rest/search3.view` 空查询全量分页变为内存快照直出（500 首/页预压缩 Gzip），支持 30+ 高并发极速同步，其他所有接口透明反向代理给原版 Navidrome。

---

## 一、发布者首次上线步骤（本机无需装 Go / Docker）

1. 在 GitHub 新建一个仓库 `yuan1314pan/navidrome-fastsync`。
2. 在 `Tools/navidrome-fastsync` 目录中推送并打标签：
   ```bash
   git init
   git add .
   git commit -m "init navidrome-fastsync"
   git branch -M main
   git remote add origin https://github.com/yuan1314pan/navidrome-fastsync.git
   git push -u origin main
   git tag v1.0.0
   git push origin v1.0.0
   ```
3. 等待 GitHub Actions 自动跑完（约 1–2 分钟），即会自动发布：
   - Linux `amd64` / `arm64` 单文件二进制（GitHub Releases）
   - 多架构 Docker 镜像 `ghcr.io/yuan1314pan/navidrome-fastsync:latest`

---

## 二、给最终用户的一键安装命令（幂等，重复运行自动更新不重复启动）

### 方式 A：Linux 直接安装（`systemd` 托管，无需 Docker）

```bash
UPSTREAM_URL="http://127.0.0.1:4533" \
NAVIDROME_DB_PATH="/var/lib/navidrome/navidrome.db" \
curl -fsSL https://raw.githubusercontent.com/yuan1314pan/navidrome-fastsync/main/install.sh | sudo -E bash
```

一键卸载：

```bash
curl -fsSL https://raw.githubusercontent.com/yuan1314pan/navidrome-fastsync/main/install.sh | sudo bash -s -- --uninstall
```

### 方式 B：Docker 一键运行（防重复）

```bash
docker rm -f navidrome-fastsync 2>/dev/null || true; \
docker run -d --name navidrome-fastsync --restart unless-stopped \
  -p 4534:4534 \
  -v /你的Navidrome数据目录:/data \
  -e UPSTREAM_URL="http://你的Navidrome内网地址:4533" \
  -e NAVIDROME_DB_PATH="/data/navidrome.db" \
  ghcr.io/yuan1314pan/navidrome-fastsync:latest
```

---

## 三、验证是否生效

```bash
curl -s http://127.0.0.1:4534/healthz
# 返回类似: {"status":"ok","songs":30000}
```

```bash
curl -sI "http://127.0.0.1:4534/rest/search3.view?query=&songCount=1&songOffset=0&artistCount=0&albumCount=0&f=json&u=用户名&p=密码&v=1.16.1&c=Test" | grep -i x-fastsync
# 返回: X-FastSync-Cache: HIT
```
