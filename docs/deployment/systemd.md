# Native Linux binary deployment (systemd)

The supported native deployment is a Linux AMD64 or ARM64 binary managed by
systemd. No distribution is tested or certified. `install.sh` needs `bash`,
`curl`, `tar`, `gzip`, `sha256sum`, `base64`, `cmp`, `grep`, `sed`,
`systemctl`, `getent`, `groupadd`, `useradd` and `usermod`; it names what is
missing with the package for the system.

The release archive contains the binary, systemd units, environment
file template, installer, uninstaller, rollback helper and this guide.

## 1. Download and verify a release

Choose the release tag and architecture (`amd64` or `arm64`):

```bash
VERSION=v0.1.0
ARCH=amd64 # use arm64 on 64-bit ARM Linux
ASSET="machinarchy-agent_${VERSION}_linux_${ARCH}.tar.gz"
BASE="https://github.com/machinarchy/machinarchy-agent/releases/download/${VERSION}"

curl --fail --location --proto '=https' --tlsv1.2 --output "${ASSET}" "${BASE}/${ASSET}"
curl --fail --location --proto '=https' --tlsv1.2 --output checksums.txt "${BASE}/checksums.txt"
grep -F "  ${ASSET}" checksums.txt | sha256sum --check

tar -xzf "${ASSET}"
cd "machinarchy-agent_${VERSION}_linux_${ARCH}"
```

The checksum detects accidental corruption or an incomplete download. Because
the archive and checksum file are hosted by the same release, this alone is not
a cryptographic publisher signature. Obtain release assets only from the
Machinarchy Agent GitHub repository over HTTPS.

## 1b. Install with `install.sh` (recommended)

A release that publishes `install.sh` (v0.1.0 does not) installs and enrols a
host with one command. The script downloads the archive for its own release tag,
verifies the checksum (and the build attestation when `gh` is installed), runs
`install-systemd.sh`, and writes the enrolment settings. Save the install blob
printed by `machinarchy hosts add --agent` to `agent.blob` on the host, then:

```bash
curl --fail --location --proto '=https' --proto-redir '=https' --tlsv1.2 --remote-name https://github.com/machinarchy/machinarchy-agent/releases/latest/download/install.sh && sudo bash install.sh --blob-file agent.blob
```

The script ends when the host has joined, or with the reason why not: the token
was used or is over, no answer from the server, another server, or a wrong
clock. After a join it deletes `agent.blob` and the token.

That command runs `install.sh` as root trusting HTTPS and the GitHub repository.
To check the script first, download it from a pinned tag and verify it before
running it:

```bash
VERSION=vX.Y.Z
BASE="https://github.com/machinarchy/machinarchy-agent/releases/download/${VERSION}"
curl --fail --location --proto '=https' --tlsv1.2 --remote-name "${BASE}/install.sh"
grep -F "  install.sh" <(curl --fail --location --proto '=https' --tlsv1.2 "${BASE}/checksums.txt") | sha256sum --check
gh attestation verify install.sh --repo machinarchy/machinarchy-agent
sudo bash install.sh --blob-file agent.blob
```

- The blob is read from `--blob-file` or `--blob-stdin`, never from an argument.
  Only the server URL, controller key and one-time token are accepted (an agent
  name sent by an older controller is dropped).
- `--allow 'LINE'`, more than once if needed, adds a line to the root
  executor's allow list, as the lines on standard input do.
- Existing settings in `agent.env` are kept. The token is in
  `/etc/machinarchy-agent/enrollment.token` (mode `0600`) until the join ends,
  and is removed then, whether it worked or not.
