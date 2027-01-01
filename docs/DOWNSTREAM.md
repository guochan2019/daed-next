# 下游补丁清单

本仓库是 [DaeStudio](https://github.com/skylink9119/DaeStudio)（MIT）的下游构建。

- 当前上游基线：`v2.2.2`
- 当前下游版本：`v2.3.0`
- 当前基线：上游 `v2.2.2`；下游 `v2.3.0` 为同步基线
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
| D7 | **已退休**：上游 v2.1.2 新概览将实时指标卡放在连通性条上方，不再保留下移布局 | `web/js/app.js` | 不适用 |
| D8 | LXC 下终端告警不提示 `无法读取 nf_conntrack` | `internal/daemon/clients.go` | `/api/v1/clients` 文案 |
| D9 | LXC 下概览分组流量使用 dae native `/api/v1/runtime/outbounds` 的 outbound 累计字节差分，不依赖 `nf_conntrack`；前端优先 `outboundTraffic`，回退 `endpointTraffic` | `internal/daemon/outbound_traffic.go`、`internal/daemon/manager.go`、`web/js/app.js` | 新增 outbound tracker 单测；50.3 `/api/v1/stats` 的 `outboundTraffic`；概览分组卡片非零流量 |
| D10 | 暂不启用上游出口统计：只隐藏 UI「启用统计」入口（后端 usage 代码保留供后续适配），保留 D3/D9 的 `127.0.0.1:9527` 匿名 native API，避免 usage include 的第二个 `api { }` 覆盖监听地址并开启 token 鉴权 | `web/js/usage.js`、`tests/panel.browser.cjs` | 出口流量页不显示 `data-usage-settings`；D3/D9 单测与 50.3 接口正常 |
| D11 | 下游 release 不自动构建可选 `usage-core`，只有显式 `BUILD_USAGE_CORE=1` 才构建；保持标准 dae 内核与 24 个 release 资产 | `scripts/package_release.sh` | release 资产无 `daed-next-offline-usage-core-*`；`sha256sum` 清单正常 |

## 版本规则

- 下游版本独立编排，不与上游 tag 同名。
- 上游 `v2.1.2` → 下游基线 `v2.2.0`；补丁版 `v2.2.1`；上游 `v2.2.2` → 下游 `v2.3.0`。
- 上游版本只记录在 README / 本文件的映射表中。
- 每次发布同步更新：`Makefile VERSION`、`README.md` 版本映射、`docs/UPSTREAM.md` 映射表、`web/index.html` 的静态兜底版本、`internal/daemon/panel_update.go` 的默认版本。

## 同步冲突处理

- 上游普通业务改动：接受上游。
- 本表现存 D1-D6、D8-D11 涉及文件：保留本表行为，再吸收上游必要结构变化；D7 已退休。
- 禁止 `git checkout --theirs <file>` 或 `git checkout --ours <file>` 整文件覆盖。
- 遇到上游删除我们的文件（如 `docs/UPSTREAM.md`）：保留本仓库版本。
- `internal/prober/entry.go` 是最高风险文件：上游版本本身不含 D1/D2；合并时必须保留本仓库实现，禁止整文件接受上游。
- `scripts/build_packages.py`：保留上游版本号变更与我们的 logfile 参数，二者同时存在。
- `web/js/store.js`：保留 D6；`web/js/app.js` 使用上游新版概览布局（D7 已退休），同时保留 D9 的 `outboundGroupTraffic()`/`computeGroupTraffic()` 回退。
- `internal/compiler/render.go`：保留 D3 的 `127.0.0.1:9527` API；上游 usage include 默认不启用（D10），不要在此文件再叠加第二个 `api { }`。
- `scripts/package_release.sh`：保留 D11，不在 GitHub Actions 自动编译可选 usage-core。
- `.github/workflows/release.yml`：保留下游精简流水线，不照搬上游 Docker/APK/offline 构建；只补必要测试。

## 同步前检查

```bash
git status --short
git fetch upstream --no-tags
git fetch upstream refs/tags/v2.2.2:refs/remotes/upstream/tag-v2.2.2
git switch -c sync/upstream-v2.2.2 main
git merge --no-ff upstream/tag-v2.2.2
```

## 同步后验收

```bash
go test -race ./...
go vet ./...
node --test tests/clients.test.mjs tests/store.test.mjs tests/dns.test.mjs tests/routing.test.mjs tests/diagnostics.test.mjs tests/usage.test.mjs
python3 tests/test_suite.py
python3 -m unittest discover -s tests -p 'test_preview_usage.py' -v
```

另需确认：

- D1/D2：手动 100.x 节点可测速，订阅 100.x 仍拒绝，回环仍拒绝
- D3/D4：终端统计正常，native probe 默认不启用
- D5：deb postinst 含 logfile 参数，最近连接时间非空
- D6：终端设备按 IP 排序
- D8：LXC 告警不含 `无法读取 nf_conntrack`
- D10：出口流量页不显示启用统计按钮，D3/D9 正常
- D11：release 资产保持 24 个，含 `daed-next_X.Y.Z_amd64.deb` 与 `SHA256SUMS`
