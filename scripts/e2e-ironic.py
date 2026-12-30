#!/usr/bin/env python3
"""Installs an operating system on a node with a standalone Ironic.

Ironic drives the node's Redfish BMC. Its deploy ramdisk boots over the lab's
DHCP and iPXE, or from a CD image that Ironic makes and has the BMC insert, and
writes the image to the disk. Nothing else of
OpenStack runs: Ironic is one process with SQLite and no authentication, on
the lab's gateway address. Run it with a Python that has Ironic installed.
"""
import argparse
import functools
import hashlib
import http.server
import json
import os
import pathlib
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request

p = argparse.ArgumentParser()
p.add_argument("--dir", required=True, help="work directory, also for the files Ironic may read")
p.add_argument("--gateway", required=True, help="address of this host on the lab network")
p.add_argument("--system", required=True, help="Redfish URL of the node's system")
p.add_argument("--ca", required=True)
p.add_argument("--password", required=True)
p.add_argument("--mac", required=True)
p.add_argument("--cpus", type=int, required=True, help="CPUs the node has")
p.add_argument("--gpu", action="append", default=[], help="PCI vendor:device ID of a GPU in the inventory, once for each")
p.add_argument("--serial-log", required=True)
p.add_argument("--kernel", required=True, help="kernel of the deploy ramdisk")
p.add_argument("--initrd", required=True)
p.add_argument("--image", required=True, help="whole-disk image to install, which runs user data from a config drive")
p.add_argument("--esp", help="boot the ramdisk from virtual media, with this EFI system partition image")
p.add_argument("--timeout", type=int, default=420, help="for the installation, in seconds")
a = p.parse_args()

work = pathlib.Path(a.dir).resolve()
web = work / "http"
for d in (web, work / "tftp", work / "images", work / "tmp", work / "locks"):
    d.mkdir(parents=True, exist_ok=True)
api = f"http://{a.gateway}:6385"
files = f"http://{a.gateway}:8089"
boot = "redfish-virtual-media" if a.esp else "ipxe"
bindir = pathlib.Path(sys.executable).parent
conf = work / "ironic.conf"
conf.write_text(f"""
[DEFAULT]
auth_strategy = noauth
rpc_transport = none
my_ip = {a.gateway}
state_path = {work}
tempdir = {work}/tmp
enabled_hardware_types = redfish
enabled_power_interfaces = redfish
enabled_management_interfaces = redfish
enabled_inspect_interfaces = redfish
enabled_boot_interfaces = {boot}
grub_config_path = EFI/BOOT/grub.cfg
enabled_deploy_interfaces = direct
enabled_network_interfaces = noop
enabled_bios_interfaces = no-bios
enabled_firmware_interfaces = no-firmware
enabled_raid_interfaces = no-raid
enabled_vendor_interfaces = no-vendor
enabled_console_interfaces = no-console
enabled_rescue_interfaces = no-rescue
enabled_storage_interfaces = noop
[agent]
certificates_path = {work}/certificates
deploy_logs_local_path = {work}/deploy-logs
[api]
host_ip = {a.gateway}
port = 6385
api_workers = 1
[conductor]
automated_clean = false
{f"bootloader = file://{os.path.realpath(a.esp)}" if a.esp else ""}
file_url_allowed_paths = {work}
[database]
connection = sqlite:///{work}/ironic.sqlite
[deploy]
http_url = {files}
http_root = {web}
default_boot_mode = uefi
[dhcp]
dhcp_provider = none
[inspector]
# Redfish does not tell which NIC netboots, and Ironic would then turn PXE off
# on every port.
update_pxe_enabled = false
[oslo_concurrency]
lock_path = {work}/locks
[pxe]
tftp_root = {work}/tftp
tftp_master_path = {work}/tftp/master
images_path = {work}/images
instance_master_path = {work}/images/master
[service_catalog]
auth_type = none
endpoint_override = {api}
""")


def call(method, path, body=None):
    req = urllib.request.Request(
        api + path, method=method, data=None if body is None else json.dumps(body).encode(),
        headers={"Content-Type": "application/json", "X-OpenStack-Ironic-API-Version": "latest"})
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            data = r.read()
    except urllib.error.HTTPError as e:
        sys.exit(f"{method} {path}: {e.code} {e.read().decode()[:500]}")
    return json.loads(data) if data else None


started = time.monotonic()


def say(what):
    print(f"[{time.monotonic() - started:4.0f}s] {what}", flush=True)