- On standard input (`--blob-stdin`), lines for the root executor's allow list
  may follow the blob, one per line, or come alone for a host that has joined.
  They install the root executor ([section 9](#9-root-executor-service-privileged-tasks)).
  Lines alone (also as `--allow`) on a joined host that has the root executor
  change only the list: nothing else is upgraded or restarted. If the root
  executor's socket is not running, the script says so; `--privileged` repairs it.
- Upgrade: run again with a newer `--version` and no blob. Roll back with
  `--rollback`; remove with `--uninstall [--purge [--yes]]` (add `--version` to pin a tag).
- The checksum only detects corruption; the attestation is the publisher check.
- A blob always joins with a new key and enables and starts the service. The
  script waits up to a minute for the join, then for the first renewal of the
  lease. If the host has not joined, or the script is interrupted, the previous
  identity, `agent.env` and token are put back; a host that had none is left
  with no token and a disabled service.

### From a Machinarchy server

A server that hands out this script fills in its own address and the checksums
of the archives (`@SERVER_BASE@`, `@SERVER_SUMS@`: the lines of
`checksums.txt`), and for a join with a token alone its address for agents and
its public keys, separated by commas (`@SERVER_AGENT_URL@`, `@SERVER_KEYS@`).
With a certificate that the host trusts, one line is enough:

```bash
curl -fsS https://SERVER/install/agent.sh | sudo bash -s -- TOKEN
```

With another certificate the pasted command downloads the script with `-k`,
checks its checksum and runs `sudo bash agent.sh TOKEN`. Never pipe
`curl -k` into a shell.

| The host | With a token | Without one |
|---|---|---|
| has not joined | joins | asks on the terminal, without showing it; without a terminal it ends and says what to run |
| has joined | joins anew | updates the agent; with `--allow` and the root executor installed, only the list |

A token in the command can be read by every account on the host while the
script runs, and can stay in the `sudo` log and the shell history. After a join
it is worth nothing. Leave it out to be asked for it instead. With a token as an
argument, lines on standard input are not used; the script says so, and `--allow`
is the way to add them. With `--start`, or with `--host-id` and
`--controller-key`, a host that has not joined is installed and not asked.

The script then downloads from
`SERVER_BASE/install/ARCHIVE`, not from GitHub. It does not check the
certificate of that download: the checksum in the script does, and the script's
own checksum is in the pasted command. It reads standard input without a flag,
installs the root executor with a blob, and deletes itself:

```bash
sudo bash agent.sh <<'END'
BLOB
config.apply file /etc/motd
END
```

Run it again with no input to update the agent to the server's release:

```bash
curl -fsS https://SERVER/install/agent.sh | sudo bash
```

## 2. Install or upgrade

Run the installer from the extracted release directory:

```bash
sudo ./install-systemd.sh
```

The installer:

- creates a dedicated `machagent` system user/group without forcing a numeric
  UID or GID;
- installs the binary and unit file using atomic file replacement;
- creates `/etc/machinarchy-agent` as `root:machagent` mode `0750`;
- creates `/etc/machinarchy-agent/agent.env` from the shipped template only if
  the file does not already exist;
- preserves the existing environment file, credentials, identity and operation
  state across upgrades;
- keeps the previous binary and unit for one-step rollback;
- restarts the service only when it was already active before the upgrade.

You can also provide explicit source paths when installing a locally built
binary:

```bash
make build
sudo ./scripts/install-systemd.sh \
  --binary ./bin/machinarchy-agent \
  --service ./deployments/systemd/machinarchy-agent.service
```

## 3. Configure the Agent

Edit the production environment file:

```bash
sudoedit /etc/machinarchy-agent/agent.env
```

A controller that signs the certificate of its agent port with its signing key
needs no CA file: the pinned controller key is enough
([protocol](../protocol.md#server-certificate)). Set
`MACHINARCHY_AGENT_SERVER_CA_FILE` only for a certificate from a private
authority.

At minimum, configure the controller's https server URL, the
controller's public key, and the one-time enrollment token. See
[configuration.md](../configuration.md) for every setting. For example:

```bash
MACHINARCHY_AGENT_SERVER_URL=https://machinarchy.example.internal
MACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY_FILE=/etc/machinarchy-agent/controller.pub
MACHINARCHY_AGENT_ENROLLMENT_TOKEN_FILE=/etc/machinarchy-agent/enrollment.token
```

The unit already sets `MACHINARCHY_ENVIRONMENT=production` and
`MACHINARCHY_AGENT_STATE_FILE=/var/lib/machinarchy-agent/state.json`.

Protect credentials so only the Agent account can read them:

```bash
sudo chown root:machagent /etc/machinarchy-agent/agent.env
sudo chmod 0640 /etc/machinarchy-agent/agent.env
sudo chown machagent:machagent /etc/machinarchy-agent/enrollment.token
sudo chmod 0600 /etc/machinarchy-agent/enrollment.token
```

The installer deliberately does not enable or start the service. Validate the
configuration using a transient systemd unit so systemd reads the same
`EnvironmentFile` syntax and the check runs as the unprivileged Agent account:

```bash
sudo systemd-run --wait --pipe --collect \
  --unit=machinarchy-agent-config-check \
  --uid=machagent --gid=machagent \
  --property=EnvironmentFile=/etc/machinarchy-agent/agent.env \
  /usr/local/bin/machinarchy-agent --check-config
```

The check validates configuration without connecting to the controller or
starting the Agent runtime. It does not print secret values. The `--collect`
option requires systemd 236 or newer; on older versions, omit `--collect` and
use a fresh `--unit` name for each attempt. After the check succeeds, enable and
start the service:

```bash
sudo systemctl enable --now machinarchy-agent
sudo systemctl status machinarchy-agent
sudo journalctl -u machinarchy-agent -f
```

After the log shows `agent registered`, delete the enrollment token file and
its setting. The agent key and the controller-assigned identity remain in the
protected state file (`/var/lib/machinarchy-agent/state.json`). If the
controller revokes the agent, the agent deletes its identity, makes a new key
and exits; it then needs a new enrollment token, nothing else.

## 4. Upgrade and rollback

Use the new version's release archive and run its installer again:

```bash
sudo ./install-systemd.sh
```

If the service was active, the installer restarts it. The previous binary and
unit are saved under `/usr/local/lib/machinarchy-agent/`.

To restore the previous installation:

```bash
sudo ./rollback-systemd.sh
```

The rollback helper swaps the current and previous binaries/units so the
previous version remains available as the next rollback target. It preserves
Agent identity and durable operation state. Before a rollback, verify that the
older Agent protocol version remains compatible with the controller.

Only one previous version is retained. This is a convenience rollback, not a
substitute for keeping verified release archives.

## 5. Uninstall

The default uninstall removes the service unit, executable and rollback copy,
but deliberately preserves configuration, credentials, identity and
operation state:

```bash
sudo ./uninstall-systemd.sh
```

To permanently remove configuration and Agent state as well, use the explicit
purge option. The script asks for confirmation:

```bash
sudo ./uninstall-systemd.sh --purge
```

For non-interactive automation, acknowledge the destructive operation
explicitly:

```bash
sudo ./uninstall-systemd.sh --purge --yes
```

Do not purge state while operations are pending or when you may need to
reinstall the Agent with its existing controller identity.

## 6. Service management privileges

The Agent runs as the unprivileged `machagent` account. It does not use `sudo`
or automatically elevate privileges. OS service control remains disabled by
default and is subject to the host's local systemd/Polkit policy. Configure an
exact service allowlist and a narrowly scoped host privilege policy before
enabling it. Never grant broad service-control permissions simply to make the
Agent work.

`service.status` needs no extra privilege. For `service.control`, a Polkit
rule like this one (the units must match `MACHINARCHY_AGENT_SERVICE_ALLOWLIST`)
allows only start, stop and restart of the listed units. It was verified on
Ubuntu 24.04 with systemd 255; without it the call fails with
`execution_failed`:

```js
// /etc/polkit-1/rules.d/50-machinarchy-agent.rules
polkit.addRule(function(action, subject) {
    if (action.id == "org.freedesktop.systemd1.manage-units" &&
        subject.user == "machagent" &&
        ["nginx.service"].indexOf(action.lookup("unit")) >= 0 &&
        ["start", "stop", "restart"].indexOf(action.lookup("verb")) >= 0) {
        return polkit.Result.YES;
    }
});
```

Then set `MACHINARCHY_AGENT_SERVICE_CONTROL_ENABLED=true` and restart the agent.

## 7. Metrics

The agent writes a Prometheus textfile for node_exporter's textfile collector
(no listener; see `docs/configuration.md#metrics`). The unit's
`ProtectSystem=strict` makes the filesystem read-only, so allow the directory
with a drop-in:

```bash
sudo install -d -m 0755 -o machagent -g machagent /var/lib/node_exporter/textfile_collector
sudo systemctl edit machinarchy-agent
```

```ini
[Service]
ReadWritePaths=/var/lib/node_exporter/textfile_collector
Environment=MACHINARCHY_AGENT_METRICS_FILE=/var/lib/node_exporter/textfile_collector/machinarchy_agent.prom
```

Run node_exporter with
`--collector.textfile.directory=/var/lib/node_exporter/textfile_collector`.
The file is 0644 and holds only counts, timestamps and the version.

## 8. Supported platforms

| OS | Architecture | Deployment | Status |
|---|---|---|---|
| Linux with systemd | x86-64 (`amd64`) | Native binary | Release target |
| Linux with systemd | 64-bit ARM (`arm64`) | Native binary | Release target |
| Linux without systemd | amd64/arm64 | Native binary | Not supported by this installer |
| Windows/macOS | Any | Native binary | Not supported |

## 9. Root executor service (privileged tasks)

Optional ([ADR-0007](../architecture/decisions/ADR-0007-root-executor-service.md)).
It lets the controller run allowed tasks as root while the agent stays
unprivileged. Read the [security model](../security.md#root-executor-service-privileged-tasks)
first. Tested with systemd 255 on an Ubuntu 24.04 amd64 virtual machine; arm64,
physical hardware and other distributions have not been tested.

```bash
sudo bash install.sh --blob-file agent.blob --privileged
```

The host's ID and the controller key come from the join. Without a blob, on a
host that has joined, they are read from its state and `agent.env`; give
`--host-id ID` and `--controller-key KEY` (or `KEY1,KEY2`) otherwise. A later
blob changes the root executor's host and keys only with `--privileged`. Its
allow list stays, also when the host joins another server.
From an extracted archive, pass the same options to `install-systemd.sh`, with
`--controller-key`.

It creates the group `machinarchy-exec`, adds `machagent`, and installs:

| Path | Content |
|---|---|
| `/usr/local/libexec/machinarchy/executor` | a root-owned copy of the binary (`.previous` after an upgrade) |
| `/etc/machinarchy/executor/trusted-keys` | controller public keys, one per line |
| `/etc/machinarchy/executor/host-id` | this host's ID |
| `/etc/machinarchy/executor/allow` | allowed task names and configuration scopes, one per line; **empty** |
| `/var/lib/machinarchy-executor` | replay ledger, task log, probe file |
| `machinarchy-executor.socket`, `machinarchy-executor@.service` | the socket at `/run/machinarchy/executor.sock` and one instance per connection |

The installer can add lines that were pasted with the blob. It puts them
between `# machinarchy: begin` and `# machinarchy: end`, never changes a line
outside, adds no line twice, and ends by showing everything the list allows.
It refuses them all if one is not an exact line for one target, names a folder,
or is `exec.run` or `executor.upgrade`: write those by hand. **Read the lines
before pasting: they are root on the host.**

Nothing runs until lines name tasks: `sudoedit /etc/machinarchy/executor/allow`
(`executor.probe`, `executor.upgrade`, `system.facts`, `exec.run`). No restart
is needed. For SSH hosts, add the login user with
`sudo usermod -aG machinarchy-exec USER`; it applies to new sessions.

Configuration tasks (ADR-0008) need a scope line each instead of a bare name:
task, item type and path, separated by single spaces.

```
config.observe file /etc/myapp/
config.apply file /etc/myapp/
config.apply file /etc/motd
```

A path ending in `/` covers everything below it, any other path that file only.
The two tasks are listed separately; a bare `config.apply` allows nothing.
**Scope narrowly:** `config.apply file /etc/` is enough to take over the host.
For a `file` item every directory above the file must be owned and writable by
root only, with no symbolic link; owners and groups are looked up in
`/etc/passwd` and `/etc/group`; an existing file over 16 MiB is refused. Paths
under `/home`, `/root`, `/run/user`, `/tmp`, `/var/tmp`, `/proc`, `/sys` and
the agent's and executor's own files are always refused.

A `package` line names one package exactly, with no wildcard or prefix:

```
config.observe package nginx
config.apply package nginx
```

**Installing a package runs its scripts as root.** The unit's hardening applies
to them, so a package that needs `/home`, kernel modules or kernel tunables may
fail. Refresh the repository metadata yourself, for example with the
distribution's timer; the executor does not ask for it.

A `service` line names one unit exactly, with no wildcard or prefix:

```
config.observe service nginx.service
config.apply service nginx.service
```

**Allowing a unit to be started trusts what that unit runs, often as root.**
The executor does not run `daemon-reload`: after changing the file of a running
unit, reload systemd yourself. `enable` and `disable` reload it as `systemctl`
does.

A `user` or `group` line names one account exactly:

```
config.observe user app
config.apply user app
config.apply group www-data
```

A `user` item may give or take a group, or set it as primary, only when a
`config.apply group` line names that group, also for a plan. **Such a line for
`sudo`, `wheel` or `docker` lets the controller give that account root**, and it
also lets a `group` item manage the group. The executor sets no password or SSH
key and creates no home directory: make the home yourself before anyone logs in.

- Check: a privileged `executor.probe` from the controller, then
  `journalctl -u 'machinarchy-executor@*'`.
- Upgrade: any later installer run also upgrades the root executor. It does not
  re-enable a socket you disabled.
- Programs run by `exec.run` get `/` as their directory and only `HOME`, `USER`,
  `LOGNAME`, `LANG` and `PATH`: a unit drop-in with `Environment=` does not reach
  them.
- `ProtectHome=true`: `/root`, which is `HOME`, and `/home` are empty and cannot
  be written. A program that needs a writable home must set `HOME` itself.
- Roll back the root executor only: `install.sh --rollback --privileged`.
- Roll back the agent to a release without this feature only when no privileged
  operation is queued or running: it cannot read such a state file.
- Controller key rotation: edit `trusted-keys` too, in the same steps as the
  agent ([runbook](../runbook.md#controller-signing-key-rotation)).
- Uninstall removes the socket, units and root binary; `--purge` also removes
  its configuration, state and group.
