"""Per-installation CA and a short-lived LAN server certificate, issued offline."""
import ipaddress
import os
from pathlib import Path
import shutil
import ssl
import subprocess
import tempfile

import lan
from gateway import CONFIG

CA = CONFIG / "ca.crt"
KEY = CONFIG / "ca.key"
CHAIN = CONFIG / "server.pem"


def openssl(*args):
    subprocess.run(["openssl", *args], check=True, stdout=subprocess.DEVNULL)


def renew():
    os.umask(0o077)
    addresses = sorted({"127.0.0.1", *(str(addr.ip) for addr in lan.interfaces())})
    with tempfile.TemporaryDirectory(dir=CONFIG) as tmp:
        work = Path(tmp)
        if not CA.exists() and not KEY.exists():
            openssl("req", "-new", "-x509", "-nodes", "-newkey", "ec",
                    "-pkeyopt", "ec_paramgen_curve:prime256v1", "-days", "3650",
                    "-subj", "/CN=My Fedora AI Local CA",
                    "-addext", "basicConstraints=critical,CA:TRUE,pathlen:0",
                    "-addext", "keyUsage=critical,keyCertSign,cRLSign",
                    "-addext", "subjectKeyIdentifier=hash",
                    "-keyout", work / "key", "-out", work / "ca")
            (work / "key").replace(KEY)
            (work / "ca").chmod(0o644)
            (work / "ca").replace(CA)
        marker = CONFIG / "server.addresses"
        listing = "v2\n" + "\n".join(addresses)
        if (CHAIN.exists() and marker.exists() and marker.read_text() == listing and
                subprocess.run(["openssl", "x509", "-in", CHAIN, "-noout",
                                "-checkend", "2592000"], stdout=subprocess.DEVNULL).returncode == 0):
            return
        openssl("req", "-new", "-nodes", "-newkey", "ec", "-pkeyopt",
                "ec_paramgen_curve:prime256v1", "-subj", "/CN=My Fedora AI",
                "-keyout", work / "leaf.key", "-out", work / "request")
        ext = work / "extensions"
        ext.write_text("basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\n"
                       "subjectKeyIdentifier=hash\nauthorityKeyIdentifier=keyid:always\n"
                       "extendedKeyUsage=serverAuth\nsubjectAltName=DNS:localhost," +
                       ",".join("IP:" + str(ipaddress.IPv4Address(ip)) for ip in addresses))
        pem = work / "server.pem"
        openssl("x509", "-req", "-in", work / "request", "-CA", CA, "-CAkey", KEY,
                "-set_serial", "0x" + os.urandom(16).hex(), "-days", "180",
                "-extfile", ext, "-out", pem)
        openssl("verify", "-x509_strict", "-CAfile", CA, "-purpose", "sslserver", pem)
        with pem.open("ab") as dest:
            dest.write((work / "leaf.key").read_bytes())
        ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER).load_cert_chain(pem)
        shutil.chown(pem, group="ai-router")
        pem.chmod(0o640)
        pem.replace(CHAIN)
        marker.write_text(listing)


if __name__ == "__main__":
    renew()
