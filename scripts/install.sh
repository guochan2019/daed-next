#!/bin/sh
# ==============================================================================
# DaeStudio (daed-next) Universal One-Click Installer
# Supports:
#   - OpenWrt / iStoreOS / ImmortalWrt (procd + LuCI menu + dae init self-healing)
#   - Debian / Ubuntu / Arch / Armbian / CentOS / PVE (systemd)
#   - Architectures: x86_64 (amd64), i386 (386), aarch64 (arm64)
# ==============================================================================

set -e
umask 077
INSTALL_TMP="$(mktemp -d /tmp/daed-next-install.XXXXXX)"
trap 'rm -rf "$INSTALL_TMP"' EXIT
trap 'exit 1' INT TERM

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO="${DAED_NEXT_REPO:-skylink9119/DaeStudio}"

echo "============================================================"
echo "  DaeStudio (daed-next) 安装向导"
echo "============================================================"

if [ "$(id -u)" != "0" ]; then
    echo "[错误] 请使用 root 权限运行此安装脚本 (sudo sh install.sh)"
    exit 1
fi

# 1. Detect CPU architecture
UNAME_M="$(uname -m)"
case "$UNAME_M" in
    x86_64|amd64)
        ARCH="amd64"
        ALT_ARCH="x86_64"
        ;;
    i386|i486|i586|i686|x86)
        ARCH="386"
        ALT_ARCH="x86_32"
        ;;
    aarch64|arm64)
        ARCH="arm64"
        ALT_ARCH="aarch64"
        ;;
    *)
        echo "[错误] 暂不支持的 CPU 架构: $UNAME_M (需 x86_64 / i386 / aarch64)"
        exit 1
        ;;
esac
echo "[1/5] 检测到系统架构: linux/$ARCH ($UNAME_M)"

# 2. Locate or download binary
BIN_SRC=""
if [ -f "$SCRIPT_DIR/daed-next-linux-$ARCH" ]; then
    BIN_SRC="$SCRIPT_DIR/daed-next-linux-$ARCH"
elif [ -n "$ALT_ARCH" ] && [ -f "$SCRIPT_DIR/daed-next-linux-$ALT_ARCH" ]; then
    BIN_SRC="$SCRIPT_DIR/daed-next-linux-$ALT_ARCH"
elif [ -f "$SCRIPT_DIR/daed-next" ]; then
    BIN_SRC="$SCRIPT_DIR/daed-next"
elif [ -n "$REPO" ]; then
    echo "[下载] 正在获取 DaeStudio ($ARCH) 二进制与 SHA-256 校验文件..."
    DL_OK=0
    SUM_URL="https://github.com/$REPO/releases/latest/download/SHA256SUMS"
    EXPECTED=""
    for SUM_PFX in "https://gh-proxy.com/" "https://hk.gh-proxy.com/" "https://ghfast.top/" ""; do
        if command -v curl >/dev/null 2>&1; then
            curl -fsSL --proto '=https' --proto-redir '=https' --connect-timeout 7 --max-time 20 "${SUM_PFX}$SUM_URL" -o "$INSTALL_TMP/SHA256SUMS" || continue
        else
            wget -T 20 -O "$INSTALL_TMP/SHA256SUMS" "${SUM_PFX}$SUM_URL" || continue
        fi
        EXPECTED="$(awk -v name="daed-next-linux-$ARCH" '$2 == name {count++; hash=$1} END {if (count==1) print hash}' "$INSTALL_TMP/SHA256SUMS")"
        if printf '%s\n' "$EXPECTED" | grep -Eq '^[0-9a-f]{64}$'; then
            break
        fi
        EXPECTED=""
    done
    if [ -z "$EXPECTED" ]; then
        echo "[错误] 所有来源均未获取有效的当前架构 SHA-256 校验值"; exit 1
    fi
    for PFX in "https://gh-proxy.com/" "https://hk.gh-proxy.com/" "https://ghfast.top/" ""; do
        # Do not trust the same third-party mirror for both the manifest and binary.
        if [ -n "$PFX" ] && [ "$PFX" = "$SUM_PFX" ]; then continue; fi
        BIN_URL="${PFX}https://github.com/$REPO/releases/latest/download/daed-next-linux-$ARCH"
        rm -f "$INSTALL_TMP/daed-next-bin"
        if command -v curl >/dev/null 2>&1; then
            curl -fsSL --connect-timeout 7 --max-time 120 "$BIN_URL" -o "$INSTALL_TMP/daed-next-bin" 2>/dev/null || continue
        else
            wget -q -T 90 -O "$INSTALL_TMP/daed-next-bin" "$BIN_URL" 2>/dev/null || continue
        fi
        ACTUAL="$(sha256sum "$INSTALL_TMP/daed-next-bin" | awk '{print $1}')"
        if [ -n "$EXPECTED" ] && [ "$EXPECTED" = "$ACTUAL" ]; then
            BIN_SRC="$INSTALL_TMP/daed-next-bin"
            DL_OK=1
            break
        fi
    done
    if [ "$DL_OK" != "1" ]; then
        echo "[错误] 在线下载或 SHA-256 校验失败，未安装"; exit 1
    fi
