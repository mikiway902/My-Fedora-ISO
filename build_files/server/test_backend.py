"""Hardware selection and model startup without requiring a GPU or root."""
import io
import json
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
import benchmark
import capacity
import engines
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
        self.assertEqual(set(cuda) - set(cpu), {"qwen4-256k", "qwen4-basalt"})
        for name in set(cuda) - set(cpu):
            (self.root / "cuda" / name).write_text("ready")
            self.assertNotIn(name, backend.ready_names(cuda, "cpu"))
            (self.root / "cuda" / name).unlink()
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

    def test_long_context(self):
        catalog = backend.profiles("cuda")
        self.assertEqual(catalog["qwen4-256k"]["weights"], catalog["qwen4-rust"]["weights"])
        self.assertEqual(catalog["qwen4-rust"]["context"], 8192)
        for name, threads in (("qwen4-256k", 6), ("qwen4-basalt", 5)):
            profile = catalog[name]
            self.assertEqual(profile["context"], 262144)
            self.assertEqual(benchmark.thread_choices(profile, 12), [threads-1, threads, threads+1])
            self.assertEqual(benchmark.thread_choices(profile, 2), [2])
            with patch.object(capacity, "PLAN", self.root / "plan.json"), \
                    patch.object(capacity, "TUNING", self.root), \
                    patch.object(capacity, "memory", return_value=(32000, 30000)), \
                    patch.object(capacity, "gpu", return_value=7900), \
                    patch.object(os, "sched_getaffinity", return_value=set(range(12))):
                for override, saved, expected in ((None, None, threads), (7, None, 7),
                                                   (None, 4, 4), (6, 4, 6)):
                    if saved:
                        (self.root / "cuda" / name).write_text(str(saved))
                    capacity.plan(name, profile, "cuda", override)
                    plan = json.loads(capacity.PLAN.read_text())
                    self.assertEqual(plan["context"], 262144)
                    self.assertEqual(plan["threads"], expected)
                    self.assertEqual(plan["required_vram_mib"], 7168)
            for ram, vram in ((18000, 8000), (30000, 7167)):
                with self.assertRaisesRegex(capacity.InsufficientMemory, "262144"):
                    capacity.estimate(profile, 32000, ram, vram)
            with self.assertRaises(ValueError):
                capacity.estimate(dict(profile, kv="fp16"), 32000, 30000, 8000)

    def test_long_commands(self):
        catalog = backend.profiles("cuda")
        nvrtc = self.root / "nvrtc/test/lib/libnvrtc.so"
        nvrtc.parent.mkdir(parents=True)
        nvrtc.touch()
        (self.root / "cublas/test/lib").mkdir(parents=True)
        with patch.object(install, "BIN", self.root), patch.dict(os.environ), \
                patch.object(install, "basalt_dir", return_value=self.root), \
                patch.object(os, "execv") as execute:
            for name in ("qwen4-256k", "qwen4-basalt"):
                install.launch(catalog[name])
                binary, command = execute.call_args.args
                def option(flag):
                    return command[command.index(flag)+1]
                self.assertEqual(option("--model"), str(install.MODELS / catalog[name]["weights"][0]))
                self.assertNotIn("0.0.0.0", " ".join(command))
                if name == "qwen4-256k":
                    self.assertEqual(binary.name, "rustingstrata")
                    self.assertIn("--gpu", command)
                    self.assertEqual(option("--addr"), "127.0.0.1:18100")
                    self.assertEqual(option("--ctx"), "262144")
                    self.assertEqual(option("--ple-rows"), "disk")
                    self.assertEqual(option("--kv"), "q4")
                    self.assertEqual(option("--threads"), "6")
                    self.assertEqual(option("--mtp"), "1")
                    self.assertNotIn("--tail-skip", command)
                else:
                    self.assertEqual(binary.name, "basalt")
                    self.assertEqual(option("--host"), "127.0.0.1")
                    self.assertEqual(option("--port"), "18100")
                    self.assertEqual(option("--max-context"), "262144")
                    self.assertEqual(option("--kv-resident"), "32768")
                    self.assertEqual(option("--kv"), "int8")
                    self.assertEqual(option("--ple-io"), "direct")
                    self.assertEqual(option("--pool-workers"), "5")
                    self.assertIn("--no-ui", command)

    def test_basalt_dependencies(self):
        downloads = json.loads((FILES / "etc/my-fedora-ai/downloads.json").read_text())
        self.assertIn("/" + engines.INITIAL["rust"] + "/", downloads["rust"]["url"])
        with patch.object(subprocess, "check_output", return_value="8.6\n"), \
                patch.object(install, "fetch") as fetch:
            with self.assertRaisesRegex(RuntimeError, "sm_89"):
                install.prepare(backend.profiles("cuda")["qwen4-basalt"])
            fetch.assert_not_called()
        lock = '''[[package]]
name = "basalt"
dependencies = [{name="demo"}]
[[package]]
name = "demo"
version = "1"
wheels = [{hash="sha256:abc"}, {hash="sha256:def"}]
[[package]]
name = "test-only"'''
        self.assertEqual(list(install.basalt_requirements(lock)),
                         ["demo==1 --hash=sha256:abc --hash=sha256:def\n"])

    def test_long_profile_disk_budget(self):
        profile = backend.profiles("cuda")["qwen4-256k"]
        first, second = profile["weights"]
        # A verified shard and a resumable partial download already occupy disk.
        (self.root / first).write_bytes(b"a" * 10)
        (self.root / (second + ".part")).write_bytes(b"b" * 20)
        with patch.object(install, "MODELS", self.root), patch.object(install, "fetch") as fetch, \
                patch.object(install.shutil, "disk_usage") as usage:
            usage.return_value.free = (profile["weights_mib"] + 1024) * 2**20 - 31
            with self.assertRaisesRegex(RuntimeError, "Insufficient disk space"):
                install.prepare(profile)
            fetch.assert_not_called()
            usage.return_value.free += 1
            install.prepare(profile)
            self.assertEqual([x.args[0] for x in fetch.call_args_list], [first, second])

    def test_prompt(self):
        text, code = benchmark.prompt(260000)
        self.assertEqual(text.count(code), 1)
        self.assertLess(len(text.encode()), 2**21)
        self.assertEqual(benchmark.prompt(260000), (text, code))

    def test_long_probe(self):
        (self.root / "internal").write_text("test-only")
        plan = self.root / "plan.json"
        plan.write_text('{"context":262144,"threads":6}')
        with patch.object(benchmark, "CONFIG", self.root), patch.object(capacity, "PLAN", plan), \
                patch.object(backend, "mode", return_value="cuda"), patch.object(benchmark, "sample"), \
                patch.object(benchmark.urllib.request, "build_opener") as opener:
            http = opener.return_value
            for received, content, full, retrieved in (
                    (260038, "71928463", True, True), (8192, "71928463", False, True),
                    (None, "71928463", False, True), (260038, "00000000", True, False)):
                chunks = [{"choices": [{"delta": {"content": part}}]}
                          for part in (content[:4], content[4:])]
                chunks.append({"choices": [], "usage": {"prompt_tokens": received, "completion_tokens": 9}})
                stream = "".join(f"data: {json.dumps(chunk)}\n\n" for chunk in chunks).encode()
                http.open.return_value = io.BytesIO(stream + b"data: [DONE]\n\n")
                result = benchmark.probe("qwen4-256k", 128, 6, 260000)
                self.assertEqual((result["full_prompt"], result["retrieved"]), (full, retrieved))
                self.assertEqual(result["context"], 262144)
                self.assertEqual(result["tokens"], 9)
                self.assertTrue(json.loads(http.open.call_args.args[0].data)["stream_options"]["include_usage"])
            http.open.return_value = io.BytesIO(stream)
            with self.assertRaisesRegex(RuntimeError, "Incomplete SSE"):
                benchmark.probe("qwen4-basalt", 128, 5, 1024)

    def test_tune(self):
        name = "qwen4-basalt"
        (self.root / "cuda" / name).write_text("ready")
        with patch.object(capacity, "TUNING", self.root / "tuning"), \
                patch.object(backend, "mode", return_value="cuda"), \
                patch.object(os, "sched_getaffinity", return_value=set(range(12))), \
                patch.object(sys, "argv", ["benchmark", name, "--tune", "--prompt-tokens", "1024"]), \
                patch.object(sys, "stdout", io.StringIO()), patch.object(sys, "stderr", io.StringIO()), \
                patch.object(benchmark, "probe") as probe:
            saved = capacity.TUNING / "cuda" / name
            probe.side_effect = [dict(retrieved=True, full_prompt=True, tokens_s=n)
                                 for n in (30, 50, 43, 45, 70, 10)]
            self.assertFalse(benchmark.main())
            self.assertEqual([x.args[2] for x in probe.call_args_list], [4, 4, 5, 5, 6, 6])
            self.assertEqual(saved.read_text(), "5")
            probe.side_effect = None
            for flag in ("retrieved", "full_prompt"):
                probe.return_value = dict(retrieved=True, full_prompt=True, tokens_s=100)
                probe.return_value[flag] = False
                self.assertTrue(benchmark.main())
                self.assertEqual(saved.read_text(), "5")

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
