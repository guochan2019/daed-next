# DaeStudio 可选精简统计内核

本包是 DaeStudio 于 2026-12-31 修改的 [dae v2.1.3](https://github.com/daeuniverse/dae/releases/tag/v2.1.3)，版本为 `v2.1.3-daestudio.1`，按 GNU AGPL-3.0-only 分发。标准安装包继续使用官方内核。已使用独立 API、自建监控或包管理器维护 dae 的设备，建议保留原内核。

升级到 DaeStudio v2.2.2 后，按 CPU 架构下载本包并校验发布页 SHA256SUMS。解压后用包内 SHA256SUMS 校验 dae 文件。备份原内核和配置后，在已开启登录保护的 LuCI 内嵌面板中选择「安装本地内核」，选取解压出的 `dae` 文件。此操作会重启运行中的服务、短暂断网，并重置出口累计值。可通过相同入口装回原版。面板在线更新内核时始终使用官方版本。

在「运行分析 → 出口流量」中选择「仅用户态转发」或「转发与内核直连」。切换统计设置后需停止并重新启动 dae。精简功能只在监听 127.0.0.1:19527、使用 64 位小写十六进制令牌、未开启匿名访问、配置写入、跨域、额外主机和 UI 时启用。使用相同配置的自建 API 也会受限。启动日志出现 DaeStudio: serving outbound counters only 表示已生效。

只提供两个经鉴权的只读接口 `/api/v1/runtime/outbounds` 与 `/api/v1/runtime/direct-stats`。出口响应附带直连观测状态。跳过 API 专用的 DNS 和逐连接历史、事件和日志缓冲、路由追踪匹配器以及流量和内存历史采样。保留转发、出口计数、常规日志和面板独立的 WAN 用量。完整模式继续使用上游的 eBPF 直连观测程序，仍有逐包开销。

## 源代码和重建

包中 `rebuild/source.tar.gz` 含修改后源码及 BPF 头文件，`rebuild/dae-v2.1.3.patch` 为全部修改。完整上游源归档包含所需 Go 依赖，构建脚本自动下载并核验固定 SHA-256。离线时可用 DAE_SOURCE_ARCHIVE 指定该归档的本地路径。在 Linux x86_64 上使用 Go 1.27.5、Clang 和 LLVM（支持 BPF 后端）、make、patch、curl、tar 和 xz，从解压后的目录运行 `sh rebuild/build.sh ./dist`。新包输出到 dist。源代码也可从 [DaeStudio v2.2.2](https://github.com/skylink9119/DaeStudio/tree/v2.2.2/deploy/usage-core) 获取。