else
    echo "[错误] 未在安装包同目录找到 daed-next 二进制文件"
    exit 1
fi

# Backup existing config.dae safely if present
mkdir -p /etc/dae/daed-next /usr/share/dae /var/log/dae
chmod 0755 /usr/share/dae /var/log/dae 2>/dev/null || true
if [ -f /etc/dae/config.dae ] && [ ! -f /etc/dae/config.dae.orig_bak ]; then
    cp -p /etc/dae/config.dae /etc/dae/config.dae.orig_bak
    echo "[备份] 已自动备份原有配置至 /etc/dae/config.dae.orig_bak"
fi

chmod 0600 /etc/dae/config.dae.orig_bak 2>/dev/null || true
umask 022

# Optional verified offline runtime. Never overwrite an existing core or database.
if [ -d "$SCRIPT_DIR/runtime" ]; then
    echo "[离线] 校验安装包内置内核与分流数据库..."
    (cd "$SCRIPT_DIR/runtime" && sha256sum -c SHA256SUMS) || exit 1
    if ! command -v dae >/dev/null 2>&1 && [ ! -x /usr/bin/dae ]; then
        chmod 0755 "$SCRIPT_DIR/runtime/dae-linux-$ARCH"
        "$SCRIPT_DIR/runtime/dae-linux-$ARCH" --version || exit 1
        CORE_STAGE="$(mktemp /usr/bin/.dae-install.XXXXXX)"
        if ! cp "$SCRIPT_DIR/runtime/dae-linux-$ARCH" "$CORE_STAGE" || ! chmod 0755 "$CORE_STAGE" || ! mv -f "$CORE_STAGE" /usr/bin/dae; then
            rm -f "$CORE_STAGE"
            exit 1
        fi
    fi
    for GEO_FILE in geoip.dat geosite.dat; do
        if [ ! -s "/usr/share/dae/$GEO_FILE" ]; then
            GEO_STAGE="$(mktemp /usr/share/dae/.geo-install.XXXXXX)"
            if ! cp "$SCRIPT_DIR/runtime/$GEO_FILE" "$GEO_STAGE" || ! chmod 0644 "$GEO_STAGE" || ! mv -f "$GEO_STAGE" "/usr/share/dae/$GEO_FILE"; then
                rm -f "$GEO_STAGE"
                exit 1
            fi
        fi
    done
    echo "[离线] 内核与数据库已就绪，无需联网下载。"
fi

if [ -f "$SCRIPT_DIR/uninstall.sh" ]; then
    mkdir -p /usr/share/daestudio
    cp "$SCRIPT_DIR/uninstall.sh" /usr/share/daestudio/uninstall.sh
    chmod 755 /usr/share/daestudio/uninstall.sh
