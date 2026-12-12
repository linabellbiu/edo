import json
import subprocess
import unittest
from ipaddress import IPv4Network
from unittest.mock import patch

if __package__:
    from . import compose_networks as n
else:
    import compose_networks as n


class HostRoutesTest(unittest.TestCase):
    def test_bsd_abbreviated_networks_and_hosts(self):
        routes = n._mac_routes("""
Routing tables
Internet:
Destination     Gateway        Flags   Netif Expire
default         192.168.3.1    UGScg   en0
10              link#16        UCS     utun1
172.16/12       link#16        UCS     utun1
192.168.3       link#4         UCS     en0
192.168.3.40    link#4         UHLWI   en0   60
""")
        self.assertEqual(list(map(str, routes)), [
            "10.0.0.0/8", "172.16.0.0/12", "192.168.3.0/24", "192.168.3.40/32",
        ])

    def test_vpn_only_removes_complete_default_on_one_interface(self):
        for group in (["0/1", "128/1"], ["1/8", "2/7", "4/6", "8/5", "16/4", "32/3", "64/2", "128/1"]):
            with self.subTest(group=group):
                entries = [f"{dest} link#7 UCS utun7" for dest in group]
                specific = ["10/8 link#7 UCS utun7", "10.20.30 link#7 UCS utun7"]
                routes = n._mac_routes("\n".join(entries + specific))
                self.assertEqual(list(map(str, routes)), ["10.0.0.0/8", "10.20.30.0/24"])
                entries[-1] = "128/1 link#5 UCS utun5"
                self.assertEqual(len(n._mac_routes("\n".join(entries))), len(group))

    def test_linux_preserves_lan_vpn_and_routes_via_bridge(self):
        bridge = "br-123456abcdef"
        rows = [
            {"dst": "default", "dev": "eth0"},
            {"dst": "0.0.0.0/0", "dev": "eth0"},
            {"dst": "0.0.0.0/1", "dev": "tun0"},
            {"dst": "128.0.0.0/1", "dev": "tun0"},
            {"dst": "10.0.0.0/8", "dev": "tun0", "table": 100},
            {"dst": "172.17.0.0/16", "dev": "docker0", "protocol": "kernel"},
            {"dst": "172.17.0.1", "dev": "docker0", "type": "local"},
            {"dst": "172.18.0.0/16", "dev": bridge, "scope": "link"},
            {"dst": "172.18.255.255", "dev": bridge, "type": "broadcast"},
            {"dst": "172.19.0.1", "dev": bridge, "type": "local"},
            {"dst": "172.20.0.0/16", "dev": bridge, "protocol": "static"},
            {"dst": "172.21.0.0/16", "dev": bridge, "gateway": "172.18.0.2"},
            {"dst": "172.22.0.0/16", "dev": "br-office"},
            {"dst": "192.168.3.0/24", "dev": "eth0"},
        ]
        self.assertEqual(list(map(str, n._ip_routes(json.dumps(rows)))), [
            "10.0.0.0/8", "172.19.0.1/32", "172.20.0.0/16", "172.21.0.0/16",
            "172.22.0.0/16", "192.168.3.0/24",
        ])

    @patch.object(n.sys, "platform", "linux")
    @patch.object(n.sys, "byteorder", "little")
    @patch.object(n.shutil, "which", return_value=None)
    def test_proc_fallback_only_when_ip_missing(self, which):
        text = """Iface Destination Gateway Flags RefCnt Use Metric Mask
eth0 00000000 0103A8C0 0003 0 0 0 00000000
eth0 0003A8C0 00000000 0001 0 0 0 00FFFFFF
docker0 000011AC 00000000 0001 0 0 0 0000FFFF
docker0 000012AC 010011AC 0003 0 0 0 0000FFFF"""
        with patch.object(n.Path, "read_text", return_value=text) as proc:
            self.assertEqual(list(map(str, n.host_routes())), ["172.18.0.0/16", "192.168.3.0/24"])
            which.return_value = "/usr/bin/ip"
            with patch.object(n.subprocess, "run", side_effect=PermissionError):
                with self.assertRaisesRegex(RuntimeError, "访问权限"):
                    n.host_routes()
            proc.assert_called_once()

    @patch.object(n.sys, "platform", "linux")
    @patch.object(n.shutil, "which", return_value="/usr/bin/ip")
    def test_linux_empty_or_malformed_table_fails_closed(self, _):
        for text in ("", "[]", '[{"dst":"default"}]', '[{"dst":"10.0.0.0/8"},{}]'):
            with patch.object(n, "_read", return_value=text) as read:
                with self.assertRaises(RuntimeError):
                    n.host_routes()
                self.assertEqual(read.call_args.args[0], ["ip", "-j", "-4", "route", "show", "table", "all"])


