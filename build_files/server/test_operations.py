"""Non-privileged server operations tests. Never use live host settings."""
from contextlib import closing
import os
from pathlib import Path
import sqlite3
import ssl
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

LIB = Path(__file__).resolve().parents[2] / "server_files/usr/libexec/my-fedora-ai"
sys.path.insert(0, str(LIB))
import backup
import capacity
import certificates
import engines
import install


class Operations(unittest.TestCase):
    def setUp(self):
        old = os.umask(0o022)
        self.addCleanup(os.umask, old)
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)

    def test_budget(self):
        cpu = dict(weights_mib=610, context=4096, engine="llama-cpu")
        self.assertEqual(capacity.estimate(cpu, 5600, 4200)["context"], 4096)
        self.assertEqual(capacity.estimate(cpu, 5600, 2900)["context"], 2048)
        with self.assertRaises(capacity.InsufficientMemory):
            capacity.estimate(cpu, 5600, 1500)
        gpu = dict(weights_mib=30553, context=8192, engine="llama")
        self.assertLess(capacity.estimate(gpu, 32000, 30000, 8000)["ram_mib"], 27000)
        with self.assertRaises(capacity.InsufficientMemory):
            capacity.estimate(gpu, 32000, 30000, 256)
        with self.assertRaises(capacity.InsufficientMemory):
            capacity.estimate(dict(gpu, engine="llama-cpu"), 32000, 30000)

    def test_release_selection(self):
        self.assertLess(engines.version("v1.0.0-rc.53"), engines.version("v1.0.0"))
        self.assertGreater(engines.version("b10000"), engines.version("b9999"))
        self.assertFalse(engines.version("../version"))
        prefix = "https://github.com/QuantumNous/new-api/releases/download/v1.0.0/"
        asset = {"name": "new-api-v1.0.0", "browser_download_url": prefix + "new-api-v1.0.0"}
        item = {"tag_name": "v1.0.0", "assets": [asset]}
        self.assertFalse(engines.assets("gateway", item))
        asset["digest"] = "sha256:" + "a" * 64
        self.assertEqual(engines.assets("gateway", item)["new-api"]["sha256"], "a" * 64)
        asset["browser_download_url"] = "https://example.com/something"
        self.assertFalse(engines.assets("gateway", item))

    def test_bad_release_digest(self):
        dest = self.root / "file"
        dest.write_text("previous")
        def download(*args, **kwargs):
            (self.root / "file.part").write_text("wrong")
        with patch.object(subprocess, "run", side_effect=download):
            with self.assertRaises(ValueError):
                install.fetch("gateway", dest, {"sha256": "0"*64, "url": "https://example.com"})
        self.assertEqual(dest.read_text(), "previous")

    def test_rollback(self):
        stage = self.root / "stage"
        stage.mkdir()
        (self.root / "new-api").write_text("previous")
        (stage / "new-api").write_text("broken")
        lock = self.root / "lock"
        lock.touch()
        with patch.object(install, "BIN", self.root), patch.object(backup, "LOCK", lock), \
             patch.object(backup, "ROOT", self.root), patch.object(backup, "services"), \
             patch.object(backup, "snapshot", return_value=self.root), \
             patch.object(backup, "replace_database") as restore, patch.object(subprocess, "run"), \
             patch.object(engines, "smoke", side_effect=RuntimeError("test")):
            with self.assertRaises(RuntimeError):
                engines.deploy(stage, {"new-api"}, {"gateway"})
            restore.assert_called_once_with(self.root)
        self.assertEqual((self.root / "new-api").read_text(), "previous")

    def test_backup(self):
        db = self.root / "gateway.db"
        for name in backup.SETTINGS:
            (self.root / name).write_text("{}")
        with closing(sqlite3.connect(db)) as conn, conn:
            conn.execute("CREATE TABLE tokens(id INT)")
            conn.execute("INSERT INTO tokens VALUES (4)")
        with patch.object(backup, "DB", db), patch.object(backup, "ROOT", self.root / "copies"), \
             patch.object(backup, "CONFIG", self.root), patch.object(backup, "STATE", self.root):
            for _ in range(8):
                snap = backup.snapshot()
            self.assertEqual(len(list(backup.ROOT.glob("20*"))), 7)
            self.assertEqual((snap / "ca.key").stat().st_mode & 0o077, 0)
            with closing(sqlite3.connect(snap / db.name)) as conn:
                self.assertEqual(conn.execute("SELECT id FROM tokens").fetchall(), [(4,)])

    @unittest.skipUnless(Path("/usr/bin/openssl").exists(), "openssl unavailable")
    def test_ca(self):
        from ipaddress import IPv4Interface
        for key, name in (("CONFIG", "."), ("CA", "ca.crt"), ("KEY", "ca.key"), ("CHAIN", "server.pem")):
            self.enterContext(patch.object(certificates, key, self.root / name))
        with patch.object(certificates.shutil, "chown"), patch.object(certificates.lan, "interfaces") as ip:
            ip.return_value = [IPv4Interface("192.168.1.1/24")]
            certificates.renew()
            first = certificates.CA.read_bytes()
            ip.return_value = [IPv4Interface("192.168.1.3/24")]
            certificates.renew()
            self.assertEqual(first, certificates.CA.read_bytes())
            self.assertEqual(certificates.KEY.stat().st_mode & 0o077, 0)
            ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER).load_cert_chain(certificates.CHAIN)
            certificates.openssl("verify", "-x509_strict", "-CAfile", certificates.CA, "-verify_ip", "192.168.1.3",
                                 certificates.CHAIN)


if __name__ == "__main__":
    unittest.main()
