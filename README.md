# DaeStudio (`daed-next`) · 新一代高性能 `dae` 可视化控制面板

**DaeStudio (`daed-next`)** 是专为 Linux eBPF 透明代理引擎 [`dae`](https://github.com/daeuniverse/dae) 设计的独立全栈管理面板。提供订阅、节点、策略组、分流规则和配置快照管理。

[下载安装包](https://github.com/skylink9119/DaeStudio/releases/latest) · [查看发行记录](https://github.com/skylink9119/DaeStudio/releases)

iStoreOS / OpenWrt 用户可以在发行页下载与设备架构匹配的 `.ipk`，通过软件包上传或 iStore 手动安装。发行页也提供 `.run`、Debian / Ubuntu 的 `.deb` 和离线包。

### 路由器离线安装

从同一版 [GitHub Release](https://github.com/skylink9119/DaeStudio/releases/latest) 下载文件，用随附的 `SHA256SUMS` 核对文件名和摘要。

- **iStoreOS / OpenWrt**：选 `daed-next-offline-x86_64.run` 或 `daed-next-offline-arm64.run`。ARM64 包适用于 aarch64_generic、Cortex-A53 和 Cortex-A72 的 64 位固件。上传到 iStore 手动安装，或在 SSH 中执行 `sh /tmp/daed-next-offline-arm64.run`（x86 设备换用 x86_64 文件）。文件包含面板、dae、GeoIP 和 GeoSite。
- **ImmortalWrt 25.12.2 / APK**：在路由器运行 `apk --print-arch`。从发行页下载架构、版本均匹配的 `daestudio-runtime` 和 `luci-app-daed-next` 两个 APK，上传至同一空目录后执行以下命令。项目独立发行的 APK 需在核对 Release 校验和后使用 `--allow-untrusted`。
- **已有面板，只补 LuCI 菜单**：使用 opkg 的固件可选择 `luci-app-daestudio_all.ipk`。完整面板包已含同一个菜单。

```sh
apk --no-network --allow-untrusted add ./daestudio-runtime-*.apk ./luci-app-daed-next-*.apk
/usr/bin/dae --version
```

首次使用请在面板选择实际 LAN 网卡、导入节点并保存应用。若面板提示缺少 BTF，请先检查宿主机的 `/sys/kernel/btf/vmlinux`，安装与当前固件内核匹配的 BTF 包或更换固件。

### Docker 安装

适用于支持 BTF 和 eBPF 的 Linux 宿主机。下载与宿主机匹配的镜像压缩包，amd64 示例见下。ARM64 将命令中的 `amd64` 改为 `arm64`。镜像内置 dae 和分流数据库。

```sh
docker load -i daestudio-docker-amd64.tar.gz
docker run -d --name daestudio --restart unless-stopped \
  --privileged --network host --ulimit memlock=-1:-1 \
  -v /sys/fs/bpf:/sys/fs/bpf -v daestudio-config:/etc/dae \
  daestudio:v2.2.2-amd64
```

容器使用宿主网络并有权修改宿主机的网络规则。请先停止同机其他 dae 实例。面板默认监听宿主机 `127.0.0.1:2023`，可通过 SSH 端口转发访问。升级时重新加载镜像并用原配置卷重建容器。删除容器用 `docker rm -f daestudio`，确认丢弃全部配置后再执行 `docker volume rm daestudio-config`。

### 路由器卸载（三种常用场景）

通过 SSH 以 root 身份运行。彻底卸载会永久删除节点、订阅、登录设置和本地快照，请先导出要保留的配置。

| 卸载需求 | 执行方式 |
| --- | --- |
| 只卸 dae 内核，保留面板和节点配置 | `sh /usr/share/daestudio/uninstall.sh core` |
| 只卸面板，保留 dae 和配置 | `sh /usr/share/daestudio/uninstall.sh panel`。通过包管理器安装的也可用 `opkg remove luci-app-daed-next` 或 `apk del luci-app-daed-next`。 |
| 彻底卸载面板、内核、节点及配置 | `sh /usr/share/daestudio/uninstall.sh purge --yes` |

旧版本缺少本地脚本，或已经单独卸掉面板时，可下载固定版本脚本执行彻底卸载：

```sh
f="$(mktemp)" && curl -fL https://github.com/skylink9119/DaeStudio/releases/download/v2.2.2/uninstall.sh -o "$f" && sh "$f" purge --yes
```


---

## ✨ 相比原版 `daed` 的核心升级亮点

1. **增强型多格式订阅中心（告别第三方 SubConverter）**
   - 原生自动识别并无损转换 **Clash / Mihomo YAML (`proxies:`)**、**Sing-box JSON (`outbounds`)**、**Base64 订阅** 与 **标准节点分享链接**（`vless://`, `hysteria2://`, `trojan://`, `vmess://`, `ss://`, `tuic://`）。
   - 支持自定义拉取 `User-Agent`、正则排除到期/流量提示垃圾节点、流量进度条与到期日展示。
2. **节点一键主动并发测速（告别盲猜可用性）**
   - 支持全节点高并发 TCP 握手 RTT 延迟探测与单节点即时测速。
   - 支持按地区（🇭🇰/🇹🇼/🇯🇵/🇸🇬/🇺🇸/🇰🇷/🇩🇪/🇬🇧 自动归类）、协议类型、订阅来源筛选及按最低延迟排序。
3. **智能策略组（告别几百个节点纯手动拖拽地狱）**
   - 用 **「地区快捷胶囊 + 订阅过滤 + 包含/排除关键词/正则 + 手动勾选补充」** 取代繁琐拖拽，实时展示动态命中的节点列表及当前首选出口。
   - 保留原生 `filter:` DSL 编辑模式，两种模式随时切换。
4. **可视化分流与 DNS 规则编辑**
   - 内置 AI 大模型、国际流媒体、Steam 下载直连和阻断海外 QUIC（UDP 443）等场景预设。可在表格中调整优先级，使用 `!` 否定条件或用 `&&` 组合多个条件。
   - 分流和 DNS 均可切换到「DSL 源码」。切回表格或表单时，面板会解析当前源码。使用表单无法表达的自定义参数时，请保留源码模式。
5. **100% 标准透明的 `config.dae` 生成、导入导出与快照回滚**
   - 无黑盒数据库锁定：所有配置实时编译为带清晰注释的标准 `/etc/dae/config.dae`（自动设置 `0600` 权限），支持从现有 `config.dae` 反向导入与多版本快照回滚。
6. **eBPF 系统体检与运维中心（System Doctor）**
   - 自动检测内核版本、`BTF (/sys/kernel/btf/vmlinux)`、`bpffs (/sys/fs/bpf)`、IPv4 转发与本机网卡，直观给出排错修复指引，配合实时分级日志流。
7. **现代工作台体验**
   - 无需外部 CDN，支持暗黑与亮色主题。按 `⌘S` 或 `Ctrl+S` 保存并应用，按 `Esc` 收起移动端导航。

---

## 🚀 快速启动与本地预览

### 方式一：本地即时预览（无需安装 Go 或 Node，开箱即用）
在 macOS 或 Linux 上使用 Python 3.9 及以上版本即可预览面板，无需安装第三方依赖。

```bash
cd DaeStudio
python3 ./scripts/preview_server.py --host 127.0.0.1 --port 2023
```
在浏览器打开 [本地预览](http://127.0.0.1:2023)。可试用配置编辑和订阅转换，数据默认保存在项目的 `.runtime/` 目录。填写远程订阅地址并解析时会实际请求该地址。

预览服务仅监听本机，模拟运行状态和服务操作。节点测速、网络连通性实测、终端监测和远程规则集更新需使用正式版。实际配置校验与运行效果以 Go 后端和 `dae` 为准。

### 方式二：编译 Go 单二进制生产包（内嵌全部前端静态资源）
项目采用Go 标准库 + `//go:embed` 架构，**零第三方 Go 依赖、无需 Node 构建步骤**：

```bash
# 编译当前平台单二进制
make build

# 一键交叉编译 Linux amd64 / arm64 / OpenWrt mipsle 单二进制
make build-all
```

---

## 切换订阅源和节点

在「节点与订阅」添加并启用订阅，然后在「概览与选路」中选择策略组的「订阅源」。切换订阅源会启用自动选择，点击候选节点则固定到该节点。等待 `dae` 确认后，新连接使用新出口，现有连接可能短暂中断重连。

如果有未保存的表单修改，切换出口时面板会询问是否一并应用。如果有未应用的 `config.dae` 源码修改，请先到「系统与日志 → 配置文件」选择「解析并热重载」或「撤销源码修改」。撤销源码修改会保留表单草稿。

如果候选节点已删除、已停用，或切换会让正在使用的策略组没有出口，面板会显示原因并保留上一次配置。节点订阅缓存在本机，切换已导入订阅源时无需重新下载。需要修改其他分流规则时，可在「策略组管理」和「分流规则」编辑。

删除或停用唯一的订阅来源、手动节点时，策略组仍保留原筛选条件。在「策略组管理」中可移除失效条件或改选来源。明确固定的节点失效后，请重新指定节点或主动切回自动选择。

## DNS 上游与兜底规则

在「系统与日志 → 网络与 DNS」管理上游。表单未指定请求兜底时，面板使用列表中的最后一个上游，没有上游时使用 `asis`。响应兜底默认为 `accept`。删除被引用的上游时，可选择替代上游，确认后会一并迁移相关规则和兜底配置。点击「保存并应用」生效。

在「DNS 请求规则」或「DNS 响应规则」中选择「新增」或「编辑」。匹配表达式只填写条件，例如 `qname(geosite:cn)` 或 `upstream(googledns)`。在下拉框中指定动作或上游。新规则追加到末尾，可以上下移动、停用，或在编辑窗口中删除。请求兜底和响应兜底可以分别设置。IPv6 策略生成的自动规则在「日志与体检」中管理。

「配置文件」中的「备份已保存配置」只备份服务器上已保存的版本。若要留存尚未应用的源码草稿，请先下载 `.dae` 文件。

## 软路由内存优化

v2.2.0 减少了大订阅生成配置、校验策略组和轮询连接时的重复分配。连接统计复用端点索引，后台域名解析最多使用 6 个工作协程。GeoIP 和 GeoSite 在分流模拟时按需读取。

快照逐条加载，正文达到 32 KiB 时尝试在内存中压缩。磁盘上的 `state.json` 仍保留完整 JSON，可供旧版读取。面板初始化与保存接口只返回快照的 ID、名称和时间。普通配置保存会保留服务端快照，创建、恢复和删除请使用专用接口。

## 运行分析与诊断

面板仍由 dae 负责转发。以下诊断借鉴了 [Honk 的运行观测与分流模拟](https://github.com/daeuniverse/honk/blob/a723c14/doc/zh/reference/api.md)，无需安装第二个内核。

- **运行分析** 展示最近 1、5、15 或 60 分钟的上下行速率、内存和连接数。浏览器复用面板已有采样，最多保留 1,500 个点。关闭页面或刷新后清空，空白处表示没有采样。
- **近期连接** 汇总 dae 日志中每台设备最近的 30 条转发记录，可按设备、目标、协议、出口和节点筛选。需要记录连接时，将日志级别设为 `info` 或 `debug`。点击「模拟分流」会带入已知的地址、端口和协议。
- **分流模拟** 按面板生成的分流顺序检查当前表单或分流 DSL，不发送目标流量。结果列出配置行号、命中过程与预计出口。未应用的整份 `config.dae` 源码草稿不参与模拟。缺少必要输入、数据文件或使用暂不支持的表达式时，结果会标为待确认。历史出口与按现有配置推演的结果可能不同。
- **DNS 查询** 在面板所在主机查询指定域名的 A 或 AAAA 记录，支持系统解析器及已保存的 dae 本机 DNS 监听。点击返回的地址旁的「模拟分流」可继续排查。最多 12 条查询保留在当前页面，可随时清空。本地预览不发送 DNS 查询。
- **健康优选** 使用当前页面最近 10 分钟内每节点最多 10 次同类测速。最近一次异常的节点不参与推荐。代理 HTTP 结果优先于入口探测，候补会避开相同入口地址和端口。点击「选用」才固定出口。该功能不会更改 dae 的自动选路算法。
- TCP 入口测速按地址族交错尝试至多 6 个已验证的地址，每个节点最多 2 个并发尝试。有效结果返回后会取消其余尝试。QUIC 仍逐个尝试。

### 出口流量与今日用量

「运行分析」里的下载、上传趋势复用现有速率采样。蓝绿色代表下载，橙色代表上传。选择环形图旁的出口，可查看该出口的上下行字节数和错误次数。点按小时柱可查看该时段的上下行，再次点按取消选择。预览模式使用示例数据。

**今日用量** 按路由器本地时间，读取单个 WAN 接口的累计字节数。显式配置一个 WAN 时使用该接口，自动模式或多 WAN 配置选择可用的低跃点数默认路由，优先 IPv4，其次 IPv6，不汇总所有网卡。关闭浏览器后，面板服务仍每分钟采样。从 v2.2.1 起，面板按小时复用昨天的分钟计数。只有当前小时使用完整的 64 位数组，其余时段按需紧凑保存，空闲小时不分配额外存储。通常每 15 分钟写入面板数据目录中的 `usage-daily.json`，正常退出时再保存一次。计数器重置、更换接口或超过 20 分钟的采样空缺会重新建立基线。斜纹表示已过时段缺少采样。今日或昨日同期数据不完整时，比较栏显示「—」。

**出口流量** 读取 [dae v2.1.3 的原生统计接口](https://github.com/daeuniverse/dae/blob/v2.1.3/docs/en/development/api.md#runtime-summary-and-per-outbound-counters)，默认关闭。启用步骤如下。

1. 先保存已有草稿，在「运行分析 → 出口流量 → 启用统计」选取模式。「仅用户态转发」不会统计内核绕过代理的直连流量。「转发与内核直连」会额外挂载 eBPF 观察器，增加逐包处理开销。
2. 保存设置。面板只在本机配置 `127.0.0.1:19527`，使用随机令牌并关闭 API 的配置写入功能。令牌保存在主配置同目录下的 `daestudio-usage-relay.dae` 或 `daestudio-usage-full.dae`，权限为 `0600`。导出的主配置只包含引用，迁移时需单独备份对应私有文件。
3. 在「概览」停止并重新启动 dae，期间连接会短暂中断。热重载无法更改监听配置。切换模式或关闭统计后同样需要重启。

出口按 dae 进程累计，热重载保留计数，重启后重新开始。失败数来自出口错误计数。代理按有效负载计量，内核直连按可观测链路字节估算，部分首包及非 TCP/UDP 流量可能未计入。出口汇总与 WAN 总量的时间范围和计量方式不同。仅在直连观察器正常挂载时显示整体代理和直连占比。

v2.2.2 开始，相同来源的多个页面共享 2 秒内的成功查询。运行分析有变化时约每 15 秒读取一次，出口不变或读取失败时逐步延长到 30 秒和 60 秒。隐藏标签页、切换页面或两张卡片全部滚出屏幕后暂停自动读取。关闭浏览器不影响 dae 计数。托管的「仅用户态转发」模式确认为直连观察器关闭后，最多 5 分钟复用该状态。计数起点、模式或令牌发生变化会重新检查。健康状态异常不会缓存。

**可选精简内核** 适合只用面板查看出口汇总的设备。[发布页](https://github.com/skylink9119/DaeStudio/releases/tag/v2.2.2) 提供 x86_64 和 ARM64 的独立归档，文件名含 `usage-core`。它是基于 dae v2.1.3 的 DaeStudio 修改版，需单独安装。使用面板托管的统计接口时，停用 API 的逐连接和 DNS 历史、日志与事件缓冲、路由追踪匹配器及内存和速率历史采样，仅提供两项经鉴权的出口统计读取。出口卡片底部显示「精简出口统计」。常规日志、面板的 WAN 采样和分流模拟仍可使用。使用其他原生 API 功能的设备请保留官方内核。标准离线包和容器仍内置官方版本。详见[安装、回退及构建说明](deploy/usage-core/README.md)。

已有独立配置的本机 dae API 时，可为面板进程设置 `DAESTUDIO_DAE_ADDR` 和 `DAESTUDIO_DAE_TOKEN`。地址仅限带端口的数字回环地址。此选项只指定统计读取来源，需自行维护 dae 监听配置。

### 已运行 Honk 的主机（可选）

[Honk](https://github.com/daeuniverse/honk) 是独立的 Linux 代理引擎。只读观测默认关闭。若同机已有提供 Native API v1 的实例，可为面板服务设置 `DAESTUDIO_HONK_ADDR`，例如 `127.0.0.1:9527`。使用静态令牌鉴权时，将对应凭证放在服务端环境变量 `DAESTUDIO_HONK_TOKEN` 中。启用面板登录保护，重启面板并登录后，在「运行分析」点击「读取状态」。

只读观测仅向指定的回环地址请求版本、运行状态、内存、DNS 缓存用量和策略组摘要。不会自行启动 Honk、切换内核、修改配置或开启第二套流量接管。Honk 特有的 XDP、TUN、DNS v2、链式出站和内核 Score 策略不会被写入 dae 配置。

## 📦 Linux / OpenWrt 生产环境部署

1. 确保系统已安装 `dae` 核心（如 `/usr/bin/dae`）及 GeoIP / GeoSite 数据文件。
2. 上传编译好的 `daed-next` 二进制至 `/usr/local/bin/daed-next`（或 `/usr/bin/daed-next`）并赋予执行权限 `chmod +x`。
3. **Systemd 系统（Debian / Ubuntu / Arch）**：
   ```bash
   cp deploy/daed-next.service /etc/systemd/system/
   systemctl daemon-reload
   systemctl enable --now daed-next
   ```
4. **OpenWrt 软路由（procd）**：
   ```bash
   cp deploy/openwrt/daed-next.init /etc/init.d/daed-next
   chmod +x /etc/init.d/daed-next
   /etc/init.d/daed-next enable
   /etc/init.d/daed-next start
   ```

---

## 🧪 运行自动化测试

```bash
make test
# 单独运行 Python 预览服务测试
python3 ./tests/test_suite.py
```

前端单元测试和 Chrome 面板回归测试需单独运行。请使用 Node.js 22 及以上版本，确保本机已安装 Google Chrome，且 Node.js 能加载 `playwright` 包。测试读取本地 `web/` 资源并模拟 API 响应，无需启动预览服务或连接路由器。

```bash
node --test tests/*.test.mjs tests/panel.browser.cjs
```

### 状态保护与登录安全

构建需要 Go 1.24 或更新版本（使用标准库 PBKDF2）。现有 SHA-256 密码在成功登录时自动迁移到随机 16 字节盐、600000 次 PBKDF2-HMAC-SHA256；账号和密码无需重新设置。认证启用时，整个面板每分钟最多处理 5 次登录尝试，超额返回 HTTP 429 和 Retry-After；重启面板会重置计数。

保存时会携带状态版本。如果其他页面或后台更新了配置，旧页面保存时会收到 HTTP 409。面板会保留当前编辑，请先复制备份再刷新页面。测速结果不会改变配置版本。

状态文件损坏或无法读取时，面板停止启动，不再按首次安装覆盖数据，也不关闭独立运行的 dae。请检查服务日志与磁盘权限，先复制保留损坏文件，再从确认完好的备份中恢复 `/etc/dae/daed-next/state.json`（权限 0600），然后重启 `/etc/init.d/daed-next`。不要通过删除状态文件来绕过登录或尝试恢复；缺失文件属于首次初始化路径。

### 安全与发布

本次发布使用 Go 1.27.5 编译；详见 SECURITY.txt。全新生产安装为无演示节点的直连基础配置。未设置密码时请通过路由器 IP 访问面板；不要把未鉴权面板放到反向代理后对外开放。HTTP 本身不加密，跨不可信网络访问请使用 HTTPS 反向代理或 SSH 隧道。

发布附件提供 SHA256SUMS，在线安装器会核对下载的二进制校验和。源码仓库不包含运行配置、订阅凭据、备份和本机构建目录。Python 预览服务器仅限本机使用，不用于生产部署。

---

## 📄 开源协议

本项目基于 [MIT License](LICENSE) 开源协议发布。

### 在线更新面板

点击侧边栏的面板版本，进入「系统与日志 → 运行日志与环境体检」。官方安装包已内置新的 DaeStudio 仓库，打开更新面板即可检测。升级后会自动将旧的博客更新源切换到新仓库。兼容之前保存的更新源和 `DAED_NEXT_REPO`，也支持构建时通过 `DEFAULT_REPO` 指定仓库。

在线升级需要开启登录鉴权，支持以独立 procd 或 systemd 服务运行的面板。面板直接启动 dae 时，请先把内核交给独立服务管理。升级会校验 Release 的 SHA-256 摘要与 `SHA256SUMS`，并将旧面板二进制备份为原路径加 `.daestudio-previous`。

### GeoIP / GeoSite 分流数据库更新与定时同步

在「系统与日志 → 运行日志与环境体检」（或点击「分流规则」右上角的「Geo 数据库」）可查看并更新 `geoip.dat` 与 `geosite.dat`：
- 默认内置 **Loyalsoldier/v2ray-rules-dat 增强版**（含 `.sha256sum` 校验），支持一键切换 `MetaCubeX`、`v2fly` 标准源或自定义 HTTPS 加速镜像。
- 支持设置 **每天固定时间**（如凌晨 `04:00`）、**每周固定星期与时间** 或 **按间隔天数** 自动更新；若上游 SHA-256 与本机一致会自动跳过重复下载与闪存写入。
- 更新在临时目录完成 SHA-256 核对与 `DAE_LOCATION_ASSET` 预检（`dae validate`）后原子替换，保留 `.previous` 备份，并在 `dae` 运行中时自动平滑热重载生效。

### 默认分流与开箱即用自动补齐

安装包内置运行环境自动检测与补齐机制：
- **自动补齐系统守护脚本**：OpenWrt / iStoreOS 安装时自动检测并补齐 `/etc/init.d/dae` 与 `/etc/config/dae`（Systemd 系统自动补齐 `dae.service`）。
- **零内核一键引导**：使用 `.run` / `install.sh` 安装时会自动检测并在缺失时拉取校验官方稳定版 `dae` 内核与 `geoip.dat` / `geosite.dat`；使用 `.ipk` 安装或离线安装后，若尚未安装内核，打开面板概览页即可点击 **「一键自动安装内核与分流库」** 自动就绪，且面板实时动态感知内核状态，无需重启面板服务。
- 全新安装的**默认分流**包含国内直连、海外代理与国际流媒体策略组。国内 DNS 默认使用阿里 `udp://223.5.5.5:53`，海外使用 Cloudflare `tcp://1.1.1.1:53`。没有可用节点时，面板临时使用直连配置，保留完整的 DNS 和分流模板。导入节点或订阅后点击「保存并应用」启用完整模板。
