# 上游同步流程

本仓库是 [DaeStudio](https://github.com/skylink9119/DaeStudio)（MIT）的下游构建。上游同步固定使用 **独立分支 + merge**，不改写公开 `main` 历史；补丁清单见 [`DOWNSTREAM.md`](DOWNSTREAM.md)。

## 远端

```bash
git remote -v
# upstream  https://github.com/skylink9119/DaeStudio.git
# origin    git@github.com:guochan2019/daed-next.git
```

## 固定同步流程

```bash
# 1. 记录当前状态
git status --short
git log -1 --oneline

# 2. 只取需要同步的上游 tag，避免本地同名 tag 冲突
git fetch upstream --no-tags
git fetch upstream refs/tags/v2.1.0:refs/remotes/upstream/tag-v2.1.0

# 3. 独立分支
git switch -c sync/upstream-v2.1.0 main
git merge --no-ff upstream/tag-v2.1.0

# 4. 按 docs/DOWNSTREAM.md 解决冲突，不用整文件 ours/theirs

# 5. 验证
go test -race ./...
go vet ./...
node --test tests/clients.test.mjs
node --test tests/store.test.mjs

# 6. 合回 main，发下游版本
git switch main
git merge --ff-only sync/upstream-v2.1.0
git tag v2.1.2
git push origin main
git push origin refs/tags/v2.1.1
```

不使用：

```bash
git rebase upstream/main
git push --force origin main
```

原因：`main` 已有公开发布和 tag，rebase 会改写历史；merge 保留补丁 commit 和回滚点。

## 冲突原则

- 上游普通业务改动：接受上游。
- `docs/DOWNSTREAM.md` 的 D1-D8 补丁：保留本仓库行为，再吸收上游结构调整。
- 上游删除 `docs/UPSTREAM.md`：保留本仓库版本。
- `internal/prober/entry.go`：上游版本不包含 D1/D2；合并时保留本仓库实现，禁止整文件接受上游。
- `scripts/build_packages.py`：同时保留上游版本号变更与 D5 的 logfile 参数。
- `web/js/app.js`、`web/js/store.js`：保留 D6/D7，同时合并上游草稿保护与节点懒加载。
- `.github/workflows/release.yml`：保留本仓库精简流水线，不照搬上游 Docker/APK/offline 步骤。

## 版本号规则

- 主版本/次版本跟随上游，下游补丁号独立递增。
- 上游 `v2.0.9` → 下游 `v2.0.10` 至 `v2.0.17`。
- 上游 `v2.1.0` → 下游 `v2.1.2`（v2.1.1 的静态兜底版本修正）。
- 不直接复用上游 tag，避免同名 tag 冲突。
- 发布前同步修改：`Makefile VERSION`、`README.md` 版本映射、本文件映射表、`web/index.html` 静态兜底版本、`internal/daemon/panel_update.go` 默认版本。

## 验收清单

- [ ] `go test -race ./...` 通过
- [ ] `go vet ./...` 通过
- [ ] `node --test tests/clients.test.mjs` 通过
- [ ] `node --test tests/store.test.mjs` 通过
- [ ] D1：手动 100.x 节点可测速，订阅 100.x 仍拒绝
- [ ] D3/D4：终端统计正常，native probe 默认不启用
- [ ] D5：deb postinst 含 `--logfile` / `--logfile-maxbackups`
- [ ] D6：终端设备按 IP 排序
- [ ] D7：概览页指标行位置未变
- [ ] D8：LXC 告警不含 `无法读取 nf_conntrack`
- [ ] release 资产包含 `daed-next_X.Y.Z_amd64.deb` 与 `SHA256SUMS`
- [ ] 二进制内 `DefaultUpdateRepo` 指向 `guochan2019/daed-next`
- [ ] onekey-daes `FALLBACK_VER` 同步到新 tag

## 版本号映射

| 本仓库 | 对应上游 | 备注 |
|---|---|---|
| v2.1.2 | v2.1.0 | 修正前端静态版本兜底 |
| v2.1.1 | v2.1.0 | 配置草稿保护 + 节点按需加载 + 下游补丁 D1-D8 |
| v2.0.17 | v2.0.9 | LXC 告警精简 |
| v2.0.16 | v2.0.9 | native probe 显式 opt-in |
| v2.0.15 | v2.0.9 | dae 日志时间戳 |
| v2.0.14 | v2.0.9 | 固定 IP 排序 |
| v2.0.13 | v2.0.9 | native 速率按采样差 |
| v2.0.12 | v2.0.9 | native API 终端统计 |
| v2.0.11 | v2.0.9 | 终端日志链路修复 |
| v2.0.10 | v2.0.9 | 入口测速补丁 + 概览布局 |
