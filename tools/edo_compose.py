"""在 Compose 创建本机 EDO 网络前，按当前主机路由和 Docker 网络选择子网。"""
from __future__ import annotations

import hashlib
import json
import os
import subprocess
import sys
import tempfile
from ipaddress import IPv4Network, collapse_addresses, ip_network

from compose_networks import docker_networks, host_routes


# 只从 RFC 1918 地址空间选取，不依赖任何一台部署主机的网络布局。
PRIVATE = tuple(map(IPv4Network, ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")))
MARKER = "io.edo.auto-subnet"


def select_subnet(name, blocked):
    """按 /24 区间计算候选数量，避免为每个地址逐一遍历系统路由。"""
    spans = []
    excluded = list(collapse_addresses(blocked))
    for pool in PRIVATE:
        start = int(pool.network_address) >> 8
        end = (int(pool.broadcast_address) >> 8) + 1
        for taken in excluded:
            if not pool.overlaps(taken):
                continue
            limit = int(taken.network_address) >> 8
            if start < limit:
                spans.append((start, limit - start))
            start = max(start, (int(taken.broadcast_address) >> 8) + 1)
        if start < end:
            spans.append((start, end - start))
    if not spans:
        raise RuntimeError("没有与当前路由和容器网络错开的私有子网，已停止启动。")
    # 同一网络可重现，不同并行项目分散选取。并发时由 Docker IPAM 最终校验。
    index = int(hashlib.sha256(name.encode()).hexdigest(), 16) % sum(count for _, count in spans)
    for first, count in spans:
        if index < count:
            return IPv4Network(((first + index) << 8, 24))
        index -= count


def collision(name, subnet, routes):
    affected = [route for route in routes if route.overlaps(subnet)]
    if affected:
        # 按网段报告，避免同时列出该网段下大量单机缓存路由。
        return f"Docker 网络 {name}（{subnet}）与主机路由 {min(affected, key=lambda r: r.prefixlen)} 重叠"
    return ""


def network_plan(project, routes, networks, labels):
    config = project["networks"]
    if not all(key in config for key in ("edo", "edo-builder")):
        raise RuntimeError("未找到 EDO 应用和构建器网络，请核对 Compose 文件。")
    blocked = list(routes) + [subnet for values in networks.values() for subnet in values]
    overrides, pending, report = {}, {}, []
    for key, spec in config.items():
        if key not in ("edo", "edo-builder"):
            continue
        name = spec["name"]
        entries = (spec.get("ipam") or {}).get("config") or []
        configured = [ip_network(item["subnet"]) for item in entries if item.get("subnet")]
        desired = [subnet for subnet in configured if subnet.version == 4]
        if name in networks:
            current, meta = networks[name], labels.get(name, {})
            if not spec.get("external") and (meta.get("com.docker.compose.project") != project["name"]
                                             or meta.get("com.docker.compose.network") != key):
                raise RuntimeError(f"同名网络 {name} 不属于当前项目，已停止启动。")
            if desired and set(desired) != set(current):
                raise RuntimeError(f"网络 {name} 的现有子网与配置不一致，未重建网络。")
            for subnet in current:
                conflict = collision(name, subnet, routes)
                if conflict:
                    raise RuntimeError(conflict + "，已保留原网络并停止启动。")
            if not spec.get("external") and MARKER in meta:
                if list(map(str, current)) != [meta[MARKER]]:
                    raise RuntimeError(f"网络 {name} 的实际子网与创建记录不一致，未重建网络。")
                overrides[key] = managed_config(current[0], bool(desired))
            report.append(f"沿用 {name}（{'、'.join(map(str, current)) or '无 IPv4 子网'}）")
        elif spec.get("external"):
            raise RuntimeError(f"找不到外部网络 {name}，请核对网络配置。")
        elif desired:
            for subnet in desired:
                match = next((other for other in blocked if subnet.overlaps(other)), None)
                if match:
                    raise RuntimeError(f"指定子网 {name}（{subnet}）与已有网段 {match} 重叠。")
                blocked.append(subnet)
                report.append(f"指定 {name}（{subnet}）")
        elif spec.get("driver", "bridge") == "bridge" and not entries and spec.get("enable_ipv4", True):
            pending[key] = name
        else:
            raise RuntimeError(f"网络 {name} 使用自定义配置，请明确指定子网。")
    for key, name in pending.items():
        chosen = select_subnet(name, blocked)
        blocked.append(chosen)
        overrides[key] = managed_config(chosen)
        report.append(f"新建 {name} 选用 {chosen}")
    return overrides, report


def managed_config(subnet, configured=False):
    result = {"labels": {MARKER: str(subnet)}}
    if not configured:
        result["ipam"] = {"config": [{"subnet": str(subnet)}]}
    return result


def split_args(args):
    flags = []
    while args and args[0].startswith("-"):
        option, *value = args[0].split("=", 1)
        if option not in ("-f", "--file", "-p", "--project-name", "--project-directory", "--env-file", "--profile"):
            raise RuntimeError(f"不支持此全局选项 {option}，请核对启动参数。")
        if not value and len(args) < 2:
            raise RuntimeError(f"缺少选项 {option} 的值。")
        flags.extend([option, value[0] if value else args[1]])
        args = args[1 if value else 2:]
    if not args:
        raise RuntimeError("使用 ./edo-compose check 检查网络，或 ./edo-compose up -d --build 启动。")
    if not any(option in ("-f", "--file") for option in flags[::2]):
        flags.extend(["-f", "docker-compose.yml"])
        if os.path.isfile("docker-compose.override.yml"):
            flags.extend(["-f", "docker-compose.override.yml"])
    if any(option in ("-f", "--file") and value == "-" for option, value in zip(flags[::2], flags[1::2])):
        raise RuntimeError("请通过 -f 指定可重复读取的 Compose 文件。")
    return ["docker", "compose", *flags], args


def main(argv):
    compose, action = split_args(argv)
    # 日志、停止和清理操作不依赖路由检查，即使网络冲突也允许查看与恢复。
    if action[0] not in ("check", "up", "run", "create", "watch"):
        return subprocess.call(compose + action)
    labels = {}
    routes = host_routes()
    networks = docker_networks(labels)
    raw = subprocess.check_output(compose + ["config", "--format", "json"], timeout=30)
    project = json.loads(raw)
    own = {spec["name"] for spec in project["networks"].values()}
    for name in sorted(networks.keys() - own):
        for subnet in networks[name]:
            problem = collision(name, subnet, routes)
            if problem:
                print(problem + "，可能影响局域网访问。", file=sys.stderr)
    overrides, lines = network_plan(project, routes, networks, labels)
    for line in lines:
        print(line, file=sys.stderr)
    with tempfile.TemporaryDirectory(prefix="edo-net-") as directory:
        if overrides:
            path = os.path.join(directory, "networks.json")
            with open(path, "w", encoding="utf-8") as stream:
                json.dump({"networks": overrides}, stream)
            compose.extend(["-f", path])
        if action[0] == "check":
            return subprocess.call(compose + ["config", "--quiet"])
        return subprocess.call(compose + action)


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except RuntimeError as exc:
        print(exc, file=sys.stderr)
    except (OSError, subprocess.SubprocessError, KeyError, TypeError, ValueError) as exc:
        print(f"读取本机 Compose 配置失败（{type(exc).__name__}），请检查 Docker、项目文件和子网格式。", file=sys.stderr)
    sys.exit(1)
