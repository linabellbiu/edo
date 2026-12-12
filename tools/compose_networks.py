"""仅在选取 Compose 子网时读取本机 IPv4 路由和 Docker 网络。"""

from __future__ import annotations

import ipaddress
import json
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path
from typing import Optional


# 有些 VPN 用两个半区或从 1.0.0.0 起的连续网段接管默认流量。
_SPLIT_DEFAULTS = (
    {ipaddress.IPv4Network("0.0.0.0/1"), ipaddress.IPv4Network("128.0.0.0/1")},
    {ipaddress.IPv4Network((1 << (32 - prefix), prefix)) for prefix in range(1, 9)},
)
_LABELS = ("com.docker.compose.project", "com.docker.compose.network", "io.edo.auto-subnet")
_DOCKER_BRIDGE = re.compile(r"docker0|br-[0-9a-f]{12}")


def _read(command: list[str], action: str) -> str:
    try:
        return subprocess.run(
            command, check=True, capture_output=True, text=True, timeout=15
        ).stdout
    except subprocess.TimeoutExpired:
        raise RuntimeError(f"{action}超时，请检查本机服务后重试。") from None
    except (OSError, subprocess.CalledProcessError, UnicodeError):
        # 不把命令参数或外部程序原始输出带入错误提示。
        raise RuntimeError(f"{action}失败，请检查命令是否可用以及当前用户的访问权限。") from None


def _without_defaults(rows: list[tuple[str, ipaddress.IPv4Network]]) -> list[ipaddress.IPv4Network]:
    # 仅消除同一接口上完整的一组。更具体的内网路由和其他接口的路由仍须避开。
    interfaces = {}
    for interface, network in rows:
        if network.prefixlen:
            interfaces.setdefault(interface, set()).add(network)
    for interface, networks in interfaces.items():
        if interface:
            matched = [group for group in _SPLIT_DEFAULTS if group <= networks]
            networks.difference_update(*matched)
    return sorted(set().union(*interfaces.values()))


def _mac_routes(text: str) -> list[ipaddress.IPv4Network]:
    routes = []
    for line in text.splitlines():
        fields = line.split()
        if not fields or fields[0] in ("Routing", "Internet:", "Destination", "default"):
            continue
        if len(fields) < 4:
            raise ValueError("路由记录不完整")
        # BSD netstat 会把 10.0.0.0/8 和 172.16.0.0/12 缩写为 10 和 172.16/12。
        address, slash, prefix = fields[0].partition("/")
        octets = address.count(".") + 1
        address += ".0" * (4 - octets)
        mask = int(prefix) if slash else octets * 8
        routes.append((fields[3], ipaddress.IPv4Network((address, mask), strict=False)))
    return _without_defaults(routes)


def _linux_routes(rows: list[tuple[str, ipaddress.IPv4Network, str]]) -> list[ipaddress.IPv4Network]:
    # 自有网桥由 Docker IPAM 计入。普通网桥、经网关转发和显式静态路由仍需保留。
    bridges = {}
    for dev, network, kind in rows:
        if kind == "unicast" and network.prefixlen and _DOCKER_BRIDGE.fullmatch(dev):
            bridges.setdefault(dev, set()).add(network)
    routes = []
    for dev, network, kind in rows:
        if dev in bridges and kind in ("unicast", "local", "broadcast"):
            if any(network.subnet_of(subnet) for subnet in bridges[dev]):
                continue
        routes.append((dev, network))
    return _without_defaults(routes)


def _ip_routes(text: str) -> list[ipaddress.IPv4Network]:
    rows = json.loads(text)
    if not isinstance(rows, list):
        raise ValueError("路由表格式异常")
    routes = []
    for row in rows:
        if not isinstance(row, dict) or not isinstance(row.get("dst"), str):
            raise ValueError("缺少路由目标")
        interface = row.get("dev", "")
        if not isinstance(interface, str):
            raise ValueError("路由接口异常")
        if row["dst"] != "default":
            kind = row.get("type", "unicast")
            if row.get("protocol", "kernel") != "kernel" or any(k in row for k in ("gateway", "via", "nexthops")):
                kind = "other"
            routes.append((interface, ipaddress.IPv4Network(row["dst"], strict=False), kind))
    return _linux_routes(routes)


