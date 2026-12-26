"""Hardware selection and model startup without requiring a GPU or root."""
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

FILES = Path(__file__).resolve().parents[2] / "server_files"
sys.path.insert(0, str(FILES / "usr/libexec/my-fedora-ai"))
import backend
import install
import lan


class LanTests(unittest.TestCase):
    @patch.object(Path, "exists", lambda path: "wlp3s0" in path.parts)
    @patch.object(subprocess, "check_output")
    def test_on_link(self, ip):
        ip.return_value = b"""[
            {"ifname":"wlp3s0","addr_info":[
                {"local":"192.168.10.8","prefixlen":25},
                {"local":"10.2.0.4","prefixlen":16},
                {"local":"172.16.0.8","prefixlen":24},
                {"local":"203.0.113.1","prefixlen":24}]},
            {"ifname":"tun0","addr_info":[{"local":"10.3.0.4","prefixlen":24}]}
        ]"""
        addresses = lan.interfaces()
        self.assertEqual(len(addresses), 3)
        self.assertTrue(lan.on_link("192.168.10.12", "192.168.10.8", addresses))
        self.assertTrue(lan.on_link("10.2.99.18", "10.2.0.4", addresses))
        self.assertFalse(lan.on_link("192.168.10.129", "192.168.10.8", addresses))
        self.assertFalse(lan.on_link("10.2.99.18", "192.168.10.8", addresses))
        self.assertFalse(lan.on_link("203.0.113.2", "203.0.113.1", addresses))
        self.assertFalse(lan.on_link("10.3.0.5", "10.3.0.4", addresses))

    @patch.object(subprocess, "run")
    def test_firewall(self, run):
        lan.install_firewall()
        self.assertEqual(run.call_count, 3)
        for network, call in zip(lan.PRIVATE, run.call_args_list):
            command, rule = call.args[0]
            self.assertEqual(command, "firewall-offline-cmd")
            self.assertIn(f'source address="{network}"', rule)
            self.assertIn('port port="3443" protocol="tcp" accept', rule)
            self.assertTrue(call.kwargs["check"])


class BackendTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.enterContext(patch.object(backend, "CATALOG", FILES / "etc/my-fedora-ai/profiles.json"))
        self.enterContext(patch.object(backend, "READY", self.root))
        for mode in ("cuda", "cpu"):
            (self.root / mode).mkdir()

    def test_pci_class(self):
        for vendor, kind, expected in (("1002", "030000", False), ("10de", "040300", False),
                                       ("10de", "030200", True), ("10de", "030000", True)):
            device = self.root / "cpu"
            (device / "vendor").write_text("0x" + vendor + "\n")
            (device / "class").write_text("0x" + kind + "\n")
            self.assertEqual(backend.has_nvidia(self.root), expected)

    @patch.object(backend, "has_nvidia", return_value=False)
    @patch.object(subprocess, "run")
    def test_no_gpu(self, run, _):
        self.assertEqual(backend.detect()[0], "cpu")
        run.assert_not_called()

    @patch.object(backend, "has_nvidia", return_value=True)
    @patch.object(subprocess, "run")
    def test_driver(self, run, _):
        run.return_value.stdout = "GPU-1234\n"
        self.assertEqual(backend.detect()[0], "cuda")
        self.assertEqual(run.call_count, 3)
        run.return_value.stdout = "No devices were found\n"
        self.assertEqual(backend.detect()[0], "cpu")
        for failure in (FileNotFoundError(), subprocess.CalledProcessError(1, "nvidia-modprobe"),
                        subprocess.TimeoutExpired("nvidia-smi", 15)):
            run.side_effect = failure
            self.assertEqual(backend.detect()[0], "cpu")

    def test_weights_and_readiness(self):
        cpu, cuda = backend.profiles("cpu"), backend.profiles("cuda")
        self.assertEqual(set(cpu), set(cuda))
        self.assertEqual(cpu["qwen4"]["weights"], cuda["qwen4-cuda"]["weights"])
        for profile in cpu.values():
            self.assertEqual(profile["engine"], "llama-cpu")
            self.assertTrue(profile["weights"])
        for name in ("asm-test", "qwen4"):
            (self.root / "cuda" / name).write_text("ready")
        self.assertEqual(backend.ready_names(cpu, "cpu"), {"asm-test"})
        (self.root / "cpu/asm-test").write_text("pending")
        self.assertFalse(backend.ready_names(cpu, "cpu"))
        self.assertEqual(backend.ready_names(cuda, "cuda"), {"asm-test", "qwen4"})
        (self.root / "cpu/inkling-mini").write_text("ready")
        self.assertNotIn("inkling-mini", backend.ready_names(cuda, "cuda"))

    def test_launch(self):
        with patch.object(install, "BIN", self.root), patch.dict(os.environ), \
                patch.object(os, "execv") as execute:
            for device, engine in (("cpu", "llama-cpu"), ("cuda", "llama")):
                directory = self.root / engine
                directory.mkdir()
                (directory / "llama-server").touch()
                install.launch(backend.profiles(device)["qwen4-cuda"])
                binary, command = execute.call_args.args
                self.assertEqual(binary.parent, directory)
                self.assertEqual(command[command.index("--host") + 1], "127.0.0.1")
                if device == "cpu":
                    self.assertEqual(command[-4:], ["--device", "none", "-ngl", "0"])
                else:
                    self.assertNotIn("-ngl", command)
                    self.assertIn("--fit", command)


if __name__ == "__main__":
    unittest.main()
