#!/bin/sh
set -eu
mode=${1:-panel}
case "$mode" in panel|core) ;; purge) [ "${2:-}" = --yes ] || { echo '彻底删除节点、订阅、配置和快照：uninstall.sh purge --yes'; exit 2; } ;; *) echo '用法: uninstall.sh panel | core | purge --yes'; exit 2;; esac
[ "$(id -u)" = 0 ] || exit 1

stop_service() {
    if [ -x "/etc/init.d/$1" ]; then "/etc/init.d/$1" stop; "/etc/init.d/$1" disable; fi
    if command -v systemctl >/dev/null && systemctl cat "$1.service" >/dev/null 2>&1; then systemctl disable --now "$1.service"; fi
}
remove_pkg() {
    if command -v apk >/dev/null && apk info -e "$1" >/dev/null 2>&1; then apk del "$1"
    elif command -v opkg >/dev/null && opkg list-installed "$1" | grep -q "^$1 - "; then opkg remove "$1"
    elif command -v dpkg-query >/dev/null && [ "$(dpkg-query -W -f='${Status}' "$1" 2>/dev/null || :)" = 'install ok installed' ]; then dpkg -r "$1"; fi
}
if [ "$mode" != core ]; then
    for svc in daed-next daestudio; do stop_service "$svc"; done
    for pkg in luci-i18n-daestudio-zh-cn luci-app-daestudio luci-app-daed-next daed-next; do remove_pkg "$pkg"; done
    rm -f /usr/bin/daed-next /usr/local/bin/daed-next /etc/init.d/daed-next /etc/init.d/daestudio /etc/systemd/system/daed-next.service /usr/libexec/rpcd/luci.daestudio
    rm -rf /www/luci-static/resources/daestudio
    for bindir in /usr/bin /usr/local/bin; do
        rm -f "$bindir/daed-next.daestudio-previous" "$bindir/daed-next.logfix-previous"
    done
    for name in daed-next daestudio; do
        rm -f "/usr/share/luci/menu.d/luci-app-$name.json" "/usr/share/rpcd/acl.d/luci-app-$name.json"
        rm -rf "/www/luci-static/resources/view/$name"
    done
fi
if [ "$mode" != panel ]; then
    mkdir -p /etc/dae
    touch /etc/dae/.skip-core-bootstrap
    restart_panel=""
    if [ "$mode" = core ] && pidof daed-next >/dev/null; then
        if [ -x /etc/init.d/daed-next ]; then /etc/init.d/daed-next stop; restart_panel=openwrt
        elif command -v systemctl >/dev/null; then systemctl stop daed-next; restart_panel=systemd
        else echo '请先停止 daed-next 面板进程'; exit 1; fi
    fi
    stop_service dae
    if pidof dae >/dev/null; then kill -TERM $(pidof dae) || :; fi
    n=0
    while pidof dae >/dev/null && [ "$n" -lt 8 ]; do sleep 1; n=$((n+1)); done
    if pidof dae >/dev/null; then echo 'dae 尚未退出，停止删除'; exit 1; fi
    remove_pkg daestudio-runtime
    remove_pkg dae
    rm -f /usr/bin/dae /usr/local/bin/dae /usr/bin/dae.daestudio-previous /usr/local/bin/dae.daestudio-previous
    [ ! -e /usr/bin/dae ] || exit 1
    case "$restart_panel" in openwrt) /etc/init.d/daed-next start;; systemd) systemctl start daed-next;; esac
fi
if [ "$mode" = purge ]; then
    rm -rf /usr/share/doc/dae /usr/share/doc/daed-next /etc/dae /usr/share/dae /var/log/dae /var/log/daestudio /tmp/daestudio_dl
    rm -f /etc/config/dae /etc/config/daestudio /etc/init.d/dae /etc/systemd/system/dae.service
    rule=/usr/share/nftables.d/chain-post/mangle_prerouting/90-daestudio-bypass.nft
    if [ -f "$rule" ]; then rm -f "$rule"; [ ! -x /etc/init.d/firewall ] || /etc/init.d/firewall reload; fi
fi
if [ "$mode" != core ]; then
    rm -rf /tmp/luci-indexcache* /tmp/luci-modulecache
    [ ! -x /etc/init.d/rpcd ] || /etc/init.d/rpcd restart </dev/null >/dev/null 2>&1 || /etc/init.d/rpcd reload </dev/null >/dev/null 2>&1 || true
    rm -f /usr/share/daestudio/uninstall.sh
    rmdir /usr/share/daestudio 2>/dev/null || :
fi
if [ "$mode" != core ]; then
    for path in /usr/bin/daed-next /usr/local/bin/daed-next /etc/init.d/daed-next; do [ ! -e "$path" ] || exit 1; done
fi
if [ "$mode" = purge ]; then
    for path in /etc/dae /usr/share/dae /usr/bin/dae; do [ ! -e "$path" ] || exit 1; done
fi
if [ -d /run/systemd/system ]; then systemctl daemon-reload; fi
echo "卸载完成 ($mode)"