def provision(target, want, timeout, **body):
    """Asks for a provision state and waits until the node is in it."""
    say(f"ironic: {target}")
    call("PUT", f"/v1/nodes/{node}/states/provision", {"target": target, **body})
    end = time.monotonic() + timeout
    seen = None
    while time.monotonic() < end:
        n = call("GET", f"/v1/nodes/{node}")
        state = n["provision_state"]
        if state != seen:
            say(f"  {state}")
            seen = state
        if state == want and not n["target_provision_state"]:
            return n
        if state.endswith(("failed", "error")) or (n["last_error"] and not n["target_provision_state"]):
            sys.exit(f"{target}: {state}: {n['last_error']}")
        if ironic.poll() is not None:
            sys.exit(f"ironic exited with {ironic.returncode}")
        time.sleep(1)
    sys.exit(f"{target}: still {seen} after {timeout} seconds")


class Files(http.server.SimpleHTTPRequestHandler):
    def log_message(self, fmt, *args):
        with open(work / "http.log", "a") as f:
            f.write(fmt % args + "\n")


server = http.server.ThreadingHTTPServer((a.gateway, 8089), functools.partial(Files, directory=str(web)))
threading.Thread(target=server.serve_forever, daemon=True).start()
log = open(work / "ironic.log", "w")
subprocess.run([bindir / "ironic-dbsync", "--config-file", conf, "create_schema"], check=True, stdout=log, stderr=log)
ironic = subprocess.Popen([bindir / "ironic", "--config-file", conf], stdout=log, stderr=log)
try:
    for _ in range(60):
        try:
            if call("GET", "/v1/drivers")["drivers"]:
                break
        except OSError:
            pass
        if ironic.poll() is not None:
            sys.exit(f"ironic exited with {ironic.returncode}")
        time.sleep(1)
    else:
        sys.exit("ironic did not start")
    say(f"ironic is up, boot interface {boot}")

    base, path = a.system.split("/redfish/", 1)
    node = call("POST", "/v1/nodes", {
        "name": "n1", "driver": "redfish", "boot_interface": boot,
        "driver_info": {
            "redfish_address": base, "redfish_system_id": "/redfish/" + path,
            "redfish_username": "admin", "redfish_password": a.password, "redfish_verify_ca": a.ca,
            "deploy_kernel": f"file://{os.path.realpath(a.kernel)}",
            "deploy_ramdisk": f"file://{os.path.realpath(a.initrd)}",
            "kernel_append_params": "console=ttyS0 ipa-insecure=1",
        }})["uuid"]
    call("POST", "/v1/ports", {"node_uuid": node, "address": a.mac})
    provision("manage", "manageable", 60)
    n = provision("inspect", "manageable", 120)
    say(f"  found {n['properties']}")
    if n["properties"].get("cpu_arch") != "x86_64" or not n["properties"].get("local_gb"):
        sys.exit("inspection did not find the hardware")
    inventory = call("GET", f"/v1/nodes/{node}/inventory")["inventory"]
    # Ironic 39 keeps the 0x of Redfish, later versions drop it.
    gpus = sorted(":".join(d[k].lower().removeprefix("0x") for k in ("vendor_id", "product_id"))
                  for d in inventory.get("pci_devices", []))
    cpu = inventory["cpu"]
    say(f"  found PCI devices {gpus}, {cpu['count']} CPUs in {cpu.get('socket_count')} socket")
    if gpus != sorted(a.gpu):
        sys.exit(f"inspection did not find the GPUs {sorted(a.gpu)}: {inventory.get('pci_devices')}")
    # GPUs are processors in Redfish too, and must not count as CPUs.
    if cpu["count"] != a.cpus or cpu.get("socket_count") != 1:
        sys.exit(f"inspection found other CPUs than {a.cpus} in 1 socket: {cpu}")
    provision("provide", "available", 60)

    with open(a.image, "rb") as f:
        digest = hashlib.file_digest(f, "sha256").hexdigest()
    call("PATCH", f"/v1/nodes/{node}", [{"op": "add", "path": "/instance_info", "value": {
        "image_source": f"file://{os.path.realpath(a.image)}", "image_checksum": digest, "image_type": "whole-disk"}}])
    # What the disk already printed does not count.
    offset = os.path.getsize(a.serial_log) if os.path.exists(a.serial_log) else 0
    # The installed system runs this: it is up, and has what Ironic passed on.
    marker = f"installed by ironic: {node}"
    provision("active", "active", a.timeout, configdrive={
        "meta_data": {"hostname": "n1"}, "user_data": f"#!/bin/sh\necho '{marker}' >/dev/console\n"})

    say("waiting for the installed system on the serial console")
    for _ in range(120):
        with open(a.serial_log, "rb") as f:
            f.seek(offset)
            if marker.encode() in f.read():
                break
        time.sleep(1)
    else:
        sys.exit("the installed system did not come up")
    say("the installed system is up and ran its user data")
    provision("deleted", "available", 120)
    n = call("GET", f"/v1/nodes/{node}")
    if n["power_state"] != "power off":
        sys.exit(f"after undeploy: {n['power_state']}")
finally:
    ironic.terminate()
    try:
        ironic.wait(15)
    except subprocess.TimeoutExpired:
        ironic.kill()
    server.shutdown()
