# 上游同步流程

本仓库是 [DaeStudio](https://github.com/skylink9119/DaeStudio)（MIT）的下游构建，版本号与上游保持一致，补丁以独立 commit 叠在 `main` 上。

## 远端

```bash
git remote -v
# upstream  https://github.com/skylink9119/DaeStudio.git
# origin    git@github.com:guochan2019/daed-next.git   （首次推送后）
```

## 同步一次新版本

```bash
git fetch upstream --tags
git checkout main

# 方式一：把补丁 rebase 到新 tag 上（历史干净）
git rebase --onto upstream/vX.Y.Z <上一个上游基线> main

# 方式二：直接合并上游 tag（简单，历史多一个 merge commit）
git merge upstream/vX.Y.Z
```

补丁集中在 `internal/prober/entry.go` 与 `internal/prober/entry_test.go`，冲突时按以下原则处理：

- 保留上游对探测流程/超时的改动
- 重新应用两条规则：手动节点（`SubID == ""`）放行保留地址；私网/CGNAT 目标按 `local` 处理
- 跑 `go test ./...`，确认 `TestProbeReservedPolicy`、`TestIsLocalProbeAddress` 通过

## 发版

```bash
git tag vX.Y.Z
git push origin main --tags
```

tag 必须是严格的 `vX.Y.Z`（面板自更新只认三段式版本号），CI 会构建 deb/ipk/run/tar.gz 与 `SHA256SUMS` 并发布 release。

## 验收清单

- [ ] `go test ./...` 通过
- [ ] release 资产包含 `daed-next_X.Y.Z_amd64.deb` 与 `SHA256SUMS`
- [ ] `SHA256SUMS` 中存在该 deb 的条目
- [ ] 二进制内 `DefaultUpdateRepo` 指向 `guochan2019/daed-next`
- [ ] 在测试机安装后，面板自更新检查指向本仓库

## 版本号映射

本仓库版本号独立递增，不与上游共用 tag：

| 本仓库 | 对应上游 | 备注 |
|---|---|---|
| v2.0.17 | v2.0.9 | 两个入口测速补丁 + 概览页实时吞吐行上移 + 终端设备日志/统计 + 固定 IP 排序 + dae 日志时间戳 + native 探测显式 opt-in + LXC 告警精简 |
| v2.0.16 | v2.0.9 | 两个入口测速补丁 + 概览页实时吞吐行上移 + 终端设备日志/统计 + 固定 IP 排序 + dae 日志时间戳 + native 探测显式 opt-in |
| v2.0.15 | v2.0.9 | 两个入口测速补丁 + 概览页实时吞吐行上移 + 终端设备日志/统计 + 固定 IP 排序 + dae 日志时间戳 |
| v2.0.14 | v2.0.9 | 两个入口测速补丁 + 概览页实时吞吐行上移 + 终端设备日志/统计 + 固定 IP 排序 |
| v2.0.13 | v2.0.9 | 两个入口测速补丁 + 概览页实时吞吐行上移 + 终端设备日志/统计（速率按采样差计算） |
| v2.0.12 | v2.0.9 | 两个入口测速补丁 + 概览页实时吞吐行上移 + 终端设备日志/统计 |
| v2.0.11 | v2.0.9 | 两个入口测速补丁 + 概览页实时吞吐行上移 + 终端设备日志链路修复 |
| v2.0.10 | v2.0.9 | 两个入口测速补丁 + 概览页实时吞吐行上移 |

每次 release 的说明中都会标注对应的上游版本；同步上游后在 README 的版本表中追加一行。
