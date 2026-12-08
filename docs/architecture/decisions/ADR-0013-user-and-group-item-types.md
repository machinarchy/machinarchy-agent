# ADR-0013: The `user` and `group` item types

- Status: Accepted 2026-12-09 (owner), with D1–D10 as proposed.
- Date: 2026-12-09

## Context

`AGENTS.md` allows user management only through an ADR. The controller roadmap
(machinarchy vision E4) adds `user` and `group`. The item provider contract and
ADR-0008 apply: the root executor service only, within the host scope, with a
fixed program path and argv and no shell, as for `package` (ADR-0011).

Accounts differ from the earlier types in three ways. A group membership can
grant root (`sudo`, `wheel`, `docker`). Changing the wrong account can cut off
the way back to the host. And a removed account's files stay, owned by a number
that a later account may get.

The root executor unit sets `ProtectHome=true` (ADR-0007 §5), so a provider
cannot see or write `/home`, `/root` or `/run/user`.

## Decisions the owner took

The owner accepted each proposal; the alternatives were not taken.

### D1. `user` spec and target key

- **Proposed:** `name`, `state` (`present` by default, or `absent`), and the
  optional `uid`, `system`, `group` (primary), `groups` (supplementary),
  `home`, `shell` and `comment`. `absent` takes `name` and `state` only.
  `name` matches `[a-z_][a-z0-9_-]{0,31}`. The key is the name in a new `user`
  namespace. Only the fields given are managed.
- **Alternative:** defaults for `shell` and `home` that are then enforced.

### D2. `group` spec and target key

- **Proposed:** `name`, `state`, and the optional `gid` and `system`, with the
  same name rule and a `group` namespace of its own. Members are managed from
  the `user` item only.
- **Alternative:** a `members` list on the group. Two places would then decide
  one membership.

### D3. Fields set only at creation

- **Proposed:** `uid`, `gid`, `system` and `home` apply when the account is
  created. On an existing account a different `uid`, `gid` or `home` fails with
  `precondition_failed`; `system` is ignored. Without `group`, creation makes a
  group with the user's name (`useradd -U`), or fails if that group exists.
- **Alternative:** change IDs and move homes. Files keep the old owner.

### D4. Supplementary groups

- **Proposed:** `groups`, when given, is the exact list: memberships not listed
  are removed, and an empty list removes all. Left out, none is touched.
- **Alternative:** only add the listed groups. Access could not be revoked.

### D5. Passwords, keys and sudo rules

- **Proposed:** none. A new account has a locked password, and an existing
  password or lock is never read or changed. SSH keys wait for
  `authorized_key` (vision E6+).
- **Alternative:** accept a password hash as a secret value (ADR-0009).

### D6. Home directories

- **Proposed:** never created, moved or removed (`useradd -M`; `userdel`
  without `-r`). The unit stays as it is. A person's account therefore needs
  its home made by other means before key login works; a `directory` item
  cannot do it under `/home` either.
- **Alternative:** create the home when the account is created. This means
  relaxing `ProtectHome` for the whole root service, including `exec.run`, in a
  change to ADR-0007.

### D7. Accounts and groups that are protected

Refused with `not_allowed`, whatever the host scope says:

- **Proposed:**
  - any change to a user with UID 0, `nobody`, `machagent`, or a member of
    `machinarchy-exec` (the controller's SSH logins);
  - adding or removing membership of, or setting as primary, `root`, `shadow`,
    `disk`, `machagent` or `machinarchy-exec`;
  - any change to those groups and to GID 0;
  - removing a user or group whose ID is below 1000.
- **Alternative:** rely on the host scope alone.

### D8. Host scope

- **Proposed:** `config.observe|apply user NAME` and
  `config.observe|apply group NAME`, one exact name per line, no wildcard. A
  `user` item also needs `config.apply group G` for every group `G` it would
  add, remove or set as primary, so a host decides who may be put in `sudo` or
  `docker`. That line also allows a `group` item to manage `G`.
- **Alternative:** a separate line kind for membership only. More precise, but
  new allow-list syntax.

### D9. Removal

- **Proposed:** removing a user fails with `precondition_failed` while it has
  running processes. Removing a group fails while it is any user's primary
  group or has members. Files are never searched for or deleted. `userdel` may
  also remove the user's same-named group, as the host's settings say; the plan
  does not show that.
- **Alternative:** kill processes, or force removal.

### D10. Local accounts, programs and order

- **Proposed:** state is read from `/etc/passwd` and `/etc/group`; accounts
  from LDAP or other sources are not managed, and a name one of them holds
  fails with `precondition_failed`. Changes use `useradd`, `usermod`,
  `userdel`, `groupadd` and `groupdel` in `/usr/sbin`, with a minimal fixed
  environment, bounded output that is never returned, and a `shell` that
  `/etc/shells` lists or that is `nologin` or `false`. A `user` item whose
  group does not exist yet fails with `precondition_failed`; there is no
  implicit ordering (controller roadmap E5). Cancellation or the deadline stops
  an item before its change; a started program is left to finish.
- **Alternative:** edit the account files directly.

## Consequences

- `protocol/configv1` gains two types, their specs, JSON Schemas and
  namespaces. The change is additive, so `ProtocolVersion` stays 1; older
  executors answer `unsupported_item`.
- A provider needs to ask the host scope about groups, not only its own key
  (D8). Today `providers.Request.Allowed` is asked once per item.
- `AGENTS.md`, `docs/security.md` and `docs/protocol.md` change with the
  implementation.
- The controller's 60 second time limit is expected to be enough.

## Security

- A host that allows a `user` item and a privileged group gives the controller
  signing key a path to root through that account, once the account has a way
  to log in.
- D7 protects the Machinarchy and SSH-login accounts, not other administrators:
  leave their names off the allow list.
- A reused UID can give a new account a removed account's files.

## Implementation notes (added after acceptance; not part of D1–D10)

- D7 and D9 together: a user or group that `system: true` created has an ID
  below 1000, so no item can remove it.
- D7 also covers another name for a protected group's ID, and a name already
  listed in `machinarchy-exec` before the user exists.
- D8 for removal: removing a user takes its supplementary groups, so each needs
  its `config.apply group` line. Its primary group, and the group `useradd -U`
  creates, need none.
- A change that is already in place is `compliant`, also for a protected
  account.
- `userdel` was tried by hand under the unit's protections, as a transient unit,
  on Debian 12 and Rocky Linux 9: it works and keeps a home below `/home`.
