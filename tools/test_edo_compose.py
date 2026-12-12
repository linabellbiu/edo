import unittest
from ipaddress import IPv4Network as Net
from unittest.mock import patch

from edo_compose import MARKER, PRIVATE, main, network_plan, select_subnet, split_args


class PlanTest(unittest.TestCase):
    def setUp(self):
        self.specs = {k: {"name": "qa_" + k} for k in ("edo", "edo-builder")}
        self.project = {"name": "qa", "networks": self.specs}
        self.labels = {"qa_edo": {"com.docker.compose.project": "qa",
                                 "com.docker.compose.network": "edo"}}

    def test_parallel_and_changed_routes(self):
        routes = [Net("10.0.0.0/8"), Net("172.16.0.0/12"), Net("192.168.64.0/18")]
        networks = {"busy": [Net("192.168.128.0/17")]}
        result, _ = network_plan(self.project, routes, networks, {})
        chosen = [Net(data["labels"][MARKER]) for data in result.values()]
        self.assertEqual(2, len(set(chosen)))
        for net in chosen:
            self.assertTrue(net.subnet_of(Net("192.168.0.0/18")))
        # 跨局域网或 VPN 后，新的单机路由也应足以排除上次候选的整个子网。
        routes.append(Net((int(chosen[0].network_address) + 2, 32)))
        revised, _ = network_plan(self.project, routes, networks, {})
        self.assertNotIn(str(chosen[0]), [item["labels"][MARKER] for item in revised.values()])

    def test_exhaustion(self):
        with self.assertRaises(RuntimeError):
            select_subnet("any", PRIVATE)

    def test_existing_network_overlaps_lan(self):
        with self.assertRaisesRegex(RuntimeError, r"qa_edo.*192.168.0.0/20.*192.168.3.0/24"):
            network_plan(self.project, [Net("192.168.3.0/24")],
                         {"qa_edo": [Net("192.168.0.0/20")]}, self.labels)

    def test_existing_and_legacy_networks(self):
        net = Net("172.24.0.0/24")
        current = {"qa_edo": [net]}
        result, _ = network_plan(self.project, [], current, self.labels)
        self.assertNotIn("edo", result)
        self.labels["qa_edo"][MARKER] = str(net)
        reused, _ = network_plan(self.project, [], current, self.labels)
        self.assertEqual(str(net), reused["edo"]["ipam"]["config"][0]["subnet"])
        with self.assertRaisesRegex(RuntimeError, "创建记录"):
            network_plan(self.project, [], {"qa_edo": [Net("10.13.0.0/24")]}, self.labels)
        with self.assertRaisesRegex(RuntimeError, "不属于"):
            network_plan(self.project, [], current, {})

    def test_explicit_conflict_and_external(self):
        self.specs["edo"]["ipam"] = {"config": [{"subnet": "10.33.0.0/16"}]}
        with self.assertRaisesRegex(RuntimeError, "10.33.3.0/24"):
            network_plan(self.project, [Net("10.33.3.0/24")], {}, {})
        self.specs["edo-builder"]["external"] = True
        with self.assertRaisesRegex(RuntimeError, "外部网络"):
            network_plan(self.project, [], {}, {})

    def test_pass_options_and_fail_before_compose(self):
        args = ["--project-name=qa", "-f", "compose.yaml", "--env-file", "test.env", "up", "-d"]
        command, action = split_args(args)
        self.assertEqual(["docker", "compose", "--project-name", "qa", "-f", "compose.yaml",
                          "--env-file", "test.env"], command)
        self.assertEqual(["up", "-d"], action)
        with patch("edo_compose.host_routes", side_effect=RuntimeError("无法读取路由")), \
                patch("edo_compose.subprocess.call", return_value=0) as call:
            with self.assertRaises(RuntimeError):
                main(args)
            call.assert_not_called()
            self.assertEqual(0, main(["logs"]))
