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
