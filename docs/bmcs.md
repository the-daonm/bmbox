# BMCs

Each node with a `bmc` gets its own emulated BMC, running as the systemd
unit `bmbox-<lab>-<node>-bmc.service`. With `runtime: container` bmbox itself
is the BMC, in the node's container:

- **Redfish** (sushy-tools) only exposes its own node. It is served over
  HTTPS with a certificate from bmbox's CA. Trust
  `/var/lib/bmbox/ca/ca.crt` (one CA per host, for every lab), or set
  `tls: false` for plain HTTP. `up` reissues certificates before they
  expire. If the stored CA certificate or key is damaged or missing, `up`
  stops with an error instead of silently creating a new CA and invalidating
  clients' existing trust. Restore the matching certificate and key from a
  backup before retrying.
- **IPMI** (virtualbmc) speaks IPMI 2.0 (`lanplus`), has no TLS, and limits
  passwords to 20 characters. With `runtime: container` it controls power
  and the boot device; Serial over LAN and sensors are not available, use
  `bmbox console` for the console.

BMCs listen on `127.0.0.1` unless `address` says otherwise. Binding to a
non-loopback address makes its power controls reachable from networks that
can access that address; restrict access with your network firewall. Do not
use plain HTTP or IPMI on an untrusted network: by design, IPMI gives anyone
who knows the username a hash to guess the password from.

## Find the endpoint and password

Use `credentials` after `up` to print the endpoint, username and stored
password. Passwords are secret data; the command may reveal them only to
root, so avoid copying its output into logs, screenshots or issues.

```bash
sudo bmbox credentials node1
```

For Redfish, use the reported endpoint and the CA path printed by the
command. `curl` prompts for the password when `--user` is given without a
password:

```bash
ENDPOINT='https://127.0.0.1:8300/redfish/v1/Systems/UUID'
curl --cacert /var/lib/bmbox/ca/ca.crt --user admin \
  -H 'Content-Type: application/json' \
  -X POST -d '{"ResetType":"On"}' \
  "$ENDPOINT/Actions/ComputerSystem.Reset"
```

For IPMI, `-a` prompts for the password instead of putting it in the command
line:

```bash
ipmitool -I lanplus -H 127.0.0.1 -p 6330 -U admin -a power on
```

Use the actual endpoint, port and username shown by `bmbox credentials`; the
values above are examples.

## Boot an ISO image

With `runtime: container`, a Redfish node has a virtual CD drive. Give it the
URL of an image and make it the next boot device:

```bash
BMC=https://127.0.0.1:8300/redfish/v1
CD=$BMC/Managers/BMC/VirtualMedia/Cd
rf() { curl --cacert /var/lib/bmbox/ca/ca.crt --user admin "$@"; }

rf -X POST -d '{"Image":"http://192.0.2.10/installer.iso"}' \
  $CD/Actions/VirtualMedia.InsertMedia
rf -X PATCH -d '{"Boot":{"BootSourceOverrideTarget":"Cd","BootSourceOverrideEnabled":"Once"}}' \
  $BMC/Systems/UUID
rf -X POST -d '{"ResetType":"On"}' $BMC/Systems/UUID/Actions/ComputerSystem.Reset

# when the installer is done with it:
rf -X POST $CD/Actions/VirtualMedia.EjectMedia
```

- The image must boot with UEFI. The host downloads it to the lab's storage
  before `InsertMedia` answers, so allow for its size and time.
- Images can be changed while the node is on. The drive is empty again when
  the node's container restarts.
- `UserName` and `Password` are sent to the image's server. An `https` server
  needs a certificate that a public CA signed, unless you set
  `VerifyCertificate` to `false` on the drive (`PATCH $CD`).
- Whoever has the BMC's password can make the host fetch any `http` or
  `https` URL it can reach, as with a physical BMC.

## Made-up GPUs

With `runtime: container`, a Redfish BMC can list GPUs that do not exist, to
test inventory, inspection and scheduling of GPU servers without one:

```yaml
nodes:
  - name: gpu1
    nics: [{network: pxe}]
    bmc: {type: redfish}
    gpus:
      - model: H100 PCIe
        pciID: "10de:2331"   # vendor:device, as lspci -n prints it
        memory: 80GiB        # optional
        count: 8             # default 1, at most 16 per node
```

`spec.defaults.gpus` gives them to every node that does not set its own, and
`gpus: []` is a node without any. Nodes that have GPUs need a Redfish BMC.
[`examples/gpu.yaml`](https://github.com/the-daonm/bmbox/blob/main/examples/gpu.yaml)
is a small GPU cluster.

Each one is a processor of type `GPU` under `Processors` and a PCIe device
under `PCIeDevices` of the system. Ironic's Redfish inspection adds them to
`pci_devices` in the node's inventory.

Only the BMC knows them: the node's operating system sees no GPU, so
`lspci`, drivers and inspection from a ramdisk do not find any. For that, give
it a [real GPU](gpu.md).

## Passwords

Without a password in the topology, `up` generates a random password per
node and keeps it. `sudo bmbox credentials [NODE]` displays the saved value.
For automation, use `passwordFile` or `passwordEnv` to keep credentials out
of the topology. For example:

```yaml
bmc:
  type: redfish
  passwordEnv: NODE1_BMC_PASSWORD
```

Read the value without echoing it, then explicitly pass it through `sudo`
for that `up` invocation:

```bash
read -r -s -p 'BMC password: ' NODE1_BMC_PASSWORD
printf '\n'
sudo NODE1_BMC_PASSWORD="$NODE1_BMC_PASSWORD" bmbox up -f topology.yaml
unset NODE1_BMC_PASSWORD
```

The password is stored in the workspace with mode `0600` (root-only in the
default system workspace), so later runs, including boot-time runs, can
reuse it when the environment variable is not set. To change it, provide the
new value and run `up` again. IPMI passwords must be 20 characters or fewer.

An unreadable or empty stored password is reported instead of silently
generating a replacement; provide a new password explicitly to recover.