def _proc_routes(text: str) -> list[ipaddress.IPv4Network]:
    def ipv4(value: str) -> str:
        # /proc/net/route 使用本机字节序输出十六进制地址和掩码。
        if len(value) != 8:
            raise ValueError("路由地址长度异常")
        return str(ipaddress.IPv4Address(int.from_bytes(bytes.fromhex(value), sys.byteorder)))

    routes = []
    for line in text.splitlines():
        fields = line.split()
        if not fields or fields[0] == "Iface":
            continue
        if len(fields) < 8:
            raise ValueError("路由记录不完整")
        network = ipaddress.IPv4Network((ipv4(fields[1]), ipv4(fields[7])), strict=False)
        kind = "unicast" if ipv4(fields[2]) == "0.0.0.0" and not int(fields[3], 16) & 2 else "other"
        routes.append((fields[0], network, kind))
    return _linux_routes(routes)


def host_routes() -> list[ipaddress.IPv4Network]:
    """读取本机路由。默认路由不表示整个 IPv4 空间均被占用。"""
    try:
        if sys.platform == "darwin":
            routes = _mac_routes(_read(["netstat", "-rn", "-f", "inet"], "读取本机路由"))
        elif sys.platform == "linux":
            if shutil.which("ip"):
                command = ["ip", "-j", "-4", "route", "show", "table", "all"]
                routes = _ip_routes(_read(command, "读取本机路由"))
            else:
                routes = _proc_routes(Path("/proc/net/route").read_text(encoding="utf-8"))
        else:
            raise RuntimeError("自动选择子网仅支持 macOS 和 Linux。")
    except (OSError, ValueError):
        raise RuntimeError("无法完整读取本机 IPv4 路由，请检查路由表和访问权限。") from None
    if not routes:
        raise RuntimeError("未找到本机非默认 IPv4 路由，无法安全选择子网。")
    return routes


def _docker_endpoint() -> str:
    # Docker 优先使用显式指定的上下文，其次为 DOCKER_HOST 和当前上下文。
    endpoint = os.environ.get("DOCKER_HOST")
    if not endpoint or os.environ.get("DOCKER_CONTEXT"):
        endpoint = _read(
            ["docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}"],
            "读取 Docker 上下文",
        ).strip()
    if not endpoint.startswith("unix:///") or not endpoint[8:] or "\n" in endpoint:
        raise RuntimeError("自动选择子网仅支持本机 Docker Unix 套接字，请先切换到本机 Docker 上下文。")
    return endpoint


def _docker_subnets(text: str) -> tuple[dict[str, list[ipaddress.IPv4Network]], dict[str, dict[str, str]]]:
    networks = {}
    labels = {}
    for line in text.splitlines():
        row = json.loads(line)
        if not isinstance(row, list) or len(row) < 2 or not isinstance(row[0], str) or not row[0]:
            raise ValueError("缺少 Docker 网络名称")
        if row[0] in networks:
            raise ValueError("Docker 网络名称不唯一")
        values = row[1]
        if (not isinstance(values, list) or len(values) not in (0, len(_LABELS))
                or any(value is not None and not isinstance(value, str) for value in values)):
            raise ValueError("Docker 网络标签格式异常")
        labels[row[0]] = {key: value for key, value in zip(_LABELS, values) if value}
        subnets = []
        for cidr in row[2:]:
            if not isinstance(cidr, str) or "/" not in cidr:
                raise ValueError("Docker 网络地址异常")
            network = ipaddress.ip_network(cidr, strict=False)
            if network.version == 4:
                subnets.append(network)
        networks[row[0]] = subnets
    return networks, labels


def docker_networks(labels: Optional[dict[str, dict[str, str]]] = None) -> dict[str, list[ipaddress.IPv4Network]]:
    """固定本机连接，批量读取网络和 IPAM 子网，按需回填三个网络归属标签。"""
    docker = ["docker", "--host", _docker_endpoint(), "network"]
    ids = _read(docker + ["ls", "--quiet", "--no-trunc"], "读取 Docker 网络列表").split()
    if not ids:
        raise RuntimeError("未找到 Docker 网络，无法安全选择子网。")
    fields = ""
    if labels is not None:
        fields = ",".join('{{json (index . "' + key + '")}}' for key in _LABELS)
        fields = "{{with .Labels}}" + fields + "{{end}}"
    template = "[{{json .Name}},[" + fields + "]{{range .IPAM.Config}},{{json .Subnet}}{{end}}]"
    text = _read(docker + ["inspect", "--format", template, *ids], "读取 Docker 子网")
    try:
        networks, ownership = _docker_subnets(text)
    except ValueError:
        raise RuntimeError("无法解析 Docker 网络名称或子网，请检查网络配置。") from None
    if len(networks) != len(ids):
        raise RuntimeError("Docker 网络列表不完整，请重新选择子网。")
    if labels is not None:
        labels.update(ownership)
    return networks
