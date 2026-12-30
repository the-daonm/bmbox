#!/usr/bin/env python3
"""Drives a powered-off node's Redfish BMC with sushy, the library of
OpenStack Ironic, the way Ironic's redfish driver does.

usage: e2e-sushy.py SYSTEM_URL CA_FILE USERNAME PASSWORD ISO_URL

It leaves the node powered on, booted from the ISO as virtual media.
"""
import sys
import time
from urllib.parse import urlsplit

import sushy

url, ca, username, password, iso = sys.argv[1:]
parts = urlsplit(url)
base = f"{parts.scheme}://{parts.netloc}"


def expect(what, got, want):
    if got != want:
        sys.exit(f"{what}: got {got!r}, want {want!r}")
    print(f"ok: {what}: {got!r}")


try:
    sushy.Sushy(base, username=username, password="wrong", verify=ca).get_system_collection().get_members()
    sys.exit("a wrong password was accepted")
except sushy.exceptions.AccessError:
    print("ok: a wrong password is refused")

# Sessions only: the default falls back to basic authentication silently.
auth = sushy.auth.SessionAuth(username, password)
with auth:
    system = sushy.Sushy(base, auth=auth, verify=ca).get_system(parts.path)

    # What Ironic's hardware inspection reads.
    expect("memory (GiB)", system.memory_summary.size_gib, 1)
    cpus = system.processors.get_members()
    expect("processor types", [c.processor_type for c in cpus],
           [sushy.ProcessorType.CPU, sushy.ProcessorType.GPU, sushy.ProcessorType.GPU])
    expect("CPU threads", system.processors.summary.count, 2)
    expect("GPU model", (cpus[1].manufacturer, cpus[1].model), ("NVIDIA", "H100 PCIe"))
    # From a system of its own, as in Ironic: sushy 5.14 cannot refresh one
    # whose PCIe devices were read.
    inspected = sushy.Sushy(base, auth=auth, verify=ca).get_system(parts.path)
    functions = [f for d in inspected.pcie_devices.get_members() for f in d.pcie_functions.get_members()]
    expect("PCI devices", [(f.vendor_id, f.device_id, f.device_class) for f in functions],
           [("0x10de", "0x2331", sushy.resources.system.constants.DeviceClass.DISPLAY_CONTROLLER)] * 2)
    expect("disks (GiB)", [b >> 30 for b in system.simple_storage.disks_sizes_bytes], [20])
    expect("NICs", len(system.ethernet_interfaces.summary), 1)
    expect("managers", len(system.managers), 1)

    def power(reset, want):
        system.reset_system(reset)
        for _ in range(20):
            system.refresh()
            if system.power_state == want:
                break
            time.sleep(0.5)
        expect(f"power after {reset.value}", system.power_state, want)

    def boot():
        system.refresh()
        return system.boot.enabled, system.boot.target

    system.set_system_boot_options(sushy.BOOT_SOURCE_TARGET_PXE, enabled=sushy.BOOT_SOURCE_ENABLED_ONCE)
    expect("one-time boot", boot(), (sushy.BOOT_SOURCE_ENABLED_ONCE, sushy.BOOT_SOURCE_TARGET_PXE))
    expect("boot mode", system.boot.mode, sushy.BOOT_SOURCE_MODE_UEFI)
    power(sushy.RESET_ON, sushy.PowerState.ON)
    expect("one-time boot is used up", boot()[0], sushy.BOOT_SOURCE_ENABLED_DISABLED)
    system.set_system_boot_options(
        sushy.BOOT_SOURCE_TARGET_HDD, enabled=sushy.BOOT_SOURCE_ENABLED_CONTINUOUS, mode=sushy.BOOT_SOURCE_MODE_UEFI)
    expect("persistent boot", boot(), (sushy.BOOT_SOURCE_ENABLED_CONTINUOUS, sushy.BOOT_SOURCE_TARGET_HDD))
    power(sushy.RESET_FORCE_RESTART, sushy.PowerState.ON)
    power(sushy.RESET_FORCE_OFF, sushy.PowerState.OFF)
    system.set_system_boot_options(enabled=sushy.BOOT_SOURCE_ENABLED_DISABLED)
    expect("default boot again", boot()[0], sushy.BOOT_SOURCE_ENABLED_DISABLED)

    cd = system.managers[0].virtual_media.get_members()[0]
    expect("virtual media", (cd.media_types[0], cd.inserted), (sushy.VirtualMediaType.CD, False))
    try:
        cd.insert_media(iso + ".missing")
        sys.exit("an image that does not exist was inserted")
    except sushy.exceptions.HTTPError as e:
        expect("missing image", e.status_code, 400)

    def media():
        cd.refresh(force=True)
        return cd.inserted, cd.image

    cd.insert_media(iso)
    expect("inserted", media(), (True, iso))
    system.set_system_boot_options(sushy.BOOT_SOURCE_TARGET_CD, enabled=sushy.BOOT_SOURCE_ENABLED_ONCE)
    power(sushy.RESET_ON, sushy.PowerState.ON)
    cd.eject_media()
    expect("ejected while the node is on", media(), (False, None))
    cd.insert_media(iso)
    expect("inserted while the node is on", media(), (True, iso))
    system.set_system_boot_options(sushy.BOOT_SOURCE_TARGET_CD, enabled=sushy.BOOT_SOURCE_ENABLED_ONCE)
    power(sushy.RESET_FORCE_RESTART, sushy.PowerState.ON)
