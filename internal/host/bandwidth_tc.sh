#!/bin/sh
# 固定入口。参数依次为操作、网卡、策略标识、限速值和额外放行的目标网段。
set -eu
exec </dev/null
umask 077
action=$1 dev=$2 owner=$3 rate=$4
shift 4
[ "$(uname -s)" = Linux ] || exit 43
if [ -z "$dev" ] || [ "$action" = detect ]; then
    routes=$(ip -4 route show default) || routes=
fi
if [ -z "$dev" ]; then
    dev=$(printf '%s\n' "$routes" | awk '$1=="default"{for(i=2;i<NF;i++)if($i=="dev"){print $(i+1);exit}}')
fi
case "$dev" in ''|lo|[!a-zA-Z0-9]*|*[!a-zA-Z0-9_.-]*) exit 43;; esac
[ "${#dev}" -le 15 ] && [ -d "/sys/class/net/$dev" ] || exit 43
# 只读取所选网卡的地址。优先用对应默认路由的源地址，未指定时读取首个全局 IPv4。
if [ "$action" = detect ]; then
    [ -z "$owner" ] && [ "$rate" = 0 ] && [ "$#" = 0 ] || exit 43
    address=$(printf '%s\n' "$routes" | awk -v dev="$dev" '
        $1=="default" {
            device=""; src=""
            for(i=2;i<NF;i++) {
                if($i=="dev") device=$(i+1)
                if($i=="src") src=$(i+1)
            }
            if(device==dev) {print src; exit}
        }')
    if [ -z "$address" ]; then
        addresses=$(ip -4 -o addr show dev "$dev" scope global) || exit 43
        address=$(printf '%s\n' "$addresses" | awk '$3=="inet" {split($4,ip,"/"); print ip[1]; exit}')
    fi
    printf '%s\t%s\n' "$dev" "$address"
    exit 0
fi
# 同一内核上的隔离容器可能共享启动标识，必须和网络命名空间一起判定。
report() {
    boot=$(cat /proc/sys/kernel/random/boot_id 2>/dev/null) || boot=
    ns=$(stat -Lc %i /proc/self/ns/net 2>/dev/null) || ns=
    if [ -n "$boot" ] && [ -n "$ns" ]; then
        printf '%s\t%s\t%s:%s\n' "$dev" "$1" "$boot" "$ns"
    else
        printf '%s\t%s\n' "$dev" "$1"
    fi
}
if [ "$action" = sample ]; then
    bytes=$(cat "/sys/class/net/$dev/statistics/tx_bytes") || exit 43
    report "$bytes"
    exit 0
fi

# SSH 连接沿用原来的临时路径。宿主执行器只写私有状态目录，容器重建后仍可撤销。
base=/run
if [ "${EDO_BANDWIDTH_LOCAL:-}" = 1 ]; then base=/run/edo-bandwidth/state; fi
[ "$(id -u)" = 0 ] && [ -w "$base" ] && command -v flock >/dev/null && command -v tc >/dev/null || exit 43
index=$(cat "/sys/class/net/$dev/ifindex") || exit 43
marker="$base/edo-bandwidth-$dev.owner"
if [ "$action" != probe ]; then
    exec 9>"$base/edo-bandwidth-$dev.lock"
    flock -n 9 || exit 44
fi
# 只接受内核默认根队列和有同一策略、网卡索引双重证明的 EDO 队列。
# mq 的自定义子队列同样不能覆盖。独立的 clsact/ingress 不参与根队列整形。
queues=$(tc qdisc show dev "$dev") || exit 43
root=$(printf '%s\n' "$queues" | awk '
    $1!="qdisc" || $2=="clsact" || $2=="ingress" {next}
    $4=="root" {if (root) exit 42; root=$2 " " $3; next}
    $3!="0:" {exit 42}
    END {print root}
') || exit 42
state=
if [ -e "$marker" ]; then
    read -r saved_id saved_index state < "$marker" || exit 42
    [ "$saved_id" = "$owner" ] || exit 42
fi
case "$root" in
    "htb ed0:")
        [ "$state" = ready ] || [ "$state" = pending ] || exit 42
        [ "$saved_index" = "$index" ] || exit 42;;
    # 内核重启后队列和原索引可能已消失，只允许同一策略从默认队列恢复。
    *" 0:") state=;;
    *) exit 42;;
esac
# 根句柄相同仍有可能是被其他工具接管的队列。比较安装时的实际分类器和类，
# 一旦被外部修改就拒绝变更或删除。限速值由调度器调整，不参与身份判断。
signature() {
    classes=$(tc class show dev "$dev") || return 1
    printf '%s %s ready\n' "$owner" "$index"
    printf '%s\n' "$classes" | awk '$1=="class"{print $1,$2,$3,$4}'
    tc filter show dev "$dev" parent ed0:
}
if [ "$state" = ready ]; then
    expected=$(cat "$marker") || exit 42
    current=$(signature) || exit 43
    [ "$expected" = "$current" ] || exit 42
fi
if [ "$action" = probe ]; then
    report 0
    exit 0
fi

drop_owned() {
    tc qdisc del dev "$dev" root handle ed0: htb || return 1
    rm -f "$marker"
}
if [ "$action" = remove ]; then
    if [ -n "$state" ]; then drop_owned; else rm -f "$marker"; fi
    printf '%s\t0\n' "$dev"
    exit 0
fi
[ "$action" = apply ] || exit 43
set_rate() {
    tc class "$1" dev "$dev" parent ed0: classid ed0:1 htb rate "${rate}kbit" ceil "${rate}kbit" quantum 1514
}
if [ "$state" = ready ]; then
    # 调整已有叶子类，不打断现有连接，不清空队列。
    set_rate change || exit 43
else
    # 上次意外中断只可能遗留本策略的半成品。
    if [ "$state" = pending ]; then drop_owned; fi
    tc qdisc add dev "$dev" root handle ed0: htb default 0 || exit 43
    trap 'drop_owned || exit 43' EXIT
    printf '%s %s pending\n' "$owner" "$index" > "$marker"
    set_rate add || exit 43
    # HTB 的 MAJOR:0 直通，先放行本地和内网目标，再将剩余双栈 IP 流量汇入同一个类。
    pref=10
    # bandwidthBypassCIDRs 读取此清单，按同一顺序展示内置放行规则。
    default_bypass='0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16
        172.16.0.0/12 192.168.0.0/16 224.0.0.0/4 255.255.255.255/32
        ::/128 ::1/128 fc00::/7 fe80::/10 ff00::/8'
    for cidr in $default_bypass "$@"; do
        case "$cidr" in *:*) proto=ipv6 field=ip6;; *) proto=ip field=ip;; esac
        tc filter add dev "$dev" parent ed0: protocol "$proto" pref "$pref" u32 match "$field" dst "$cidr" flowid ed0:0 || exit 43
        pref=$((pref+1))
    done
    for proto in ip ipv6; do
        tc filter add dev "$dev" parent ed0: protocol "$proto" pref "$pref" u32 match u32 0 0 flowid ed0:1 || exit 43
        pref=$((pref+1))
    done
    signature > "$marker.new" || exit 43
    mv -f "$marker.new" "$marker"
    trap - EXIT
fi
printf '%s\t0\n' "$dev"
