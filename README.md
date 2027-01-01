# DaeNext（`daed-next`）

[`dae`](https://github.com/daeuniverse/dae) eBPF 透明代理引擎的可视化控制面板，基于 [DaeStudio](https://github.com/skylink9119/DaeStudio)（MIT License）的下游构建。

功能与上游一致，并维护以下下游补丁（完整清单见 `docs/DOWNSTREAM.md`）：

- 暂不启用上游“出口统计”入口，保留 D3/D9 使用的本机 9527 native API；同步上游 v2.2.x 时避免两个 `api { }` 块互相覆盖（D10）
- 下游 release 不自动构建可选 `usage-core`，继续使用标准 `dae` 内核（D11）

- 手动添加的私网 / CGNAT（Tailscale `100.64/10`）节点可参与面板测速；订阅节点仍拒绝，回环 / 链路本地 / 组播始终拒绝
- 私网 / CGNAT 目标不再触发 `<2ms` 的“疑似透明代理拦截”判定
- systemd 安装分支为 dae 增加文件日志，配合 `debug` 级别让「终端设备」在 LXC/旁路网关下能显示 IP → 出口
- 通过 dae native API 为「终端设备」补齐代理流量的 activeConns、累计上传/下载字节和实时速率

## 版本说明

版本号由本仓库独立编排，上游版本只记录对应关系，避免回退或混淆：

| 本仓库 | 对应上游 | 内容 |
|---|---|---|
| `v2.3.0` | `v2.2.2` | 同步上游 v2.1.3–v2.2.2（DNS 规则编辑、运行分析、内存优化、WAN 用量/出口统计）；保留 D1–D6/D8/D9；暂不启用出口统计（D10），不自动构建可选 usage-core（D11） |
| `v2.2.1` | `v2.1.2` | 修复 LXC 下概览分组流量：改用 dae native `/api/v1/runtime/outbounds`，不依赖 nf_conntrack |
| `v2.2.0` | `v2.1.2` | 上游全新概览/面板外观 + DNS/分流/策略组更新；取消 D7 概览布局补丁 |
| `v2.1.2` | `v2.1.0` | 修正 v2.1.1 前端静态版本兜底 |
| `v2.1.1` | `v2.1.0` | 上游全部功能 + 配置草稿保护 + 节点按需加载 + 下游探测/native 统计/日志/排序/告警补丁 |
| `v2.0.17` | `v2.0.9` | 上游全部功能 + 两个入口测速补丁 + 概览页实时吞吐行上移 + 终端设备日志/统计 + 固定 IP 排序 + dae 日志时间戳 + native 探测显式 opt-in + LXC 告警精简 |
| `v2.0.16` | `v2.0.9` | 上游全部功能 + 两个入口测速补丁 + 概览页实时吞吐行上移 + 终端设备日志/统计 + 固定 IP 排序 + dae 日志时间戳 + native 探测显式 opt-in |
| `v2.0.15` | `v2.0.9` | 上游全部功能 + 两个入口测速补丁 + 概览页实时吞吐行上移 + 终端设备日志/统计 + 固定 IP 排序 + dae 日志时间戳 |
| `v2.0.14` | `v2.0.9` | 上游全部功能 + 两个入口测速补丁 + 概览页实时吞吐行上移 + 终端设备日志/统计 + 固定 IP 排序 |
| `v2.0.13` | `v2.0.9` | 上游全部功能 + 两个入口测速补丁 + 概览页实时吞吐行上移 + 终端设备日志/统计（速率按采样差计算） |
| `v2.0.12` | `v2.0.9` | 上游全部功能 + 两个入口测速补丁 + 概览页实时吞吐行上移 + 终端设备日志/统计 |
| `v2.0.11` | `v2.0.9` | 上游全部功能 + 两个入口测速补丁 + 概览页实时吞吐行上移 + 终端设备日志链路修复 |
| `v2.0.10` | `v2.0.9` | 上游全部功能 + 两个入口测速补丁 + 概览页实时吞吐行上移 |

上游发布新版本后，按 [`docs/UPSTREAM.md`](docs/UPSTREAM.md) 同步并递增本仓库版本号；每个 release 说明都会标注对应的上游版本。

## 安装

推荐使用一键脚本（Debian 12/13）：

```bash
bash <(wget -qO- https://github.com/guochan2019/onekey-daes/releases/latest/download/onekey-daes.sh)
```

也可以从 [Releases](https://github.com/guochan2019/daed-next/releases/latest) 手动下载：

```bash
VER=2.3.0
curl -fLO "https://github.com/guochan2019/daed-next/releases/download/v${VER}/daed-next_${VER}_amd64.deb"
curl -fLO "https://github.com/guochan2019/daed-next/releases/download/v${VER}/SHA256SUMS"
sha256sum -c <(grep "daed-next_${VER}_amd64.deb" SHA256SUMS)
sudo dpkg -i "daed-next_${VER}_amd64.deb"
```

发行页提供 deb（amd64 / arm64 / i386）、ipk、离线安装包、静态二进制和 `SHA256SUMS`。

## 运行

| 项 | 位置 |
|---|---|
| 面板地址 | `http://<host>:2023` |
| 服务名 | `daed-next` |
| 配置文件 | `/etc/dae/config.dae` |
| 数据目录 | `/etc/dae/daed-next` |
| 二进制 | `/usr/local/bin/daed-next` |

面板以 root 运行，依赖已安装的 `dae` 内核。默认未设置密码，仅建议在可信内网使用；对外访问请加 HTTPS 反代或走 SSH 隧道。

## 构建

要求 Go 1.27.5，项目零第三方依赖：

```bash
make build VERSION=v2.3.0 DEFAULT_REPO=guochan2019/daed-next
make build-all VERSION=v2.3.0 DEFAULT_REPO=guochan2019/daed-next

DAED_NEXT_VERSION=2.3.0 sh ./scripts/package_release.sh
```

推送严格 `vX.Y.Z` 格式的 tag 会触发 CI：测试 → 交叉编译 → 打包 → 回环探测回归 → 生成 `SHA256SUMS` → 发布 release。

## 上游同步

同步流程、冲突处理与验收清单见 [`docs/UPSTREAM.md`](docs/UPSTREAM.md)。

## 许可证

MIT License，版权归上游作者所有，详见 [LICENSE](LICENSE)。
