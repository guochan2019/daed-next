# 下游补丁清单

本仓库是 [DaeStudio](https://github.com/skylink9119/DaeStudio)（MIT）的下游构建。

- 当前上游基线：`v2.1.0`
- 当前下游版本：`v2.1.1`
- 本次同步：上游 `v2.1.0` → 下游 `v2.1.1`
- 上游 remote：`https://github.com/skylink9119/DaeStudio.git`

所有补丁都必须记录在这里。同步上游时按本表逐项保留，禁止整文件接受上游。

## 补丁表

| ID | 行为 | 主要文件 | 回归测试/验收 |
|---|---|---|---|
| D1 | 手动添加的私网 / CGNAT（Tailscale `100.64/10`）节点允许入口测速；订阅节点仍拒绝私网/CGNAT；回环、链路本地、组播始终拒绝 | `internal/prober/entry.go`、`internal/prober/entry_test.go` | `TestManualNodeProbeAddressPolicy`、50.3 的 100.x 节点测速 |
| D2 | 本地/私网低延迟不触发 `<2ms` 透明代理“疑似”判定 | `internal/prober/entry.go` | `TestIsLocalProbeAddress` |
| D3 | native API 终端统计：代理流量的 activeConns、累计字节、速率；速率用采样字节差计算 | `internal/compiler/render.go`、`internal/daemon/native_stats.go`、`native_stats_test.go`、`native_stats_rates_test.go`、`clients.go` | native stats 单测；50.3 `/api/v1/clients` 非零代理流量 |
| D4 | dae native HTTP probe 必须显式设置 `DAESTUDIO_DAE_API_ADDR`，默认仍走 TCP 入口测速 | `internal/prober/native.go`、`internal/prober/prober.go` | `TestNativeProbeRequiresExplicitAddress`；`/api/v1/nodes/probe` 方法应为 `tcp/tls` |
| D5 | dae 文件日志、日志时间戳、`--logfile-maxbackups`；新建 unit 与安装包保持同一参数 | `internal/daemon/manager.go`、`scripts/install.sh`、`scripts/build_packages.py` | `dpkg-deb -e` 检查 postinst；`recentConns[].time` 非空 |
| D6 | 终端设备表格固定按 IP 升序，不随实时速率/连接数跳动 | `web/js/clients.js`、`web/js/store.js` | `node --test tests/clients.test.mjs` |
| D7 | 概览页运行时指标行保持现有布局 | `web/js/app.js` | `-mock` 页面 DOM/截图 |
| D8 | LXC 下终端告警不提示 `无法读取 nf_conntrack` | `internal/daemon/clients.go` | `/api/v1/clients` 文案 |

## 版本规则

- 主版本/次版本跟随上游；下游补丁号独立递增。
- 上游 `v2.1.0` → 首个下游版本为 `v2.1.1`。
- 不直接使用上游同名 tag，避免本地/远端 tag 冲突。
- 每次发布同步更新：`Makefile VERSION`、`README.md` 版本映射、`docs/UPSTREAM.md` 映射表、`web/index.html` 的静态兜底版本、`internal/daemon/panel_update.go` 的默认版本。

## 同步冲突处理

- 上游普通业务改动：接受上游。
- 本表 D1-D8 涉及文件：保留本表行为，再吸收上游必要结构变化。
- 禁止 `git checkout --theirs <file>` 或 `git checkout --ours <file>` 整文件覆盖。
- 遇到上游删除我们的文件（如 `docs/UPSTREAM.md`）：保留本仓库版本。
- `internal/prober/entry.go` 是最高风险文件：上游版本本身不含 D1/D2；合并时必须保留本仓库实现，禁止整文件接受上游。
- `scripts/build_packages.py`：保留上游版本号变更与我们的 logfile 参数，二者同时存在。
- `web/js/app.js`、`web/js/store.js`：合并上游草稿保护/节点懒加载，同时保留 D6/D7。
- `.github/workflows/release.yml`：保留下游精简流水线，不照搬上游 Docker/APK/offline 构建；只补必要测试。

## 同步前检查

```bash
git status --short
git fetch upstream --no-tags
git fetch upstream refs/tags/v2.1.0:refs/remotes/upstream/tag-v2.1.0
git switch -c sync/upstream-v2.1.0 main
git merge --no-ff upstream/tag-v2.1.0
```

## 同步后验收

```bash
go test -race ./...
go vet ./...
node --test tests/clients.test.mjs
node --test tests/store.test.mjs
```

另需确认：

- D1/D2：手动 100.x 节点可测速，订阅 100.x 仍拒绝，回环仍拒绝
- D3/D4：终端统计正常，native probe 默认不启用
- D5：deb postinst 含 logfile 参数，最近连接时间非空
- D6：终端设备按 IP 排序
- D7：概览页指标行位置未变
- D8：LXC 告警不含 `无法读取 nf_conntrack`
