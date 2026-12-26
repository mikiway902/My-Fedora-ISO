"""Discover on-link IPv4 networks and configure the public API port."""
import json
import subprocess
import sys
from ipaddress import IPv4Address, IPv4Interface, IPv4Network
from pathlib import Path

PORT = 3443
HTTP = Path("/etc/my-fedora-ai/lan-http")
PRIVATE = tuple(map(IPv4Network, ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")))


def interfaces():
    data = subprocess.check_output(
        ["/usr/bin/ip", "-j", "-4", "addr", "show", "up", "scope", "global"], timeout=3)
    result = []
    for link in json.loads(data):
        # Ignore tunnel, bridge and container addresses. Include PCI and USB Wi-Fi.
        if not (Path("/sys/class/net") / link["ifname"] / "device").exists():
            continue
        for entry in link["addr_info"]:
            addr = IPv4Interface((entry["local"], entry["prefixlen"]))
            if any(addr.network.subnet_of(block) for block in PRIVATE):
                result.append(addr)
    return result


def on_link(peer, local, addresses):
    source = IPv4Address(peer)
    return any(str(addr.ip) == local and source in addr.network for addr in addresses)


def rule_for(network, port):
    return (f'rule family="ipv4" source address="{network}" '
            f'port port="{port}" protocol="tcp" accept')


def configure_http(enable):
    if not enable:
        HTTP.unlink(missing_ok=True)
        subprocess.run(["systemctl", "restart", "ai-router"], check=True)
    option = "--add-rich-rule=" if enable else "--remove-rich-rule="
    for network in PRIVATE:
        for scope in (["--permanent"], []):
            subprocess.run(["firewall-cmd", *scope, option + rule_for(network, 3001)], check=True)
    if enable:
        HTTP.touch()
        subprocess.run(["systemctl", "restart", "ai-router"], check=True)


def install_firewall():
    # Anaconda's target chroot has no running firewalld. Keep its default zone and SSH.
    for network in PRIVATE:
        rule = rule_for(network, PORT)
        subprocess.run(["firewall-offline-cmd", "--add-rich-rule=" + rule], check=True)


if __name__ == "__main__":
    if sys.argv[1:] == ["--install-firewall"]:
        install_firewall()
    elif sys.argv[1:] in (["http", "on"], ["http", "off"]):
        configure_http(sys.argv[2] == "on")
    elif not sys.argv[1:]:
        addresses = interfaces()
        if not addresses:
            print("No private LAN IPv4 address. Check nmcli device status.", file=sys.stderr)
        for address in addresses:
            print(f"https://{address.ip}:{PORT}/v1")
            if HTTP.exists():
                print(f"http://{address.ip}:3001/v1")
    else:
        sys.exit("Usage: lan.py [--install-firewall]")