class DockerNetworksTest(unittest.TestCase):
    def test_parse_multiple_subnets_and_only_ipv4(self):
        networks, labels = n._docker_subnets(
            '["qa",["qa","edo","true"],"10.0.0.0/24","fd00::/64","10.0.2.0/24"]\n'
            '["host",[]]\n["other",["other","default",null]]'
        )
        self.assertEqual(networks, {
            "qa": [IPv4Network("10.0.0.0/24"), IPv4Network("10.0.2.0/24")],
            "host": [], "other": [],
        })
        self.assertEqual(labels["qa"], {
            "com.docker.compose.project": "qa",
            "com.docker.compose.network": "edo",
            "io.edo.auto-subnet": "true",
        })
        self.assertNotIn("io.edo.auto-subnet", labels["other"])
        self.assertEqual(labels["host"], {})

    @patch.dict(n.os.environ, {"DOCKER_HOST": "", "DOCKER_CONTEXT": ""})
    def test_pinned_local_endpoint_and_single_inspect(self):
        socket = "unix:///home/user/.docker/run/docker.sock"
        for labels in (None, {}):
            with patch.object(n, "_read", side_effect=[socket, "a\nb\n", '["a",[]]\n["b",[]]']) as read:
                self.assertEqual(n.docker_networks(labels), {"a": [], "b": []})
                self.assertEqual(read.call_count, 3)
                for call in read.call_args_list[1:]:
                    self.assertEqual(call.args[0][:4], ["docker", "--host", socket, "network"])
                inspect = read.call_args.args[0]
                self.assertEqual(inspect[4:6], ["inspect", "--format"])
                self.assertEqual(inspect[-2:], ["a", "b"])
                self.assertEqual(".Labels" in inspect[6], labels is not None)
                if labels is not None:
                    self.assertEqual(labels, {"a": {}, "b": {}})

    def test_remote_context_and_host_rejected_before_listing(self):
        with patch.dict(n.os.environ, {"DOCKER_HOST": "tcp://remote:1234", "DOCKER_CONTEXT": ""}):
            with patch.object(n, "_read") as read, self.assertRaisesRegex(RuntimeError, "本机 Docker"):
                n.docker_networks()
            read.assert_not_called()
        with patch.dict(n.os.environ, {"DOCKER_CONTEXT": "remote", "DOCKER_HOST": "unix:///local.sock"}):
            with patch.object(n, "_read", return_value="ssh://remote") as read:
                with self.assertRaisesRegex(RuntimeError, "本机 Docker"):
                    n.docker_networks()
                read.assert_called_once()

    @patch.dict(n.os.environ, {"DOCKER_HOST": "unix:///local.sock", "DOCKER_CONTEXT": ""})
    def test_no_partial_results_on_failure(self):
        for outputs in ([""], ["a b", '["a",[]]'], ["a", '["a",[],"bad"]'], ["a", "not json"]):
            labels = {}
            with patch.object(n, "_read", side_effect=outputs), self.assertRaises(RuntimeError):
                n.docker_networks(labels)
            self.assertEqual(labels, {})
        with patch.object(n.subprocess, "run", side_effect=subprocess.TimeoutExpired("docker", 15)):
            with self.assertRaisesRegex(RuntimeError, "超时"):
                n.docker_networks()


if __name__ == "__main__":
    unittest.main()