fi
# 3. Install for OpenWrt/iStoreOS (procd) vs Generic Linux (systemd)
if [ -f /etc/openwrt_release ] || [ -f /etc/rc.common ]; then
    echo "[2/5] 识别为 OpenWrt / iStoreOS 系统，正在安装服务与 LuCI 菜单..."
    /etc/init.d/daed-next stop </dev/null >/dev/null 2>&1 || true
    cp -f "$BIN_SRC" /usr/bin/daed-next
    chmod 0755 /usr/bin/daed-next

    # Auto-heal /etc/init.d/dae & /etc/config/dae so dae core is managed cleanly across reboots
    if [ ! -f /etc/init.d/dae ]; then
        cat << 'DAEINITEOF' > /etc/init.d/dae
#!/bin/sh /etc/rc.common
START=99
STOP=10
USE_PROCD=1

PROG="/usr/bin/dae"

start_service() {
    config_load "dae"
    local enabled config_file log_maxbackups log_maxsize
    config_get_bool enabled "config" "enabled" "1"
    [ "$enabled" -eq "1" ] || return 0
    config_get config_file "config" "config_file" "/etc/dae/config.dae"
    config_get log_maxbackups "config" "log_maxbackups" "1"
    config_get log_maxsize "config" "log_maxsize" "5"

    [ -e /sys/kernel/btf/vmlinux ] || return 1
    [ -x "$PROG" ] || return 1
    [ -f "$config_file" ] || return 1
    mkdir -p /var/log/dae
    chmod 0600 "$config_file" 2>/dev/null || true

    procd_open_instance "dae"
    procd_set_param command "$PROG" run -c "$config_file" --logfile /var/log/dae/dae.log --logfile-maxbackups "$log_maxbackups" --logfile-maxsize "$log_maxsize"
    procd_set_param limits memlock="unlimited" nofile="1048576 1048576"
    procd_set_param respawn
    procd_close_instance
}

reload_service() {
    local pid=""
    if command -v pgrep >/dev/null 2>&1; then
        pid="$(pgrep -f "^$PROG run" | head -n1)"
    fi
    if [ -z "$pid" ] && command -v pidof >/dev/null 2>&1; then
        pid="$(pidof dae | awk '{print $1}')"
    fi
    if [ -n "$pid" ]; then
        "$PROG" reload "$pid"
    else
        restart
    fi
}
DAEINITEOF
        chmod 0755 /etc/init.d/dae
        echo "[补齐] 已自动创建 /etc/init.d/dae 系统守护脚本"
    fi

    if [ ! -e /etc/config/dae ] && [ ! -L /etc/config/dae ]; then
        cat << 'DAECFG' > /etc/config/dae
config dae 'config'
	option enabled '1'
	option config_file '/etc/dae/config.dae'
	option log_maxbackups '1'
	option log_maxsize '5'
