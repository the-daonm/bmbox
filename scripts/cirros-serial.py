#!/usr/bin/env python3
"""Gives a raw CirrOS image a serial console: cirros-serial.py IMAGE

With UEFI, CirrOS boots without one. This rewrites its grub.cfg in place, in
the same number of bytes.
"""
import mmap
import re
import sys

with open(sys.argv[1], "r+b") as f, mmap.mmap(f.fileno(), 0) as image:
    found = list(re.finditer(rb"set default=0\nset timeout=1\nmenuentry 'CirrOS' \{.*?\n\}\n", image, re.S))
    if len(found) != 1:
        sys.exit(f"found {len(found)} grub.cfg in the CirrOS image, want 1")
    old = found[0].group()
    kernel = re.search(rb"linux +(\S+)", old).group(1)
    initrd = re.search(rb"initrd +(\S+)", old).group(1)
    new = (b"search --no-floppy --label --set=root cirros-rootfs\n"
           b"linux " + kernel + b" LABEL=cirros-rootfs ro console=ttyS0\ninitrd " + initrd + b"\nboot\n")
    image[found[0].start():found[0].end()] = new.ljust(len(old), b"\n")