DAECFG
        chmod 0600 /etc/config/dae
    fi

    /usr/bin/daed-next -install-openwrt-files
    rm -f /tmp/luci-indexcache*
    rm -rf /tmp/luci-modulecache/*
    /etc/init.d/rpcd restart </dev/null >/dev/null 2>&1 || /etc/init.d/rpcd reload </dev/null >/dev/null 2>&1 || true

    echo "[3/5] 正在检测 dae 内核与 GeoIP / GeoSite 分流数据库..."
    if [ -x /usr/bin/dae ] && [ -f /usr/share/dae/geoip.dat ] && [ -f /usr/share/dae/geosite.dat ]; then
        echo "[自检] 已检测到 /usr/bin/dae 内核与分流数据库"
    elif [ "${DAED_SYNC_BOOTSTRAP:-0}" = "1" ] && [ "${DAED_SKIP_BOOTSTRAP:-0}" != "1" ]; then
        /usr/bin/daed-next -bootstrap-env -dae-bin /usr/bin/dae -config /etc/dae/config.dae || \
            echo "[提示] 在线自动下载内核或分流库未完成，面板启动后将继续在后台自动补齐。"
    else
        echo "[自检] 未检测到本地 dae 内核或分流库，面板启动后将在后台自动选择最快源下载补齐"
    fi
    if [ -x /usr/bin/dae ]; then
        /etc/init.d/dae enable </dev/null >/dev/null 2>&1 || true
    fi

    echo "[4/5] 正在启用开机自启并启动 DaeStudio 服务..."
    /etc/init.d/daed-next enable </dev/null >/dev/null 2>&1 || true
    /etc/init.d/daed-next restart </dev/null >/dev/null 2>&1
else
    echo "[2/5] 识别为通用 Linux (systemd) 系统，正在注册服务..."
    systemctl stop daed-next >/dev/null 2>&1 || true
    cp -f "$BIN_SRC" /usr/local/bin/daed-next
    chmod 0755 /usr/local/bin/daed-next

    DAE_PATH="$(command -v dae || echo /usr/bin/dae)"
    mkdir -p /var/log/dae
    if [ ! -f /etc/systemd/system/dae.service ] && [ ! -f /lib/systemd/system/dae.service ] && [ ! -f /usr/lib/systemd/system/dae.service ]; then
        cat << DAESVCEOF > /etc/systemd/system/dae.service
[Unit]
Description=dae Transparent Proxy Kernel
After=network-online.target
Wants=network-online.target

[Service]
Type=notify
ExecStartPre=/bin/sh -c 'test -e /sys/kernel/btf/vmlinux'
ExecStart=$DAE_PATH run --disable-timestamp --logfile /var/log/dae/dae.log --logfile-maxsize 30 --logfile-maxbackups 3 -c /etc/dae/config.dae
ExecReload=$DAE_PATH reload \$MAINPID
Restart=on-failure
RestartSec=3s
LimitNPROC=512
LimitNOFILE=1048576
LimitMEMLOCK=infinity

[Install]
WantedBy=multi-user.target
DAESVCEOF
    fi

    cat << SVCEOF > /etc/systemd/system/daed-next.service
[Unit]
Description=DaeStudio (daed-next) Control Plane for dae
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=root
ExecStart=/usr/local/bin/daed-next -listen :2023 -data /etc/dae/daed-next -config /etc/dae/config.dae -dae-bin $DAE_PATH
Restart=on-failure
RestartSec=3s
LimitMEMLOCK=infinity
LimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
SVCEOF

    echo "[3/5] 正在检测 dae 内核与 GeoIP / GeoSite 分流数据库..."
    if [ -x "$DAE_PATH" ] && [ -f /usr/share/dae/geoip.dat ] && [ -f /usr/share/dae/geosite.dat ]; then
        echo "[自检] 已检测到 $DAE_PATH 内核与分流数据库"
    elif [ "${DAED_SYNC_BOOTSTRAP:-0}" = "1" ] && [ "${DAED_SKIP_BOOTSTRAP:-0}" != "1" ]; then
        /usr/local/bin/daed-next -bootstrap-env -dae-bin "$DAE_PATH" -config /etc/dae/config.dae || \
            echo "[提示] 在线自动下载内核或分流库未完成，面板启动后将继续在后台自动补齐。"
    else
        echo "[自检] 未检测到本地 $DAE_PATH 内核或分流库，面板启动后将在后台自动选择最快源下载补齐"
    fi

    echo "[4/5] 正在重载 systemd 并启动 DaeStudio..."
    systemctl daemon-reload
    if [ -x "$DAE_PATH" ]; then
        systemctl enable dae >/dev/null 2>&1 || true
    fi
    systemctl enable --now daed-next
fi

# 5. Detect LAN IP for convenience
LAN_IP="$(ip -4 addr show br-lan 2>/dev/null | awk '/inet / {split($2,a,"/"); print a[1]; exit}')"
if [ -z "$LAN_IP" ]; then
    LAN_IP="$(hostname -I 2>/dev/null | awk '{print $1}')"
fi
[ -z "$LAN_IP" ] && LAN_IP="<设备IP>"

echo "[5/5] 安装完成！"
echo "============================================================"
echo "  访问地址 : http://${LAN_IP}:2023"
echo "  LuCI入口 : 软路由后台 -> 服务 -> DaeStudio 面板"
echo "============================================================"
