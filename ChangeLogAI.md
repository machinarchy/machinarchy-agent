# AI Change Log

## 2026-12-31 — Entries of 0.14.0 and 0.15.0 are under version headings (7.1c)

- **Why:** both releases were out, but their entries still stood under `## Unreleased`.
- **Changed:** those entries moved under `## 0.15.0` and `## 0.14.0`, by the first tag that contains their commit and dated by the tagged commit; none reworded or removed. The wrong-clock entry is under 0.14.0, with the wording it got after that release. Only the entries of 7.1, 7.1a and 7.1b stay under `## Unreleased`. No user-visible change.
- **Files:** `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** script comparing the entries before and after (same set, older versions unchanged); `git blame` and `git tag --contains` for the commit of each moved entry. Docs only: no build or tests run.

## 2026-12-31 — Security review of the whole installer (7.1b)

- **Why:** the fixes in 5529d79 were not reviewed again, and the 6.3 part of `install.sh` (released in 0.15.0) had only a self review.
- **Found and fixed (Medium, both from 6.3):** a server's script sets its exit trap before it makes its download folder, so an early error ran `rm -rf` on the folder an exported `work` named; `restore_previous` moved `state.json.before` onto a name in the folder of the agent's user, so a link there to another folder made root put a file of that user's choice into it.
- **Found and fixed (Low):** `ignored`, which can hold a line of a blob, is now dropped from the environment like the other names.
- **Left (Low):** the download from a server has no size limit, and it accepts any certificate, so somebody on the path can fill the disk (the checksum still refuses the archive); a named pipe as `--blob-file` can hang; two runs at the same time are not kept apart.
- **Files:** `scripts/{install.sh,test-install.sh}`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** the review read `install.sh`, and `install-systemd.sh` and `internal/rootexec/allowfile.go` as far as it calls them. Both Medium tests failed before their fix; `ignored` has no test that fails without it. Every target of `make check` passed, not as one `make check` run (systemd unit verification skipped: no `systemd-analyze`). In the first race run, on a machine loaded by other sessions, four tests in `internal/{app,dispatch,ephemeral}` hit their time limits, two of them again when repeated under load; all three packages passed in full once it was quieter. Not run: containers, SELinux, arm64, a real server.

## 2026-12-31 — The token join on Ubuntu 24.04 and AlmaLinux 9 (7.1)

- **Why:** the installer's token was tried with systemd on Debian 12 only, with a stand-in for `curl`.
- **Changed:** nothing in the code; this entry records the result.
- **Files:** `ChangeLogAI.md`.
- **Checks run:** in amd64 containers with systemd (Ubuntu 24.04: systemd 255, curl 8.5.0; AlmaLinux 9.9: systemd 252, curl 7.76.1), with the real `curl` from a throwaway HTTPS server that fills in the placeholders, and `fakecontroller` behind a certificate signed by the pinned key. On both, `curl … | sudo bash` with `sudo` asking for a password: a typed token with `--allow` joined; an update kept the host ID and the list; lines only changed the list and did not restart the agent; a token as argument joined again; a wrong token and a refused line installed nothing; no terminal gave the error that says what to run. The token was in no output of the installer and in no file under `/etc`, `/home`, `/root`, `/tmp`, `/usr/local` and the state folder; as an argument it is in the journal, written by `sudo`. `make check` not run (no code change). Not run: SELinux, arm64, a real server.

## 2026-12-30 — Placeholders once, and a split bullet (7.1a)

- **Why:** the comments at the top of `install.sh` held the server's placeholders too. A server that replaces every one put the second checksum line outside the comment, where the shell ran it (`command not found`). In the deployment guide the `--allow` bullet had split the bullet about the blob.
- **Changed:** the comments use the names without `@`; each placeholder stands once. The tests now fill in a script by replacing every placeholder, check the count, and fail when a filled-in script prints anything but its own messages. The blob bullet is whole again.
- **Files:** `scripts/{install.sh,test-install.sh}`, `docs/deployment/systemd.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** both new checks failed before the fix. Every target of `make check` passed, run in parallel groups, not as one `make check` (systemd unit verification skipped). In the first run, on a loaded machine, `TestAgentEndToEnd` hit its 20 s limit and lint was refused beside another golangci-lint; `internal/app`, lint, build and the protocol module passed when run again.

## 2026-12-30 — Review fixes for the installer's token (7.1)

- **Why:** security review of e2eb488 by a fresh subagent.
- **Changed:** `install.sh` drops exported variables with the names it uses for the token; never prints a `--blob-file` path; warns when lines on standard input are ignored because of a token, and when a lines-only run finds the root executor's socket stopped; a server's script does not ask for a token with `--start`, `--host-id` or `--controller-key`. Tests now cover these, a token with an open standard input, the lines-only conditions, an unchanged list after a refused line, and what every child gets.
- **Files:** `scripts/{install.sh,test-install.sh}`, `docs/deployment/systemd.md`, `ChangeLogAI.md`.
- **Checks run:** `make check` passed (systemd unit verification skipped); `test-install.sh` in Debian 13 and Ubuntu 24.04 containers (amd64); the Debian 12 systemd join again. Seven deliberately broken copies of `install.sh` each fail the tests. Not run: Ubuntu and Alma with systemd, SELinux, arm64, a real server; the fixes were not reviewed again.

## 2026-12-30 — The installer takes a token (7.1)

- **Why:** ADR-137 of the controller. The owner started the step before phase 6 is merged and before ADR-137 is in the controller's `main` (CI was stuck).
- **Changed:** in a script a server hands out, `install.sh` takes the token as an argument or asks for it on `/dev/tty`, with the server's `@SERVER_AGENT_URL@` and `@SERVER_KEYS@` checked as a blob is; `--allow LINE` adds allow-list lines; lines without a blob or token on a joined host with the root service change only the list (also for standard input); an unknown argument is not printed. ADR-0016 amended.
- **Files:** `scripts/{install.sh,test-install.sh}`, `docs/deployment/systemd.md`, `docs/architecture/decisions/ADR-0016-join-with-one-paste.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** `make check` passed (systemd unit verification skipped). In a Debian 12 container with systemd (amd64), against `fakecontroller`, with a stand-in for `curl`: piped start with `sudo` asking for a password, typed token, Ctrl-C at the question, update, lines only, token as argument, no terminal. Not run: Ubuntu, Alma, real `curl`, SELinux, arm64, a real server, an independent security review.

## 2026-12-30 — Shellcheck warnings of the CI runner (6.3)

- **Why:** the deployment check of PR 69 failed: the runner's shellcheck is older than the local 0.11.0.
- **Changed:** `check_tools` is given the path it reads; the test's indirectly called stub also silences SC2317. No behaviour change.
- **Files:** `scripts/{install.sh,test-install.sh}`, `ChangeLogAI.md`.
- **Checks run:** `make check` passed (systemd unit verification skipped). The runner's shellcheck version was not run.

## 2026-12-30 — Review fixes for joining with one paste (6.3)

- **Why:** review of the phase branch.
- **Changed:** a refused allow-list line is named by its number, not quoted (a misplaced blob holds the enrolment token); notes and empty lines alone no longer install the root service; a failed lease renewal reports the reason since the restart. New tests run a whole join and a failed renewal in a repointed copy of `install.sh`, and check that `install-systemd.sh` keeps the rollback copy on a repeat install.
- **Files:** `internal/rootexec/{allowfile.go,allowfile_test.go}`, `scripts/{install.sh,test-install.sh}`, `ChangeLogAI.md`.
- **Checks run:** `make check` passed (systemd unit verification skipped); `scripts/test-install.sh` also in Ubuntu 24.04 and Debian 13 containers (amd64). Three deliberate breakages each fail the tests. Still not run: SELinux, arm64, a real controller, an independent security review.

## 2026-12-30 — Installer progress output and piped start (6.3)

- **Why:** the owner asked for progress output, relayed by another session: a silent run looks stuck. Two faults showed up for a piped run.
- **Changed:** `[INFO]`/`[WARN]`/`[ERROR]` lines with step numbers on stderr, a download bar and wait counter on a terminal, the reason during the wait, retry notices, a stall limit for GitHub downloads. Piped, the script no longer fails on `BASH_SOURCE`, never deletes `$0` and never reads standard input.
- **Files:** `scripts/{install.sh,test-install.sh}`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** `make check` passed at low load (systemd unit verification skipped); at load average 13, `TestReplacedAndRemovedCatalogsGiveTheirPlaceBack` ran past its 10 s limit under `-race` (no Go change here). The 6.3 container scenarios again on Debian 13, Ubuntu 24.04, AlmaLinux 9, and one failed join on a terminal. Piped start and cut-off script tested with stubs only.

## 2026-12-30 — One paste installs, joins and prepares (6.3)

- **Why:** ADR-135 §3–§5 of the controller and ADR-0016.
- **Changed:** `install.sh` takes the archive from GitHub or from a server that filled in `@SERVER_BASE@`/`@SERVER_SUMS@`; a blob always starts and waits for the join and one lease renewal, and says why not; the host ID comes from the state file; lines after the blob go into the marked block of the allow list; no token is left; missing tools are named with packages. New flag `--merge-allow-list` checks and merges the lines in Go with the protocol module's rules (beyond the step's listed files: the rules are Go). `install-systemd.sh` keeps the rollback copy when nothing changed. No wire change.
- **Behaviour changes:** a blob starts the service without `--start`; a failed first join disables the service and removes the token.
- **Files:** `scripts/{install.sh,install-systemd.sh,test-install.sh}`, `cmd/machinarchy-agent/{main.go,main_test.go}`, `internal/rootexec/{allowfile.go,allowfile_test.go}`, `docs/{security,runbook}.md`, `docs/deployment/systemd.md`, ADR-0016, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** `make check` passed (systemd unit verification skipped: no systemd-analyze); `make vuln` found nothing. In systemd containers on amd64 (Debian 13 systemd 257, Ubuntu 24.04 systemd 255, AlmaLinux 9 systemd 252) with a throwaway `fakecontroller` server: paste with lines, the same paste again, update, lines alone, a refused line, used token, another server, no answer, wrong clock, repeat install. Self security review of the diff. Not run: arm64, SELinux, the real controller, an independent review.

## 2026-12-30 — Accept a certificate signed by a pinned controller key (6.2)

- **Why:** ADR-135 §1 of the controller and ADR-0016: no certificate files and no CA file.
- **Changed:** a certificate named `machinarchy-agent-gateway` is judged by the pinned keys alone; others are checked as before; `machinarchy-pinned` is offered in ALPN. The two names are constants in `protocol/agentv1`; no message changed, no fixture or `ProtocolVersion` change.
- **Files:** `internal/transport/{transport.go,servercert.go,servercert_test.go,servercert_gateway_test.go}`, `internal/app/{app.go,app_test.go}`, `internal/fakecontroller/tls.go`, `protocol/agentv1/messages.go`, `docs/{protocol,configuration,security,runbook}.md`, `docs/deployment/systemd.md`, ADR-0016, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** tests written first (failed to build); `make check` passed (systemd unit verification skipped); `make vuln` found nothing; tests fail with the check taken out; a throwaway copy of the controller's `origin/main` with `servercert.go` of `.plan/162.1.patch` served its certificate over gRPC, and the agent accepted it with the pinned key and refused it with another. Security review by a subagent with fresh context: no vulnerability; its two test gaps (host name on the authority path, ALPN offer) were closed. Not run against a running 0.60.0 server.

## 2026-12-30 — ADR-0016 accepted

- **Why:** the owner accepted it.
- **Changed:** status only.
- **Files:** `docs/architecture/decisions/ADR-0016-join-with-one-paste.md`, `docs/architecture/decisions/ADR-0007-root-executor-service.md`, `ChangeLogAI.md`.
- **Checks run:** `git diff --check`. `make check` not run (documents only).

## 2026-12-30 — ADR-0016: join with one paste (6.1)

- **Why:** the agent will trust a certificate signed by a pinned key, and the installer will write lines into the root service's allow list.
- **Changed:** new ADR, status Proposed; ADR-0007 names it. No code.
- **Files:** `docs/architecture/decisions/ADR-0016-join-with-one-paste.md`, `docs/architecture/decisions/ADR-0007-root-executor-service.md`, `ChangeLogAI.md`.
- **Checks run:** relative links resolve; `git diff --check`; compared with the controller's ADR-135, ADR-133 §4 and `.plan/6.2.patch`. `make check` not run (documents only).

## 2026-12-30 — No controller version for the wrong-clock message

- **Why:** "0.14 or newer" is the agent's version; no released controller sends its time yet.
- **Changed:** the version was removed from the changelog entry. Text only.
- **Files:** `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** `git grep machinarchy-server-time origin/main` in `../machinarchy` finds nothing; `git diff --check`. `make check` not run.

## 2026-12-30 — Licensed under Apache 2.0

- The license changed from MIT to Apache 2.0 (`LICENSE`, `NOTICE`, the README, and `NOTICE` in the release archive), for its patent grant and because it gives no right to the name or logo. Releases made before this stay under MIT.

## 2026-12-30 — Say that `HTTPS_PROXY` works (5.5)

- **Why:** it did and was written nowhere.
- **Changed:** a section on `HTTPS_PROXY` and `NO_PROXY`. No code change.
- **Files:** `docs/configuration.md`, `ChangeLogAI.md`.
- **Checks run:** read the gRPC v1.86.0 proxy resolver and dialer and `internal/transport` (no custom dialer). Not tried here; the plan records that it was tried before.

## 2026-12-30 — Point to the controller's new document paths (5.5)

- **Why:** the controller moved `docs/operations.md` and `docs/runbook.md`.
- **Changed:** `docs/operator/agents.md` and `docs/operator/runbook.md`.
- **Files:** `README.md`, `docs/runbook.md`, `ChangeLogAI.md`.
- **Checks run:** both target files and the `agent-gateway` heading seen in the sibling checkout `../machinarchy`.

## 2026-12-30 — The systemd guide no longer names `agent.creds` (5.5)

- **Why:** the file is gone, so the two commands failed on it.
- **Changed:** `chown` and `chmod` name only the token file.
- **Files:** `docs/deployment/systemd.md`, `ChangeLogAI.md`.
- **Checks run:** `grep -rn agent.creds docs` finds nothing.

## 2026-12-30 — One log line for each task (5.5)

- **Why:** a task that succeeded, or was refused or cancelled, left nothing in the log.
- **Changed:** the dispatcher logs `operation finished` after the end of a task is saved: operation ID, capability, status, code, duration (none for a task that never started or ended by a restart). Never input or output. Tasks cancelled by `internal/app` when the identity is rejected get no line of their own.
- **Files:** `internal/dispatch/dispatch.go`, `internal/dispatch/catalog.go`, `internal/dispatch/dispatch_test.go`, `internal/dispatch/log_test.go`, `docs/runbook.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** the new test failed before the change; `go test -race ./internal/dispatch`; `make check` at the end of the step.

## 2026-12-30 — A wrong clock is said in words (5.4)

- **Why:** a host with a wrong clock logged only "not authorized".
- **Changed:** the refusal of `Renew` may carry the controller's time in the gRPC trailer `machinarchy-server-time` (form taken from controller 161.7, commit 4995211f, not yet in its `main`); the agent logs how far its clock is off. New constant `agentv1.ServerTimeTrailer`; no message or golden fixture changed, no version bump. The fake controller checks the skew of renewals as the controller does.
- **Files:** `protocol/agentv1/messages.go`, `internal/transport/transport.go`, `internal/transport/transport_test.go`, `internal/app/app.go`, `internal/app/clock_test.go`, `internal/fakecontroller/fakecontroller.go`, `docs/protocol.md`, `docs/runbook.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** the wrong-clock tests failed before the change; `make check`. Not run: against the real controller.

## 2026-12-30 — Whoever joins gets a new key (5.3)

- **Why:** a revoked agent came back with its old key, which the controller never lets in again, until somebody deleted the state file (ADR-134 §6 of the controller).
- **Changed:** a signed `unknown_agent` or `lease_revoked` replaces the key in the same write that clears the identity, also without a configured token, so a token added later works; with a token at start the agent reconnects with the new certificate and joins. Joining drops operations and catalogs of the old identity (noted in ADR-0015 A5; one test changed with it). No state-file field added. `install.sh` with a blob puts the old identity aside and restores it unless the host joins.
- **Files:** `internal/app/app.go`, `internal/app/rejoin_test.go`, `internal/app/offline_test.go`, `internal/fakecontroller/fakecontroller.go`, `scripts/install.sh`, `scripts/test-install.sh`, `docs/protocol.md`, `docs/runbook.md`, `docs/deployment/systemd.md`, `docs/architecture/decisions/ADR-0015-local-convergence.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** the three rejoin tests failed before the change. In a systemd 255 container (linux/amd64) with the real installer and a throwaway fake controller: fresh install, rejoin by new blob, rejoin by token file alone, wrong token and interrupted installer on a working host, and v0.13.5 reading the state. `make check`.

## 2026-12-29 — systemd no longer gives the agent up (5.2)

- **Why:** after six ends within 40 s the unit stayed off until somebody came.
- **Changed:** no start limit; the pause between restarts grows from 5 s to 60 s (systemd 254 and newer); exit code 78 still ends it. The verify script checks these settings also without systemd.
- **Files:** `deployments/systemd/machinarchy-agent.service`, `scripts/verify-systemd-unit.sh`, `docs/runbook.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** the new check failed before the unit change and passes after it. `make check`; `make systemd-verify` (systemd 255); the unit under systemd in containers with an agent that only exits: on 249 45 restarts in 240 s at 5 s, the two new keys logged as unknown; on 255 pauses grew to 60 s; on both, exit 78 left the unit failed.

## 2026-12-29 — Agents come back within half a minute after an outage (5.1)

- **Why:** gRPC waited up to two minutes between connection tries, the renewal up to one, the command stream up to 30 s.
- **Changed:** the longest waits are 15 s for a connection try (±20%) and for registration and renewal, and 10 s for reopening the command stream; a connection try is given at least 10 s (gRPC default 20 s). The waits stay random. `CHANGELOG.md` also gets the missing 0.13.5 heading.
- **Files:** `internal/transport/transport.go`, `internal/transport/transport_test.go`, `internal/app/app.go`, `internal/app/backoff_test.go`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** the new tests failed before the change; `make check`.

## 2026-12-29 — A stable release sets the controller's agent version

- **Why:** the owner does not want to edit `AGENT_REF` in the controller after each release.
- **Changed:** a `pin-controller` job writes the release tag to the `machinarchy` variable `MACHINARCHY_AGENT_REF`, with a token of a second GitHub App. The controller does not read the variable yet.
- **Files:** `.github/workflows/ci.yml`, `.github/WORKFLOWS.md`, `ChangeLogAI.md`.
- **Checks run:** actionlint v1.7.12 on `ci.yml`, YAML parse, `git diff --check`: pass. Not run: `zizmor` (not installed), `make check` (no code change), the job on GitHub.

## 2026-12-23 — ADR-0015 A6 no longer awaits approval

- **Why:** the sentence was merged with #55 on 2026-12-22 and is in 0.13.4, but still said "awaiting owner approval". The owner confirms the wording by merging this branch.
- **Files:** `docs/architecture/decisions/ADR-0015-local-convergence.md`, `ChangeLogAI.md`.
- **Checks run:** `make check` (systemd unit verification skipped: no `systemd-analyze`).

## 2026-12-23 — Only a tested commit is released; images are tagged after the scan

- **Why:** the release pull request and its merge both skipped every check, and `docker.yml` pushed the version tag and `latest` before the scan.
- **Changed:** every push runs every check; a `prepare` job stops a release of any other commit than the tested one; images are pushed by digest, scanned, signed, then tagged. Same approach as machinarchy 118.1, without its binaries-before-release change.
- **Files:** `.github/workflows/{ci,release,docker}.yml`, `.github/WORKFLOWS.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** actionlint v1.7.12 (after quoting one variable in `ci.yml`), the `prepare` script with a fake `gh` (four cases), `make check` (systemd unit verification skipped: no `systemd-analyze`). `zizmor` 1.33.1 (offline) reports the same five findings as before the change (three Dependabot cooldown, two `self-repository`) and none with machinarchy's rules. Not run: the workflows on GitHub, image tagging against a registry.

## 2026-12-23 — A cancel works while the disk is full

- **Why:** a command was saved before anything acted on it, so with a full disk a cancel did nothing and the work went on.
- **Changed:** when the save fails, a cancel still stops the running execution and marks the operation in memory so that a queued one does not start. The command stays unacknowledged. No wire or state-file change.
- **Files:** `internal/dispatch/{dispatch.go,disk_test.go}`, `docs/{protocol.md,runbook.md,security.md}`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** the two new tests failed before the change; `go test -race -count=10 -run Cancel ./internal/dispatch/`, `go test -race ./internal/dispatch/... ./internal/app/...`, `make check` (systemd unit verification skipped: no `systemd-analyze`); security review of the diff, no findings.

## 2026-12-22 — Stale comments and a removed setting no longer mentioned

- **Why:** the docs and the unit named `MACHINARCHY_AGENT_DRAIN_TIMEOUT`, which the agent refuses; one comment named NATS credentials; the comment of `valueOrFile` stood above `enrollmentToken`.
- **Changed:** comments and documentation text only; no behaviour change.
- **Files:** `docs/configuration.md`, `deployments/systemd/machinarchy-agent.service`, `internal/capabilities/services.go`, `internal/config/config.go`, `ChangeLogAI.md`.
- **Checks run:** `gofmt -l`, `go build ./...`, `go test ./internal/config/... ./internal/capabilities/...`, `golangci-lint run` on both packages, `make deployment-check`, `grep -rn DRAIN_TIMEOUT docs deployments` (no match). `make check` passed (systemd unit verification skipped: no `systemd-analyze`).

## 2026-12-22 — Released changelog entries are under version headings

- **Why:** every entry since the first release was still under `## Unreleased`.
- **Changed:** `CHANGELOG.md` entries are grouped under the first `v*` tag that contains their commit, newest first, dated by the tagged commit; no entry reworded or removed. `## Unreleased` is empty. No user-visible change.
- **Files:** `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** script comparing each entry's heading with the first tag whose `CHANGELOG.md` holds its first line (no mismatch); script comparing non-heading lines before and after (same set). Docs only: no build or tests run.

## 2026-12-22 — `AGENTS.md` no longer mentions NATS as the transport

- **Why:** the `internal/app` row and Required checks described a NATS transport; the agent uses the gRPC gateway.
- **Changed:** those two statements only; no rule changes. No user-visible change.
- **Files:** `AGENTS.md`, `ChangeLogAI.md`.
- **Checks run:** `grep -ni nats AGENTS.md` (no match). Docs only: no build or tests run.

## 2026-12-22 — A cancelled operation gives its place in the queue back

- **Why:** the queue was a channel of IDs that a cancel did not empty, so sends could block command handling and catalog scheduling.
- **Changed:** the queue is a list under the dispatcher lock with a signal to the workers; cancelled, replaced and removed operations are taken out of it, and nothing that adds to it can block. `queueMu` makes a state update and its queue change one step. Recovery queues the oldest first. No wire or state-file format change.
- **Files:** `internal/dispatch/{dispatch.go,catalog.go,queue_test.go,catalog_test.go,disk_test.go,privileged_test.go}`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** `go test -race -count=10` of the new tests in `internal/dispatch`, `make check`.

## 2026-12-22 — A forwarded task gets the time it was signed for

- **Why:** the agent cut a forwarded task at its own operation limit plus 15 s and reported `unknown` while the change went on as root.
- **Changed:** forwarded tasks are waited for the signed timeout plus 15 s; the local limit applies only to what the agent runs itself. No wire or state-file format change.
- **Files:** `internal/dispatch/{privileged.go,privileged_test.go,dispatch.go}`, `docs/{configuration,protocol,runbook}.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** `go test -race ./internal/dispatch/... ./internal/rootexec/...`, `make check` (systemd unit verification skipped: no `systemd-analyze`); a temporary test in an offline Debian 12 container (dispatcher → root executor service, default limits, `config.apply` of a package with a 330 s postinst) succeeded after 5m30s; not through a controller.

## 2026-12-22 — An unsaved start or result is saved later

- **Why:** one failed write lost a finished result, or left a queued operation that neither ran nor expired, until a restart.
- **Changed:** the worker keeps the start or result and tries again every republish interval, so at most one per worker is held; shutdown ends the wait (one last attempt for a result, none for a start). No wire or state-file format change.
- **Files:** `internal/dispatch/{dispatch.go,disk_test.go}`, `docs/runbook.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** `go test -race ./internal/dispatch/... ./internal/state/...`, `make check`.

## 2026-12-22 — A full disk does not stop the agent

- **Why:** a renewed lease that could not be saved ended the agent; systemd then gave up after 5 starts.
- **Changed:** the renewed lease is kept in memory (also used by the command stream and secret requests) and saved at a later renewal; a rejected identity stops the agent even if it cannot be cleared; the dispatcher retries recovery instead of staying unready, and an offline start releases held commands without blocking lease renewal. One sentence in ADR-0015 A6, awaiting owner approval. No wire or state-file format change.
- **Files:** `internal/app/{app.go,disk_test.go}`, `internal/dispatch/dispatch.go`, `docs/runbook.md`, `docs/architecture/decisions/ADR-0015-local-convergence.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** `go test -race ./internal/app/... ./internal/state/... ./internal/dispatch/...`, `make check`.

## 2026-12-22 — CI skips untested pull requests; grouped Dependabot updates

- **Why:** match the controller's CI where it saves work here.
- **Changed:** a `changes` job skips `verify`, `security` and `distributions` on pull requests that change only untested files; `ci-gate` needs it. Dependabot opens one pull request per ecosystem for minor and patch updates.
- **Files:** `.github/workflows/ci.yml`, `.github/dependabot.yml`, `.github/WORKFLOWS.md`, `ChangeLogAI.md`.
- **Checks run:** the detection script against sample file lists; YAML parse of both files. Not run on GitHub; `make check` not run (no code change).

## 2026-12-22 — Roadmap moved to `.plan/PLAN.md`

- **Why:** the same AI workflow layout as the controller repository.
- **Changed:** the roadmap path in `AGENTS.md`. Local-only, not in Git: the plan moved, `/next` and `/roadmap` updated, `/review` added.
- **Files:** `AGENTS.md`, `ChangeLogAI.md`.
- **Checks run:** search for old `PLAN.md` paths. No code checks (documentation only).

## 2026-12-22 — Local convergence survives an offline restart (ADR-0015 amendment)

- **Why:** after a restart no catalog ran until a lease renewal succeeded.
- **Changed:** with local convergence on, one renewal attempt at start, then an offline dispatcher that runs only catalogs and sends nothing until a renewal (`Options.Offline`, `Release`); a rejected identity clears identity and catalogs and cancels queued operations (`ForgetIdentity`); results of a previous identity are sent last. No wire or state-file format change.
- **Files:** `internal/app/{app.go,offline_test.go}`, `internal/dispatch/{dispatch,catalog,catalog_test,offline_test}.go`, `internal/fakecontroller/fakecontroller.go` (`RenewError`), `docs/{runbook,protocol}.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** `make check`.

## 2026-12-22 — ADR-0015 amendment accepted

- **Why:** the owner accepted the amendment (restart while the controller is unreachable) as written.
- **Changed:** its status, from Proposed to Accepted. Not implemented yet.
- **Files:** `docs/architecture/decisions/ADR-0015-local-convergence.md`, `ChangeLogAI.md`.
- **Checks run:** review of the diff. No code checks (documentation only).

## 2026-12-22 — Proposed ADR-0015 amendment: restart while the controller is unreachable

- **Why:** after a restart the agent runs no catalog until a lease renewal succeeds, contrary to ADR-0015 D8.
- **Changed:** amendment section, marked Proposed; no code.
- **Files:** `docs/architecture/decisions/ADR-0015-local-convergence.md`, `ChangeLogAI.md`.
- **Checks run:** review of the diff against the step's acceptance list. No code checks (documentation only).

## 2026-12-14 — Go 1.27.5 and golang.org/x/net 0.64.0

- **Why:** CI `govulncheck` failed on GO-2026-7052, GO-2026-7051 and GO-2026-7038 (standard library and `x/net`).
- **Changed:** `go.mod` requires `go 1.27.5` (toolchain line dropped), `x/net` 0.64.0, builder image `golang:1.27.5-bookworm` by digest, README. `protocol/go.mod` stays at `go 1.27.0`.
- **Files:** `go.mod`, `go.sum`, `Dockerfile`, `README.md`, `CHANGELOG.md`.
- **Checks run:** `make check` passes; `GOTOOLCHAIN=go1.27.5 make vuln` passes. The Docker image builds.

## 2026-12-14 — Local runs no longer collide in the replay window (ADR-0015 D5)

- **Why:** a new catalog runs at once and again at its offset slot (a late run does the same). When both fell in one half-interval replay slot, the root service refused the second as `replayed`, which counted as a failed run and skipped an interval (found by the controller's local-convergence e2e).
- **Changed:** the scheduler waits for the next replay slot; the last run time per catalog is kept in memory, so the strictly decoded state file is unchanged and an older agent can still read it. Test `TestRunsNeverShareAReplayWindow`; ADR-0015, `CHANGELOG.md`.
- **Files:** `internal/dispatch/{dispatch,catalog,catalog_test}.go`, ADR-0015, `CHANGELOG.md`.
- **Limitations:** after an agent restart, one run can still be refused.
- **Checks run:** `make check` passes (`systemd-analyze` unavailable, so unit verification was skipped). The new test fails without the change. Not run: `make vuln`, a real systemd host.

## 2026-12-09 — Catalogs are not pinned to a fingerprint (ADR-0015 D9)

- **Why:** a catalog held fixed planned fingerprints, so a run could only repair drift that recurred in exactly the planned state; any other drift failed `stale_plan` (found while planning the controller side, machinarchy roadmap 71.2).
- **Changed:** `configv1.DecodeCatalogInput` (items without fingerprints; one with a fingerprint is refused); `providers.Request.Unpinned`, set by the root service for catalog runs; the dispatcher validates installed catalogs with `DecodeCatalogInput`; tests (`TestDecodeCatalogInput`, `TestCatalogRepairsAnyDriftAndRefusesFingerprints`, helpers); ADR-0015 D9, `docs/protocol.md`, `CHANGELOG.md`.
- **Files:** `protocol/configv1/tasks.go`, `internal/providers/providers.go`, `internal/rootexec/{config,service}.go`, `internal/dispatch/catalog.go`, tests, docs.
- **Limitations:** breaking for catalogs made for v0.13.0 (none are issued yet: the controller side is not built).
- **Checks run:** `make check`: pass. Not run: `make vuln`, a real systemd host, an end-to-end run against a gateway.

## 2026-12-09 — Local convergence from signed catalogs (ADR-0015)

- **Added:** `agentv1.Catalog` (kind `catalog`), commands `catalog.install` and `catalog.remove`, result fields `catalog_id`, `catalog_revision`, `dropped_results`, `catalog_suspended`; golden fixtures; state `catalogs` and `dropped_results` (omitted when empty); dispatcher keeps up to 4 catalogs, schedules one run per interval slot at a per-agent offset through the privileged path, suspends after 3 failed or 6 changing runs, bounds unreported local results to 32 and reports a gap; the root executor service opens a catalog envelope itself, refuses it after expiry and records one run per half-interval slot in its replay ledger; opt-in `MACHINARCHY_AGENT_LOCAL_CONVERGENCE_ENABLED`; ADR-0015, `docs/`, `AGENTS.md`, `CHANGELOG.md`.
- **Files:** `protocol/agentv1/`, `internal/state/`, `internal/dispatch/`, `internal/rootexec/`, `internal/config/`, `internal/app/app.go`, `docs/`, `AGENTS.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Limitations:** expiry uses the host clock; an offline host keeps applying until the catalog expires; no secret items; the controller side (delivery, acknowledging local results, pinning this release) is controller roadmap 71.2; the app wiring is covered by dispatcher and root-service tests, not by an end-to-end test against a gateway.
- **Checks run:** `make check`: pass (one earlier full run had a failing dispatch test under load that did not reproduce in three later runs; cause not identified). Not run: `make vuln`, `make distro-test`, a real systemd host, an end-to-end run against a gateway.

## 2026-12-09 — Item dependencies (ADR-0014)

- **Decided (owner, in machinarchy):** ADR-084 accepted with the proposed answers (controller roadmap 56.2); this is its agent side (56.3).
- **Added:** `requires` on `configv1.Item` and `TaskItem` (16 per item, 256 per document or task; unknown target, self, duplicate and cycle refused); `configv1.Order`; status `skipped`, class `dependency_failed` and `blockedBy` on results; `providers.Run` runs in dependency order, skips dependents of a failed, unknown, not-run or skipped item in an apply and reports in input order; JSON Schema, fixtures, ADR-0014 and `docs/protocol.md`.
- **Files:** `protocol/configv1/`, `internal/providers/`, `docs/`, `AGENTS.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Limitations:** edges inside one task only; no parallelism or conditions; `requires` is not part of fingerprints.
- **Checks run:** `make check`: pass (`systemd-analyze` skipped on macOS; the provider tests use a fake type, not a real host). Not run: `make vuln`, `make distro-test`, arm64.

## 2026-12-09 — `ci-gate` job as the only required check

- **Changed:** `ci.yml` has a `ci-gate` job that needs `verify`, `security` and `distributions` and fails when one failed or was cancelled; `WORKFLOWS.md` says to require only it.
- **Why:** the ruleset required push-only jobs (release, image publish, scan, sign) that never report on a pull request, so pull requests waited forever.
- **Files:** `.github/workflows/ci.yml`, `.github/WORKFLOWS.md`, `ChangeLogAI.md`.
- **Checks run:** YAML parse of `ci.yml`. **Not run:** actionlint, and no run on GitHub yet. The live ruleset still lists the old checks until `protect` is re-run after this merges.

## 2026-12-09 — Block releases on a cancelled check

- **Changed:** the release job and `publish-image` do not run when a job they need ends as `cancelled`.
- **Why:** `!failure()` alone lets a single cancelled check through.
- **Files:** `.github/workflows/ci.yml`, `ChangeLogAI.md`.
- **Checks run:** YAML parse of `ci.yml`. **Not run:** actionlint, and no cancelled or release run on GitHub.

## 2026-12-09 — Skip CI checks on release merges

- **Changed:** a push to `main`, `beta` or `alpha` whose commit is `chore(<branch>): release …` skips `verify`, `security` and `distributions` and goes straight to the release. `publish-image` and the image scan and sign jobs state their own status conditions so the skipped checks do not skip them.
- **Why:** the release pull request already ran them (about 3 minutes repeated).
- **Files:** `.github/workflows/{ci,release,docker}.yml`, `.github/WORKFLOWS.md`, `ChangeLogAI.md`.
- **Checks run:** YAML parse of the workflows. **Not run:** actionlint, and no run on GitHub.
- **Limitations:** safe only with required, up-to-date status checks; the `main` ruleset listed none on 2026-12-09.

## 2026-12-09 — `user` and `group` item types (ADR-0013)

- **Decided (owner):** ADR-0013 accepted as proposed (controller roadmap E4, 55.1).
- **Added:** `protocol/configv1` types, specs, schemas and fixtures; `internal/providers` `user` and `group` providers; `internal/rootexec` scope lines for both, and `config.apply group` lines as the grant of memberships, also for a plan.
- **Security:** protected accounts and groups are refused whatever the scope says; no password, key or home directory is touched.
- **Files:** `protocol/configv1/`, `internal/providers/`, `internal/rootexec/`, `internal/schemacheck/`, `scripts/test-distributions.sh`, `AGENTS.md`, `README.md`, `CHANGELOG.md`, `docs/`.
- **Limitations:** accounts created with `system: true` cannot be removed by an item; local accounts only.
- **Checks run:** `make check`: pass (`systemd-analyze` skipped on macOS); `make vuln`: pass; `make distro-test` on Debian 12 and 13, Ubuntu 24.04 and 26.04 and Rocky Linux 9, linux/amd64 only: pass; 30 s fuzz of the document and task input parsers: pass; the account tools by hand under the unit's protections as a transient unit on Debian 12 and Rocky Linux 9: pass. Not run: arm64, and a task through the installed executor unit.

## 2026-12-09 — ADR-0012 D3 amended

- **Docs and a comment:** the owner accepted that `enable` and `disable` reload systemd. No behaviour change.
- **Files:** ADR-0012, `internal/providers/service.go`, `ChangeLogAI.md`.
- **Checks run:** `make check`: pass (`systemd-analyze` skipped on macOS). Distribution tests: not rerun.

## 2026-12-09 — `service` item type (controller roadmap 54.1, ADR-0012)

- **Added:** `configv1.TypeService`, its spec, schema, `service` namespace and fixtures; the `systemctl` provider; exact-name scope lines; harness and as-root cases. ADR-0012 accepted by the owner (D1–D8). The distribution tests now boot systemd as PID 1 in `--privileged` containers, from images that get systemd installed first.
- **Why:** controller roadmap E3.
- **Files:** `protocol/configv1`, `internal/{providers,rootexec,schemacheck}`, `scripts/test-distributions.sh`, ADR-0012, `AGENTS.md`, `README.md`, `CHANGELOG.md`, `docs/{protocol,security}.md`, `docs/deployment/systemd.md`, `ChangeLogAI.md`.
- **D3 amended:** `enable`/`disable` reload systemd; with `--no-reload`, Debian 13 reported the unit as needing a reload and the item failed.
- **Limitations:** only direct unit relations are checked; not tried under the executor unit's hardening or on a real host; the controller's 60-second default is not changed here. Not pushed or released.
- **Checks run:** `make check` (`systemd-analyze` skipped on macOS), `make distro-test` on all five distributions (amd64), `make vuln`, `make fuzz FUZZTIME=20s`: pass. `make gosec`: reports findings, in the new path only the annotated program start. arm64 distribution tests and CI: not run.

## 2026-12-09 — Proposed the `service` item type (ADR-0012)

- **Docs only:** a proposal for the owner (controller roadmap 54.1). No service item support is implemented.
- **Files:** `docs/architecture/decisions/ADR-0012-service-item-type.md`, `ChangeLogAI.md`.
- **Checks run:** `git diff --check`: pass. `make check`: not run (no code changed).

## 2026-12-08 — Distribution tests clean up their rpm packages in CI

- **Changed:** the rpm fixture builder gives its files to the calling user (`OWNER`), also when the build fails.
- **Why:** on a Linux runner the files belonged to root, so removing the work directory failed the job after every test had passed.
- **Files:** `scripts/{build-rpm-fixtures,test-distributions}.sh`, `ChangeLogAI.md`.
- **Checks run:** the failure reproduced and the fix confirmed in a Docker volume as uid 1001; `make distro-test` (amd64): pass. CI with this change: not run.

## 2026-12-08 — `package` item type (controller roadmap 53.1, ADR-0011)

- **Added:** `configv1.TypePackage`, its spec, schema, `package` namespace and fixtures; the apt/dnf provider; exact-name scope lines; harness and as-root cases with local test packages. ADR-0011 accepted by the owner (D1–D8). The `item-type-unknown` fixture now uses `cron`.
- **Why:** controller roadmap E2.
- **Files:** `protocol/configv1`, `internal/{providers,rootexec,schemacheck}`, `scripts/{test-distributions,build-rpm-fixtures}.sh`, ADR-0011, `AGENTS.md`, `README.md`, `CHANGELOG.md`, `docs/{protocol,security}.md`, `docs/deployment/systemd.md`, `ChangeLogAI.md`.
- **Limitations:** the rpm test packages are built with network access; dnf results depend on its English summary; not tried on a real systemd host under the executor unit's hardening; the controller's 60-second default for configuration tasks is not changed here. Not released.
- **Checks run:** `make check` (`systemd-analyze` skipped on macOS), `make distro-test` on all five distributions (amd64), `make vuln`: pass. `make gosec`: fails, as it ignores `nolint` annotations; in the new code it flags only the annotated fixed-path program start and the dnf configuration read. arm64 distribution tests and CI: not run.

## 2026-12-08 — Proposed the `package` item type (ADR-0011)

- **Docs only:** a proposal for the owner. No package support is implemented.
- **Why:** `AGENTS.md` requires an accepted decision before package management.
- **Files:** `docs/architecture/decisions/ADR-0011-package-item-type.md`, `ChangeLogAI.md`.
- **Checks run:** `git diff --check`. `make check` and tests: not run (no code changed).

## 2026-12-08 — Longer stop timeout in the dispatcher tests

- **Changed:** the test harness waits one minute, not 10 seconds, for the dispatcher to stop.
- **Why:** `TestQueuedPrivilegedCommandsAreBoundedInBytes` failed in CI with `dispatcher did not stop`, most likely from slow state writes under the race detector (inferred, not profiled).
- **Files:** `internal/dispatch/dispatch_test.go`, `ChangeLogAI.md`.
- **Checks run:** `make check` (`systemd-analyze` skipped on macOS), `go test -race -count=3 ./internal/dispatch`, `git diff --check`: pass. The CI failure was not reproduced locally; CI with this change: not run.

## 2026-12-08 — CI fixes moved onto current main

- **Docs only:** the three CI entries below were cherry-picked from `ai/p52-directory` after #28 merged.
- **Checks run on this branch:** `make check` (`systemd-analyze` skipped on macOS), YAML parse, `git diff --check`: pass. The image build and scan were not rerun here; `actionlint` and CI: not run.

## 2026-12-08 — One CI concurrency group per push

- **Changed:** `ci.yml` groups pull requests by number and pushes by run, as machinarchy does.
- **Why:** a waiting run on `main` could be replaced, leaving that commit unchecked and without an image.
- **Files:** `.github/workflows/ci.yml`, `ChangeLogAI.md`.
- **Checks run:** YAML parse, `git diff --check`: pass. `actionlint` and CI: not run.
- **Limitations:** `release.yml` still serializes release jobs in one group, where a waiting job can be replaced.

## 2026-12-08 — Make the image pass its scan

- **Changed:** the runtime stage runs `apt-get upgrade`; Trivy uses `ignore-unfixed`, by owner decision.
- **Why:** the scan failed on 10 CVEs, 7 without a Debian fix, so nothing would be signed.
- **Files:** `Dockerfile`, `.github/{workflows/docker.yml,WORKFLOWS.md}`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** local `linux/amd64` build, `--version`, image user, `systemctl --version`, Trivy 0.70.0 (CRITICAL, HIGH, ignore unfixed): 0 findings; `make deployment-check` (`systemd-analyze` skipped on macOS), YAML parse, `git diff --check`: pass. arm64, a live D-Bus host and CI: not run.
- **Limitations:** unfixed CVEs, including CRITICAL CVE-2023-45853 (`zlib1g`), no longer block or get reported. Runtime packages now depend on the build date.

## 2026-12-08 — Gate, scan and sign the container image

- **Changed:** `ci.yml` calls `docker.yml` after `verify`, `security`, `distributions` and the release job; the `main`/`v*` push triggers are gone. The image gets an SBOM and provenance, a Trivy scan and a Cosign signature; write permissions are per job; Dependabot watches the Dockerfile.
- **Why:** images were published without waiting for CI, unscanned and unsigned; brings the agent in line with machinarchy.
- **Files:** `.github/{workflows/{ci,docker,release}.yml,dependabot.yml,WORKFLOWS.md}`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** YAML parse, `shellcheck` on the `docker.yml` run blocks, the tag-selection script for a main build, stable, beta and invalid tags, `make deployment-check` (`systemd-analyze` skipped on macOS), `git diff --check`: pass. A local `linux/amd64` image build and `--version`: pass. Trivy 0.70.0 on it (CRITICAL, HIGH): **fail**, 26 package findings (10 CVEs) in Debian 12.15 packages, none in the agent binary; 3 CVEs have a fixed version, 7 do not. `actionlint`, arm64, Cosign and a CI run: not run.
- **Limitations:** the scan runs after the push, so a failing image stays tagged but unsigned. With the current base image the scan fails, so no image would be signed; not yet addressed.

## 2026-12-08 — `directory` item type (controller roadmap 52.2, ADR-0010)

- **Added:** `configv1.TypeDirectory`, its spec, JSON Schema and fixtures; the `directory` provider with harness cases. ADR-0010 accepted by the owner (D1–D5).
- **Why:** machinarchy vision E1.
- **Files:** `protocol/configv1`, `internal/{providers,schemacheck}`, ADR-0010, `AGENTS.md`, `README.md`, `CHANGELOG.md`, `docs/{protocol,security}.md`, `ChangeLogAI.md`.
- **Checks run:** `make check` (`systemd-analyze` skipped on macOS), `make vuln`, `golangci-lint` for linux on `internal/providers`, 30 s of `FuzzDecodeDocument`, `providers` tests in a Linux container as root and as `nobody`, `make distro-test` with the local `debian:bookworm-slim` and `ubuntu:24.04` images (amd64): pass. Debian 13, Ubuntu 26.04, Rocky 9, arm64, the pinned digests and CI: not run.
- **Not done:** the controller side (52.3); a release; an independent review; a real systemd host.

## 2026-12-08 — ADR-0010 proposed: the `directory` type (controller roadmap 52.2)

- **Docs only:** proposed, not accepted; nothing implemented.
- **Files:** ADR-0010, `ChangeLogAI.md`.
- **Checks run:** `git diff --check`.

## 2026-12-08 — Provider harness on the supported distributions (controller roadmap 52.2, first part)

- **Added:** `TestProvidersTwice` applies every item type twice and fails for a type without cases; `scripts/test-distributions.sh` runs it and the root `file` test offline on Debian 12/13, Ubuntu 24.04/26.04 and Rocky 9; CI job `distributions` (amd64, arm64), required before a release. `make distro-test` replaces `make container-test`.
- **Why:** machinarchy vision E1 and ADR-067.
- **Files:** `internal/providers/{harness_test.go,container_test.go}`, `scripts/test-distributions.sh`, `Makefile`, `.github/{workflows/ci.yml,WORKFLOWS.md}`, `ChangeLogAI.md`.
- **Checks run:** `make check` (`systemd-analyze` skipped on macOS), `shellcheck`, `golangci-lint` for linux on `internal/providers`: pass; `make distro-test` with the local `debian:bookworm-slim` and `ubuntu:24.04` images, amd64: pass. Debian 13, Ubuntu 26.04, Rocky 9, arm64 and the pinned digests: not run.
- **Not done:** the `directory` type; a CI run.

## 2026-12-08 — ADR-0009 accepted (controller roadmap 50.2)

- **Docs only:** the owner accepted D1–D6.
- **Files:** ADR-0009, `ChangeLogAI.md`.
- **Checks run:** `git diff --check`. No code change, so no tests run.

## 2026-12-08 — Secret values for configuration tasks (controller roadmap 50.2, ADR-0009)

- **Added:** salted secret bindings in the task input; the `Secrets` gateway method and its fetch by the resident agent; the secret line of `exec --stdio` and of the executor socket; `file` content from a secret, mode `0600` by default.
- **Why:** machinarchy ADR-079 §3.
- **Files:** `protocol/{agentv1,configv1}`, `internal/{app,dispatch,ephemeral,forward,providers,rootexec,state,transport,fakecontroller}`, `CHANGELOG.md`, `docs/{protocol,security}.md`, ADR-0008, ADR-0009, `ChangeLogAI.md`.
- **Checks run:** `make check` (`systemd-analyze` skipped on macOS), `make vuln`, `make container-test`, 30 s of `FuzzDecodeTaskInput`. With the controller in `go.work`, its `hostaccess` and `domain` tests pass; its `TestProtocolGoldenFixtures` fails until it verifies the two new fixtures (50.3).
- **Not done:** the controller side (50.3); masking of results beyond providers not echoing values; an independent review; a real systemd host.

## 2026-12-07 — Queued privileged input stored once; leak test (controller roadmap 48.1)

- **Changed:** the resident agent keeps a waiting privileged operation as its signed envelope only, not also its input; the 8 MiB bound counts envelopes.
- **Added:** `internal/rootexec/leak_test.go`: configuration tasks, including failing and abandoned ones, leave no goroutine or open file behind.
- **Files:** `internal/dispatch/{dispatch.go,privileged.go,privileged_test.go}`, `internal/rootexec/leak_test.go`, `ChangeLogAI.md`.
- **Checks run:** `make check` (`systemd-analyze` skipped on macOS), `make vuln`, `make container-test`; `providers`, `rootexec` and `dispatch` tests in a Linux container; the leak test fails with an injected goroutine leak and an injected file leak.
- **Not covered:** a soak test of the resident agent; heap growth is not asserted.

## 2026-12-07 — Self-review fixes for the configuration tasks (controller roadmap 48.1)

- **Why:** a review of the branch by its own author found these.
- **Fixed:** `file` items now refuse the agent's rollback copies (`/usr/local/lib/machinarchy-agent`) and polkit rule; applies are serialized by a lock in the executor state; unexpected item errors are logged as an error number, not with the path; the agent bounds queued privileged commands to 8 MiB; `docs/security.md` no longer implies content cannot be tested.
- **Files:** `internal/providers/{file.go,providers.go,file_test.go}`, `internal/rootexec/{config.go,config_test.go}`, `internal/dispatch/{dispatch.go,privileged.go,privileged_test.go}`, `docs/{security,protocol}.md`, `ChangeLogAI.md`.
- **Checks run:** `make check` (`systemd-analyze` skipped on macOS), `make vuln`, `make container-test`; `providers`, `rootexec` and `dispatch` tests in a Linux container as root.
- **Not done:** an independent review; a real systemd host.

## 2026-12-07 — `unchanged` before `stale_plan` confirmed (controller roadmap 48.1)

- **Docs only:** the owner kept the behaviour; the ADR-0008 note records it and the controller's provider contract was amended.
- **Files:** ADR-0008, `ChangeLogAI.md`.
- **Checks run:** `git diff --check`. No code change, so no tests run.

## 2026-12-07 — `file` provider and configuration tasks (controller roadmap 48.1, ADR-0008)

- **Added:** `internal/providers` (task runner and `file` provider); `config.observe`/`config.apply` in the root executor service with host scope lines; the resident agent forwards them (envelope up to 192 KiB, removed when done); `make container-test`.
- **Unchanged:** `exec --stdio` already forwards any privileged request. No unit or installer change.
- **Decisions beyond the ADR:** see its implementation notes (`unchanged` before `stale_plan`, 16 MiB existing-file bound, local accounts, ACLs).
- **Files:** `internal/providers/`, `internal/rootexec/{config.go,config_test.go,service.go,files.go}`, `internal/dispatch/privileged{,_test}.go`, `Makefile`, `AGENTS.md`, `README.md`, `CHANGELOG.md`, `docs/{protocol,security}.md`, `docs/deployment/systemd.md`, the ADR, `ChangeLogAI.md`.
- **Checks run:** `make check` (`systemd-analyze` skipped on macOS), `make vuln`, `make container-test`; `providers`, `rootexec` and `dispatch` tests in a Linux container as root, `providers` and `rootexec` also as `nobody`.
- **Not run:** a real systemd host with the socket unit; the installer; the controller (49.1); CI; release.

## 2026-12-07 — Protocol types of the configuration tasks (controller roadmap 48.1, ADR-0008)

- **Added:** `configv1.TaskInput`/`DecodeTaskInput`, `TaskOutput` with statuses, error classes and bounds; `agentv1.TaskConfigObserve`/`TaskConfigApply`. Additive; `ProtocolVersion` stays 1. No executor offers the tasks yet.
- **Files:** `protocol/configv1/{tasks.go,tasks_test.go,doc.go}`, `protocol/agentv1/privileged.go`, `Makefile`, `docs/protocol.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** `go test ./...` in `protocol/`, 30 s of `FuzzDecodeTaskInput`, `go vet ./...`, `golangci-lint run` in `protocol/`.

## 2026-12-07 — Proposed ADR-0008: configuration tasks and the `file` provider (controller roadmap 48.1)

- **Why:** `AGENTS.md` allows file management only through an ADR.
- **Files:** `docs/architecture/decisions/ADR-0008-configuration-tasks-and-the-file-provider.md`, `ChangeLogAI.md`.
- **Accepted:** by the owner on 2026-12-07, D1–D6 as proposed.
- **Checks run:** `git diff --check`. Not run: `make check` (no code change).

## 2026-12-07 — Configuration document types, `configv1` (controller roadmap 47.1)

- **Why:** the controller and the executor must validate the same `config/v1` shape (controller ADR-077 §3, ADR-079 §1).
- **Added:** `protocol/configv1` (types, strict decoder, validation, target key, JSON Schemas, fixtures, fuzz target); `internal/schemacheck` checks the schemas with `github.com/santhosh-tekuri/jsonschema/v6` v6.0.3, a test-only dependency of the root module. The protocol module still has no `require`. No capability, task or wire change.
- **Decisions beyond the spec:** a document needs at least one item; the JSON Schemas cannot express duplicates, byte limits or integer spelling, so those fixtures are marked `schemaAccepts`.
- **Not done:** release and `protocol/v0.2.0` tag (owner).
- **Files:** `protocol/configv1/`, `internal/schemacheck/`, `Makefile`, `go.mod`, `go.sum`, `docs/protocol.md`, `AGENTS.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** `make check` (`systemd-analyze` skipped on macOS), `make vuln`, 90s of `FuzzDecodeDocument`, `git diff --check`. Not run: CI, controller compatibility (47.2 is not written).

## 2026-12-07 — Releases act as a GitHub App

- **Why:** release commits made with a personal token are unsigned, and releases depended on that token.
- **Changed:** `release.yml` creates short-lived GitHub App tokens for Release Please and for the asset upload; `MY_GITHUB_TOKEN` is no longer used. The App and the `RELEASE_APP_CLIENT_ID` and `RELEASE_APP_PRIVATE_KEY` secrets must exist before this is merged.
- **Files:** `.github/workflows/release.yml`, `.github/workflows/ci.yml`, `.github/WORKFLOWS.md`, `ChangeLogAI.md`.
- **Checks run:** both workflow files parse as YAML. Not run: `actionlint` (not installed), the workflows, `make check` (no code change).

## 2026-12-07 — CI fix: shellcheck SC2015 in install.sh (branch ai/p46-root-executor)

- **Why:** CI's `shellcheck` failed on an `A && B || die` line; the local 0.11.0 does not report it. Rewritten as an `if`; same behaviour.
- **Files:** `scripts/install.sh`, `ChangeLogAI.md`.
- **Checks run:** `make check` (`systemd-analyze` skipped on macOS); the option refusals in a container with stubbed tools; unit verification as a non-root user with systemd 255 in a container. Not run: CI's `shellcheck` version.

## 2026-12-07 — Roadmap 46.1: open checks closed (branch ai/p46-root-executor)

- **Docs only:** a second security review, of `93d6bdb`, found no new vulnerability and two low points: `HOME=/root` is unwritable under `ProtectHome=true` (confirmed, now documented; behaviour unchanged), and an installer run replaces a unit an operator masked by hand (not reproduced, unchanged). The duplicate section number in the systemd guide is fixed, with its links.
- **Files:** `docs/deployment/systemd.md`, `docs/configuration.md`, `README.md`, `ChangeLogAI.md`.
- **Checks run:** `make check` (`systemd-analyze` skipped on macOS), protocol tests, `make vuln`; `scripts/verify-systemd-unit.sh` with systemd 255 in a container, no diagnostics; under arm64 emulation on amd64, the binary's `--version` and the `rootexec`, `ephemeral` and `dispatch` tests as root; `ProtectHome=true` with `systemd-run` in a container; `git diff --check`.
- **Not run:** arm64 hardware or an arm64 systemd host; `install.sh` against a published release; the controller; CI.

## 2026-12-07 — Roadmap 46.1: real systemd VM test (branch ai/p46-root-executor)

- **Docs only:** result of the host test on a disposable VirtualBox VM (Ubuntu 24.04.5, kernel 6.8, systemd 255, amd64), with release archives built from `93d6bdb`; the VM was deleted afterwards.
- **Files:** `docs/deployment/systemd.md`, `ChangeLogAI.md`.
- **Checks run:** 80 passing cases: the 59 of the container test; `install.sh --privileged` with a blob, its upgrade and `--rollback --privileged` (`curl` stubbed to serve local archives); real SSH sessions (root task, replay, a killed session stopping the program and its child); leftover programs killed and `/tmp` private; `MaxConnections` (ninth connection dropped by systemd, nothing ran, sender exit 1 with no reply); `RuntimeMaxSec` lowered to 5 s (program killed, reply `cancelled`, exit code 143); reboot (socket and agent back, replay still refused). `git diff --check`.
- **Not run:** `install.sh` downloading a published release; arm64 execution; physical hardware; another distribution or systemd version; the controller; CI; `make systemd-verify`.

## 2026-12-07 — Roadmap 46.1 security review follow-ups (branch ai/p46-root-executor)

- **Why:** a security review found nothing high or medium; these are its smaller points, accepted by the owner.
- **What:** the allow-list template works when a line is uncommented and marks `executor.upgrade` as root-equivalent; a plain upgrade no longer re-enables the socket; a ledger entry appears only with its expiry set; root programs get a fixed environment (a caller-controlled `REMOTE_ADDR` was **not** reproduced on systemd 255); unsigned replies documented.
- **Files:** `scripts/install-systemd.sh`, `internal/ephemeral/{statedir.go,privileged_test.go}`, `internal/rootexec/{service.go,service_test.go}`, `docs/{security.md,deployment/systemd.md}`, ADR-0007, `ChangeLogAI.md`.
- **Checks run:** `make check`, protocol tests, `make vuln`, golangci-lint for linux amd64 and arm64, Linux container tests (root: all; uid 1000: `rootexec`, `ephemeral`), and the systemd 255 container test with 59 passing cases including the new ones. Not run: a real systemd host, a real SSH session, arm64 execution, fuzzing (protocol unchanged), CI.

## 2026-12-07 — Roadmap 46.1: root executor service (branch ai/p46-root-executor)

- **Why:** machinarchy ADR-075 §4; the owner accepted ADR-0007 with D1–D4 as proposed.
- **What:** `privileged`/`host_id` wire fields, codes and the tasks `executor.probe`, `executor.upgrade`; the root service (`internal/rootexec`, `machinarchy-agent executor --socket-activated`); forwarding from the resident agent and `exec --stdio` (`internal/forward`); socket and service units; `install.sh --privileged`, uninstall, `--rollback --privileged`, packaging.
- **Files:** `protocol/agentv1/{messages.go,exec.go,privileged.go,*_test.go,testdata/privileged_*}`, `internal/{rootexec,forward}/`, `internal/ephemeral/{ephemeral.go,attached.go,privileged.go,root.go,privileged_test.go}`, `internal/dispatch/{dispatch.go,privileged.go,privileged_test.go}`, `internal/{state/state.go,app/app.go}`, `cmd/machinarchy-agent/{main.go,executor.go}`, `deployments/systemd/machinarchy-executor{.socket,@.service}`, `scripts/{install,install-systemd,uninstall-systemd,rollback-systemd,package-release,test-install,test-release-package,verify-systemd-unit}.sh`, `Makefile`, `AGENTS.md`, ADR-0007, `docs/{protocol,security,runbook,configuration}.md`, `docs/deployment/systemd.md`, `README.md`, `SECURITY.md`, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** `make check` passes (`systemd-analyze` not installed on macOS, skipped there); `cd protocol && go test ./...` passes; `make vuln` finds nothing; golangci-lint for linux/amd64 and arm64; six protocol fuzz targets 20 s each; Linux amd64 container tests as root (all packages) and uid 1000 (race). Privileged Docker container with systemd 255 (Ubuntu 24.04), no network: install, socket and file modes, unit verification, the resident agent against the fake controller over TLS, `exec --stdio` as a login user, every refusal, `executor.upgrade`, rollback, installer upgrade, uninstall and purge.
- **Not run:** a real (non-container) systemd host or VM; an SSH session (the executor ran under `runuser`); `install.sh` downloading a published release; arm64 execution; `RuntimeMaxSec` and `MaxConnections` limits; the controller; CI; `make systemd-verify`.

## 2026-12-07 — ADR-0007 proposed: root executor service (branch ai/p46-root-executor)

- **Docs only:** machinarchy ADR-075 §4 adds root-running scope, which `AGENTS.md` allows only through an ADR. Proposed, with four decisions for the owner (D1–D4). No code until accepted.
- **Files:** `docs/architecture/decisions/ADR-0007-root-executor-service.md`, `ChangeLogAI.md`.
- **Checks run:** `git diff --check` only. Not run: `make check`, protocol tests, `make vuln`, a systemd host test (no code change).

## 2026-12-04 — ADR-0006 amendment accepted (branch ai/p44-exec-stdio)

- **Docs only:** the owner accepted the §6–§7 amendment and the `cancel` replay exception; the review markers are removed.
- **Files:** ADR-0006, `docs/security.md`, `ChangeLogAI.md`.
- **Checks run:** `git diff --check` only; no code change.

## 2026-12-04 — Stopping detached runs: three review findings (branch ai/p44-exec-stdio)

- **Why:** review of `f250310`; each reproduced by a failing test before the fix. (1) A full or unwritable ledger refused `cancel`. (2) `cleanup` and the sweep removed a `lost` target whose program still ran. (3) `cancel` of a never-started `lost` target answered `done` while a late supervisor would still run the program.
- **What:** `cancel` goes on without a ledger entry (recorded IDs still refused), without the tree lock on a read-only file system, and signals the verified program or deletes the untaken spec when the marker cannot be written. A live orphan makes `cleanup` answer `busy` and is kept by the sweep. **ADR-0006 §6–§7 amendment and the `docs/security.md` replay exception await owner review.**
- **Files:** `internal/ephemeral/{ephemeral.go,detached.go,detached_test.go,stop_test.go}`, `docs/{security.md,protocol.md,runbook.md}`, ADR-0006, `CHANGELOG.md`, `ChangeLogAI.md`.
- **Checks run:** `make check` passes (`systemd-analyze` not installed, skipped; the unit is unchanged), `cd protocol && go test ./...` passes, `make vuln` finds nothing. Linux amd64 containers: `internal/ephemeral` and `cmd` tests as uid 1000 and root (race); the built binary with systemd 252 (system manager, `setsid`, lingering user manager), OpenSSH 9.2 on loopback, and a state root on a really full tmpfs (cancel of running and lost runs). Not run: a really read-only file system (simulated only), arm64 execution, a remote host, fuzzing (protocol unchanged), CI.

## 2026-12-04 — Roadmap 44.1 final checks; custom state root test (branch ai/p44-exec-stdio)

- **Files:** `internal/ephemeral/detached_test.go`, `ChangeLogAI.md`.
- **Checks run:** `make check` passes (`systemd-analyze` not installed, skipped; the unit is unchanged), `cd protocol && go test ./...` passes, `make vuln` finds nothing, `FuzzOpenExecInput` and `FuzzParseExecReply` run 30 s each without a failure. Not run: arm64 execution, a remote host, a published release, CI.

## 2026-12-04 — Ephemeral mode documentation (branch ai/p44-exec-stdio)

- **Docs only:** what the signature does and does not protect, local state and logs, runbook entries, the flags.
- **Files:** `docs/{security.md,runbook.md,configuration.md}`, `README.md`, `SECURITY.md`, `ChangeLogAI.md`.
- **Checks run:** see the final checks entry above.

## 2026-12-04 — Releases carry bare Linux binaries (branch ai/p44-exec-stdio)

- **Why:** machinarchy ADR-075 §2 ships the executor binary, not the install archive. `package-release.sh` writes `machinarchy-agent_<tag>_linux_{amd64,arm64}`, adds them to `checksums.txt`; `release.yml` uploads and attests them. The protocol tag is left to `protocol-tag.yml` or the owner.
- **Files:** `scripts/{package-release.sh,test-release-package.sh}`, `.github/workflows/release.yml`, `.github/WORKFLOWS.md`, `ChangeLogAI.md`.
- **Checks run:** `scripts/test-release-package.sh` passes; a local build packaged with the script gave two statically linked ELF binaries (x86-64, aarch64) listed in `checksums.txt`; the amd64 one ran `--version` in Alpine. Not run: the GitHub release workflow, arm64 execution.

## 2026-12-04 — Detached runs (branch ai/p44-exec-stdio)

- **Why:** roadmap 44.1, ADR-0006 §6–§7. `status`, `cancel`, `cleanup` and detached `launch`, a self-re-exec supervisor (`exec --supervise DIR`, internal), `systemd-run`, `systemd-run --user` or `setsid`, adoption, sweep, `lost`.
- **Differences from `runner.sh`:** liveness is a `flock` held by the supervisor, not a pid and command line; the spec (argv and environment) is deleted when the supervisor takes it; `cancel` of a `lost` run signals a surviving program only when boot ID and process start time still match; sweep uses each target's own retention and leaves newer formats; a configured state root is not `chmod 700`ed (only write bits of others are removed, a sticky directory is refused).
- **Fixed in review:** output could be cut short after a cancel.
- **Files:** `internal/ephemeral/*`, `cmd/machinarchy-agent/exec.go`, `docs/protocol.md`, `ChangeLogAI.md`.
- **Checks run:** `go test -race ./internal/ephemeral ./cmd/...` on macOS and in a Linux amd64 container (root and uid 1000); `make lint`, also with `GOOS=linux`. In a throwaway privileged Debian 12 (systemd 252) container with the built binary: system manager, no lingering (`setsid`) and lingering (user manager), each with exit, cancel, timeout, killed supervisor and cleanup, 31 of 31 pass. With OpenSSH 10.3 on loopback: killing the client stops an attached run; a detached run survives the session. Not run: arm64 (vet only), a real remote host.

## 2026-12-04 — `exec --stdio`: attached runs, `system.facts`, replay ledger (branch ai/p44-exec-stdio)

- **Why:** roadmap 44.1, ADR-0006. New package `internal/ephemeral`; `capabilities.NewEphemeral` offers only `system.facts`, and `exec.run` is run by the new package alone, which the resident agent does not import. Detached runs, status, cancel and cleanup answer `unavailable` until the next commit.
- **Choices ADR-0006 does not spell out:** a closed session is detected through stdout (a periodic empty line) and signals, not stdin, which is already at EOF; relative and empty `PATH` entries are skipped; after a timeout the whole group is killed if any member survives TERM, even when the program itself has exited.
- **Files:** `cmd/machinarchy-agent/{main.go,exec.go,exec_test.go}`, `internal/ephemeral/*`, `internal/capabilities/{ephemeral.go,ephemeral_test.go}`, `internal/app/app_test.go` (resident refuses `exec.run`), `AGENTS.md`, `ChangeLogAI.md`.
- **Checks run:** `go test -race` for `internal/{ephemeral,capabilities,app,dispatch}` and `cmd/...` on macOS (platform gate overridden in tests).

## 2026-12-04 — Ephemeral protocol types; NATS JWT field removed (branch ai/p44-exec-stdio)

- **Why:** roadmap 44.1, ADR-0006 §3. `NATSUserJWT` was dead since the agent gateway. `ProtocolVersion` is not bumped: nothing requires it, and a bump would break every current controller; the incompatibility with controllers before 0.6.0 is in `CHANGELOG.md`.
- **Files:** `protocol/agentv1/{exec.go,exec_test.go,messages.go,envelope.go,doc.go,agentv1_test.go,fuzz_test.go,testdata/*}`, `Makefile` (fuzz targets), `docs/protocol.md`, `CHANGELOG.md`.
- **Checks run:** `go test ./agentv1 -run Golden -update`, then `go test ./...` in `protocol/`: pass.

## 2026-12-04 — ADR-0006 accepted; `AGENTS.md` product scope (branch ai/p44-exec-stdio)

- **Docs only:** the owner accepted ADR-0006. `AGENTS.md` "Product scope" now separates the resident agent's capabilities from ephemeral mode (`exec.run`, `system.facts`), says the resident agent refuses `exec.run`, and names shell and script execution among features that need an ADR. The package-table row is added with the ephemeral-execution package, which does not exist yet.
- **Files:** `AGENTS.md`, `docs/architecture/decisions/ADR-0006-ephemeral-mode-and-command-execution.md`, `ChangeLogAI.md`.
- **Checks run:** `git diff --check` only; `make check` not run (no code change).

## 2026-12-04 — Proposed ADR-0006: ephemeral mode and `exec.run` (branch ai/p44-exec-stdio)

- **Docs only:** records the owner's three decisions for machinarchy roadmap 44.1 and the `AGENTS.md` product-scope change they need. Status Proposed; no code and no `AGENTS.md` change until the owner accepts it.
- **Files:** `docs/architecture/decisions/ADR-0006-ephemeral-mode-and-command-execution.md`, `ChangeLogAI.md`.
- **Checks run:** `git diff --check` only; `make check` not run (no code change). `CHANGELOG.md` unchanged (nothing user-visible).
- **Amended after review (same day):** platforms and clock skew; program environment, path lookup and limits from the signed request; attached versus detached runs, with system-wide `systemd-run` as root as the runner does; runs started by the old runner stay with it; room for later shell and script tasks (owner: they are planned); alternatives considered. Still Proposed.

## 2026-12-03 — Install test no longer uses the machine's `gh` (branch ai/p28-install-sh)

- **Fixed (test only):** `scripts/test-install.sh` kept `/usr/bin` on the installer's `PATH`, so CI ran the runner's real `gh` and the uninstall case failed attestation verification. The installer now sees only the stubs and the linked tools. `install.sh` is unchanged.
- **Checks run:** the failure was reproduced in an Ubuntu 24.04 container with a failing `/usr/bin/gh`, and `scripts/test-install.sh` passes there after the fix; `make deployment-check` passes on macOS (`systemd-analyze` not installed, skipped). Not run: the rest of `make check` (no Go change), CI.

## 2026-12-03 — Merge `main` (v0.2.1) into the install branch (branch ai/p28-install-sh)

- **Why:** only `ChangeLogAI.md` conflicted; both sides' entries are kept. `CHANGELOG.md` gains the `install.sh` lines the branch lacked.
- **Checks run:** `make check` (includes the install and release packaging tests and `shellcheck`) and `make vuln` pass; machinarchy `test/e2e` (required, from its `ai/p29-more-facts`) passes against this tree. Not run: `systemd-analyze` (not installed, skipped), a real systemd host, the container install exercise of the entry below, a published release.

## 2026-12-02 — One-command install: land `install.sh` and fix it (branch ai/p28-install-sh)

- **Implemented:** the 7.2 `install.sh` commit is brought onto current `main`. Fixed: it wrote `MACHINARCHY_AGENT_NAME` from the controller's blob into `agent.env`, which the agent refuses as a removed setting, so it is now dropped; deleting the enrolment token file as instructed made the next start fail, so a missing token file now means no token (an empty, non-private or symlinked file is still refused). `docs/deployment/systemd.md` gives the one-line command and states systemd Linux amd64/arm64 with no distribution tested.
- **Not done:** no release contains `install.sh` yet.
- **Checks run:** `make check` passes (`systemd-analyze` not installed, skipped). Controller `test/e2e` against this tree passes. In an Ubuntu 24.04 container with a locally packaged v9.8.7 release, the controller's printed command ran `install.sh` and the packaged installer, and the agent enrolled with a real controller and restarted after the token file was deleted; `systemctl`, `sudo` and the download were stubbed, the gateway was plaintext, and the agent ran outside systemd. Not run: `make vuln`, a real systemd host, a published release, attestation.

## 2026-12-02 — AI workflow instructions (branch ai/p29-more-facts)

- **Docs only:** `AGENTS.md` gains the owner's AI workflow section (local-only `PLAN.md`, one step per run, narrow reads, honest check reporting).
- **Checks run:** none apply.

## 2026-12-02 — Custom facts and package inventory (branch ai/p29-more-facts)

- **Implemented:** `agentv1.SystemFacts` gains `custom` and `custom_truncated`; new capability `system.packages` with `SystemPackages` and `Package` (additive; `ProtocolVersion` unchanged). Why: machinarchy ADR-070 (its phase B6); recorded here as ADR-0005.
- **Security:** custom facts are read as data from root-owned files only; packages come from a fixed `dpkg-query` or `rpm` invocation with no input.
- **Files:** `protocol/agentv1/capabilities.go`, `internal/capabilities/{capabilities,facts,facts_linux,container,customfacts,packages}.go` and tests, `internal/app/app.go`, `AGENTS.md`, `README.md`, `docs/{protocol,runbook,security}.md`, `docs/architecture/decisions/ADR-0005-*.md`, `CHANGELOG.md`.
- **Checks run:** `make check` and `make vuln` pass. Package listing checked with real dpkg (Debian bookworm) and rpm (Fedora) containers, also as a non-root user on a read-only root; custom facts read from root-owned files there. machinarchy `test/e2e` (required) passes with this agent and its current protocol v0.1.1; its `operationworker`, `agentgateway` and domain tests pass against this protocol. Not run: the agent under the real systemd sandbox, `make systemd-verify` (no systemd-analyze), a controller that asks for `system.packages` (not implemented).

## 2026-12-02 — Client certificate for the identity key (branch ai/p27-agent-client-cert)

- **Implemented:** over TLS the agent presents a self-signed client certificate for its existing Ed25519 identity key, built in memory, when the server asks (ADR-069 section 1 in machinarchy). No configuration, re-enrolment or protocol change; nothing is sent over plaintext or when not asked.
- **Files:** `internal/transport/{transport,clientcert,clientcert_test,clientcert_gateway_test}.go`, `internal/app/{app,app_test}.go`, `internal/fakecontroller/fakecontroller.go` (`WithRequiredClientCert`), `docs/{protocol,security,runbook}.md`, `CHANGELOG.md`.
- **Checks run:** `make check` and `make vuln` pass. machinarchy `TestRealAgentBinaryAgainstGateway` with the built agent: plaintext, `optional` and `required` pass. Not run: systemd-analyze (not installed), live Docker/D-Bus, a proxy in front of the gateway.
- **Not done:** no release; released agents still present no certificate.

## 2026-12-02 — Disk and interface facts (branch ai/p25-system-facts)

- **Implemented:** `agentv1.SystemFacts` gains optional `disks` and `interfaces` (additive; `ProtocolVersion` unchanged); the Linux agent fills them, omitted in containers. Lists are bounded and trimmed to keep the output within 16 KiB. Why: machinarchy stores host facts (its phase B2).
- **Security:** the systemd unit's `RestrictAddressFamilies` now includes `AF_NETLINK` (owner decision), needed to list interfaces. MAC and IP addresses are now reported to the controller.
- **Files:** `protocol/agentv1/capabilities.go`, `internal/capabilities/facts{,_linux,_inventory,_inventory_test}.go`, `deployments/systemd/machinarchy-agent.service`, `docs/protocol.md`, `README.md`, `CHANGELOG.md`.
- **Checks run:** `make check` and `make systemd-verify` pass; the Linux test binary of `internal/capabilities` passes in a container, where a temporary test also listed real disks and interfaces (that run led to skipping idle tunnel devices); machinarchy `internal/operationworker` and `internal/agentgateway` tests pass against this protocol. Not run: the agent under the real systemd sandbox on a Linux host (so `AF_NETLINK` is not confirmed there), a real agent against a controller, `make vuln`.

## 2026-11-27 — Automatic `protocol/v*` tags (branch ai/protocol-auto-tag)

- **Implemented:** `.github/workflows/protocol-tag.yml` tags the protocol module with the next patch version (`protocol/v0.1.0` first) on pushes to `main` that change `protocol/`, after running the protocol race tests; skips commits that already carry a protocol tag. Documented in `.github/WORKFLOWS.md`. Why: machinarchy's CLI release built against agent `main` (audit F-22); it now resolves the newest protocol tag.
- **Not implemented:** automatic minor/major bumps (manual tag push by the owner).
- **Checks run:** workflow YAML parse; bump logic against a scratch repo (v0.1.9 and v0.1.10 sort to v0.1.11). Not run: the workflow on GitHub (needs a push to `main`); tag-protection compatibility unverified.

## 2026-11-27 — Phase 7 step 7.2: `install.sh` release asset (branch ai/p7-install-sh)

- **Implemented:** `scripts/install.sh` downloads the archive for a pinned tag, verifies it against `checksums.txt` (fail closed) and `gh attestation verify` when `gh` is present, runs the packaged `install-systemd.sh`, and merges the install blob into `agent.env` (operator settings kept, token kept in `enrollment.token` 0600). The blob comes only from `--blob-file`/`--blob-stdin`, is validated (4 known settings, no metacharacters or control characters, 4 KiB limit) before any download. `--rollback` and `--uninstall [--purge --yes]` delegate to the packaged scripts. `release.yml` stamps the release tag into `install.sh`, adds it to `checksums.txt`, uploads and attests it. `docs/deployment/systemd.md` documents it.
- **Tests:** `scripts/test-install.sh` (in `make deployment-check` with shellcheck): blob validation (unknown key, metacharacters, bad URL, control chars, bad base64, oversize), merge/idempotence/token mode, argv blob refused, bad blob refused before download, unsupported arch, checksum mismatch, attestation failure, uninstall/rollback delegation. Stubs for curl/id/uname/systemctl/gh; the success path through `install-systemd.sh` and writes under `/etc` are not exercised.
- **Checks run:** `shellcheck -x` and `scripts/test-install.sh` pass on macOS and in ubuntu:24.04. Not run: `make check`, real systemd install, real release download/attestation (needs an owner-tagged release; `@RELEASE_TAG@` stamping untested outside the workflow). `CHANGELOG.md` is Release Please managed and was not edited. The owner's uncommitted `AGENTS.md` edit was left untouched.

## 2026-11-27 — Fix: flaky `TestRepeatedOperationRunsOnce` (branch ai/p8-gateway-transport)

- **Fixed:** the test counted a republished terminal result as a second run. A repeated operation is not executed again, but the outbox may resend the stored result (at-least-once). The test now counts new `Accepted` notices, which only a real second run produces. Test only; no agent behavior change.
- **Checks run:** `go test -race -count=10 -run TestRepeatedOperationRunsOnce ./internal/app` pass (failed 1/1 before). Not run: full `make test-race`.

## 2026-11-26 — Phase 8 step 8.4: agent connects through the controller's gateway over gRPC; NATS removed (branch ai/p8-gateway-transport)

- **Implemented:** new `internal/transport` (gRPC client of `machinarchy.agent.v1.AgentGateway`: `Register`, `Renew`, `SendResult`, and the `Commands` stream, raw signed envelopes with codec `agentv1`; TLS always verified, optional CA file, `http://` only in development; connectivity tracked for metrics). `internal/app` uses it instead of NATS: registration and renewal as unary calls, results as `SendResult`, commands from a lease-bound stream that is acknowledged after the dispatcher takes a command and reopened with jittered backoff (1s to 30s) after loss, controller restart or an expired lease. `protocol/agentv1/gateway.go` (service, methods, codec, ack bound) and `doc.go` describe the transport-neutral contract.
- **Configuration (breaking, no compatibility window, ADR-059 Q7):** `MACHINARCHY_AGENT_SERVER_URL` (required) and `MACHINARCHY_AGENT_SERVER_CA_FILE` replace every `MACHINARCHY_AGENT_NATS_*` setting; those and `MACHINARCHY_AGENT_NAME`, `_CONNECT_TIMEOUT`, `_RECONNECT_WAIT`, `_DRAIN_TIMEOUT` are refused at startup. Metrics `machinarchy_agent_nats_*` are renamed `machinarchy_agent_controller_*`. The state file field `nats_user_jwt` is dropped (old files still load). The NATS dependencies and `docker-compose.yml` (local NATS) are removed; compose, systemd env example, `.env.example` and the docs describe the server URL.
- **Test infrastructure:** `internal/fakecontroller` is now an in-process gRPC gateway (queue with at-least-once delivery, `Stop`/`Resume` for outages, `WithTLS`, `NewTLS`); operator-mode NATS helpers and tests are removed.
- **Tests added:** agent survives a controller outage and receives commands queued meanwhile; lease expiry leaves commands unacknowledged and they are redelivered; a repeated operation runs once; the agent enrols over https only when it trusts the certificate and never with an untrusted one; enrolment token and lease ID never appear in debug logs; config refuses the removed settings and bad URLs; transport URL parsing and rejection classification. Existing end-to-end, forged/misaddressed command, revoked lease, untrusted responder and metrics tests run on the new transport.
- **Checks run:** `make check` (fmt, tidy, vet host/linux amd64/linux arm64, `go test -race` both modules, golangci-lint 0 issues, build, release packaging, deployment static checks). Cross-repo: machinarchy `TestRealAgentBinaryAgainstGateway` ran the built agent binary against the controller's real gateway from 8.3 (enrol with URL + token only, run a command, restart without a token, receive a command queued while down). Not run: systemd-analyze (not installed), live Docker/D-Bus/Polkit, real TLS CA chain with a private CA other than the self-signed test one, govulncheck.
- **Known limitations:** `protocol/agentv1/subjects.go` and the `nats_user_jwt` message fields remain because the controller still imports them until its NATS agent path is removed; `AGENTS.md` still names NATS (it has uncommitted edits by the owner and was not touched); `docs/architecture/decisions/ADR-0001` and `ADR-0004` are historical and still mention NATS.

## 2026-11-25 — Release channels: alpha and beta pre-releases via Release Please (branch release/initial)

- **Same model as machinarchy.** The agent no longer releases by pushing a `v*` tag by hand. Pushes to `main` (stable), `beta` and `alpha` run CI and then `release.yml`, now a reusable workflow: Release Please computes the version from Conventional Commits (suffix `-beta.N` / `-alpha.N` on the pre-release branches; the first version of every channel is `0.0.1`), opens a release PR, and on merge creates the tag and the GitHub Release. The job then builds the `linux/amd64` and `linux/arm64` binaries at that exact commit, packages them with `scripts/package-release.sh`, uploads them with `checksums.txt`, and attests the archives (`id-token` and `attestations` write, granted by the calling job).
- **Safeguards:** the job refuses a tag whose suffix does not match its branch; `docker.yml` (unchanged) still starts on the new tag and only a stable tag moves `latest`; the CI concurrency group no longer cancels a push run, only pull request runs, so a release is not cut off.
- **Per-channel files:** `.github/release-please/config.{stable,beta,alpha}.json` and `manifest.*.json` (empty). `CHANGELOG.md` stays hand-written (`skip-changelog`); GitHub release notes come from the commits.
- **Removed from the release job:** the format, vet, race-test and deployment checks it used to repeat; `ci.yml` runs them before the release job and gates it.
- **Docs:** `.github/WORKFLOWS.md` (new) describes the workflows, the secret `MY_GITHUB_TOKEN`, the channels and the setup.
- **Checks run:** the workflow YAML and JSON parse; a cross-reference script (job needs, outputs, reusable inputs, secrets, permissions, make targets, scripts) found nothing; the tag-against-branch guard and the tag regexes were tested for stable, beta and alpha; `package-release.sh`'s version check accepts `v0.0.1-beta.1`. **Not run:** the workflows and Release Please (they need GitHub); the first run may need fixes.

## 2026-11-25 — CI before the first push: pinned action, aligned scanners (branch release/initial)

- `.github/workflows/ci.yml`: `actions/upload-artifact` is pinned by commit SHA (v4.6.2) like every other action; govulncheck is v1.9.0 (the version the audit verified with; v1.1.4 predates Go 1.27); the separate gosec step is removed because golangci-lint already runs the gosec rules (`.golangci.yml`) and the old standalone gosec could not load Go 1.27 packages. `make gosec` stays for local use.
- **Checks run:** the workflow YAML parses; every `uses:` is pinned by SHA. The workflows were not run (they have never run on GitHub).

## 2026-11-19 — Audit Phase 16: two pinned controller keys and KMS-ready sealing (branch audit/keys)

- `protocol/agentv1/envelope.go`: `SealWith(crypto.Signer, …)` signs with any Ed25519 signer (a KMS) and verifies the returned signature before building the envelope; `Seal` delegates to it. `OpenAny([]ed25519.PublicKey, …)` accepts a message any pinned key verifies; `Open` delegates to it. Standard library only; no wire change (golden fixtures unchanged).
- `internal/config`: `ControllerPublicKeys` (was `ControllerPublicKey`), one or two keys from the variable (comma) or file (lines); a third key, duplicates and bad keys are refused. `internal/app` verifies with `OpenAny`.
- Docs: `docs/configuration.md`, `docs/protocol.md` (rotation needs no wire change), `docs/runbook.md` "Controller signing-key rotation" (5 steps), env example, CHANGELOG.

### Verification

- `TestSealWithSignerAndOpenAny`: `SealWith` output equals `Seal` (Ed25519 is deterministic); a signer returning another key's signature is refused; current and next keys open, an unpinned key does not, `Open` with one key refuses the other; no keys is an error. Golden tests pass without `-update`.
- `TestControllerKeysForRotation`: two keys by variable and by file; three keys, a duplicate, a bad key refused.
- `TestAgentAcceptsEitherPinnedControllerKey`: an agent pinning `[other, controller]` serves commands; `TestResponsesFromUntrustedControllerAreIgnored` still passes.
- `make check` passes (fmt, tidy, vet ×3, race tests, lint 0 issues, build, deployment-check). Two earlier runs failed `TestAgentEndToEnd` at its 20s budget, at the `service.status` step, while the machine's load average was about 1000. After a reboot (load about 7) every run passed. The step runs no code this change touches.

## 2026-11-19 — Audit Phase 15: real-systemd findings fixed, unit verification target (branch audit/agent-ops)

- **F15-01, Docker overlay broken** (`compose.systemd.yaml`): `systemctl` refuses the system bus unless `/run/systemd/system` exists (`EHOSTDOWN`, "System has not been booted with systemd"). The overlay mounted only the D-Bus socket, so every `service.*` call failed in Docker on any host. Added an empty root-owned tmpfs (`size 4096`, mode 0755) at that path; the host's `/run/systemd` is not exposed. `docs/deployment/docker.md` explains it.
- **F15-02, metrics** (`internal/app/app.go`): a nil-error disconnect (the agent closing its bootstrap connection after enrolment) was counted in `machinarchy_agent_nats_disconnects_total`. Only disconnects with an error count now.
- **F15-03, unit verification** (`Makefile`): new `make systemd-verify`. It runs `scripts/verify-systemd-unit.sh` on the host, or in an Ubuntu 24.04 container pinned by digest when the host has no `systemd-analyze` (this Mac). `systemd-analyze verify` only warns on bad directives and exits 0, so the target fails on any `*.service:<line>` diagnostic. The script itself is unchanged.
- `docs/deployment/systemd.md` §6: a Polkit rule for `service.control`, as tested. README lists the new target. CHANGELOG.

### Verification

- Real-systemd lab (privileged Ubuntu 24.04 container, systemd 255, D-Bus, polkitd; machinarchy controller and NATS in operator mode): see machinarchy `AUDIT/15-agent-ops.md` §3 for the full log.
- Docker overlay: the image (`make docker-build`) against a second systemd container whose D-Bus socket is shared through a volume, prepared with the repository's `scripts/prepare-docker-host.sh demo.service`. Before the fix `service.status` and `service.control` returned `execution_failed`; after, status succeeded and restart changed the unit's PID (193 → 208). A non-allowlisted unit was rejected. `docker compose config` of `compose.yaml` + `compose.systemd.yaml` shows the merged tmpfs mount.
- `TestMetricsDoNotCountThePlannedBootstrapClose` fails without the fix (`disconnects_total 1`) and passes with it.
- `make systemd-verify` passes on the shipped unit and fails on a copy with `Restart=sometimes-maybe` (the script alone printed "passed" for it).

## 2026-11-19 — Audit Phase 15: metrics textfile (ADR-0004) and a health check that needs only the state file (branch audit/agent-ops)

- **ADR-0004** (`docs/architecture/decisions/ADR-0004-metrics-textfile.md`): metrics as a Prometheus textfile for node_exporter, chosen by the owner over a Unix socket or a localhost listener. No listener is added.
- **New `internal/metrics`**: `Recorder` (reconnects, disconnects, last lease renewal, warning/error counts and times), a `slog` handler wrapper that counts every warning and error, `Render` (Prometheus text, deterministic order, escaped labels), `WriteFile` (temp file + rename, mode 0644 despite the unit's `UMask=0077`), and `Writer` (writes at once, on each interval, and once more at stop; a failing path is logged once until it recovers).
- **Agent wiring** (`internal/app/app.go`): `New` takes the recorder; `Run` starts the writer when `MACHINARCHY_AGENT_METRICS_FILE` is set and stops it last, so the final file shows the agent disconnected. Connection state is read from the current `*nats.Conn` at write time; lease renewals and registrations are recorded.
- `internal/state`: `Store.Counts()` counts operations by phase and result status and unacknowledged results without cloning the document. `internal/dispatch`: `Dispatcher.Stats()` (queue depth, running).
- `internal/config`: `MACHINARCHY_AGENT_METRICS_FILE` (absolute `*.prom`), `MACHINARCHY_AGENT_METRICS_INTERVAL` (default 15s, 1s–10m), and `StateFilePath`, shared by `Load` and the health check.
- **Q-24:** `--healthcheck` resolves the state file from `MACHINARCHY_AGENT_STATE_FILE` (or the default) and runs before `config.Load`, so it no longer needs the NATS URL, controller key or secrets.
- Docs: `docs/configuration.md` (settings, metric list, suggested alerts), `docs/deployment/systemd.md` §7 (drop-in `ReadWritePaths=` and node_exporter flag; platforms renumbered §8), `docs/runbook.md`, README, `deployments/systemd/agent.env.example`, `CHANGELOG.md`.

### Verification

- `internal/metrics`: rendering (every metric, TYPE before samples, deterministic, label escaping), the handler counts warnings even when the output level is error, atomic write with mode 0644 under umask 077 and no temp files left, final write at stop, a failing path logged once, path validation.
- `TestMetricsTextfile` (agent against embedded NATS and the fake controller): enrolled 1, connected 1, one `done/succeeded` operation, queue capacity, lease timestamps set; after stop the file shows `nats_connected 0`.
- `TestHealthcheckNeedsOnlyTheStateFile`: only `MACHINARCHY_AGENT_STATE_FILE` set; no file → 1 without a configuration error, not enrolled → 1, enrolled with a live lease → 0.
- `TestMetricsSettings`, `TestStateFilePath`.
- `make check`: fmt-check, tidy-check, vet (host, linux/amd64, linux/arm64), test-race, lint (0 issues), build, deployment-check — all pass. `verify-systemd-unit.sh` skipped (no `systemd-analyze` on macOS); covered in the next change.

## 2026-11-18 — Audit Phase 12: docs for per-host tokens and operator mode (branch audit/agent-authz)

- `README.md` (how it works, quick start, configure) and `docs/configuration.md`: enrolment tokens are single-use and issued per host by a machinarchy owner (`POST /api/v1/agents/enrollment-tokens`). The quick start shows the bootstrap credential for operator mode, and points to machinarchy's `deployments/nats/generate`.

### Verification

- Documentation only; checked against machinarchy `a35d557` (token API) and `e1eeb5f` (generator). No code changed.

## 2026-11-18 — Audit Phase 12: agent connects with its own NATS credential (branch audit/agent-authz)

### Changed

- `internal/app/app.go`:
  - The agent starts with its stored NATS user JWT while it is valid, and otherwise with the configured bootstrap credential.
  - After registration or renewal returns a JWT, it reconnects as its own NATS user. The JWT is read from state on every reconnect, the server nonce is signed with the identity key, and the inbox is `_INBOX_AGENT.<id>`.
  - Renewals store fresh JWTs.
  - The planned `authentication expired` disconnect logs at info, not warn.
- `internal/state/state.go`: `Identity.NATSUserJWT`. It is not a secret without the identity key.
- `internal/fakecontroller`: optional JWT issuing (`IssueNATSCredentials`, `MintAgentJWT`), the controller inbox prefix, extra connect options, and `OperatorMode`, which sets up an embedded NATS server with operator, system and JetStream accounts for tests.
- `go.mod`: `nats-io/jwt/v2` and `nkeys` become direct requirements (they were already indirect; same versions). This adds no broker, HTTP or persistence dependency.
- `docs/configuration.md`: the credentials file is the bootstrap credential in operator mode. `docs/runbook.md`: new "NATS credentials" table. The "exit 78" paragraph, which the previous change had placed inside the startup table, is moved below it.

### Verification

- `go test -race ./internal/app/ -run TestOperatorMode`: pass.
  - `TestOperatorModeAgentUsesItsOwnCredential` (8 s JWT lifetime): the agent switches to its credential, survives the server closing the connection at expiry, and on restart with an expired JWT goes through the bootstrap credential. A traced run showed each of these log lines.
  - `TestOperatorModePermissions`: 7 denials for another agent's JWT and 5 for the bootstrap credential.
- `make check`: exit 0 (lint 0 issues in both modules).

## 2026-11-18 — Audit Phase 12: per-agent NATS credentials in the protocol (branch audit/agent-authz)

### Changed

- `protocol/agentv1/messages.go`: `RegisterResponse` and `RenewResponse` gain optional `nats_user_jwt` (shape-checked, at most 8 KiB; forbidden on error responses).
- `protocol/agentv1/subjects.go`: `AgentInboxRoot` and `AgentInboxPrefix(agentID)` (`_INBOX_AGENT.<id>`), `ControllerInboxPrefix` (`_INBOX_CONTROLLER`), `BootstrapInboxRoot`, and the NATS permission lists `AgentPermissions(agentID)` and `BootstrapPermissions()`, so controller and agent share one definition (machinarchy AUDIT/10 Phase 12, M-10).
- New golden fixtures `register_response.json` and `renew_response.json`; the existing fixtures are unchanged.
- `docs/protocol.md`: new "NATS credentials" section, with the compatibility note. `ProtocolVersion` stays 1: the field is additive and sent only when the controller issues JWTs, but agents built earlier reject responses that carry it (strict decoding), so agents must be upgraded first.

### Verification

- `cd protocol && go test ./agentv1 -run Golden -update`, then `go test ./...`: pass. New `TestNATSUserJWTShape` (8 cases) and `TestAgentPermissionsAreScopedToOneAgent`.

## 2026-11-18 — Audit follow-up: exit code 78 after rejection (branch audit/followup)

### Changed

- `internal/app/app.go`: new `ErrEnrollmentRejected` (wraps the controller's
  `enrollment_rejected` error) and `NeedsOperator(err)`, true for it and for
  `ErrReenrollmentRequired` (lease revoked or agent unknown).
- `cmd/machinarchy-agent/main.go`: exits 78 (`EX_CONFIG`) when
  `NeedsOperator` is true, 1 for every other runtime error. The log line
  carries `exit_code`.
- `deployments/systemd/machinarchy-agent.service`: `RestartPreventExitStatus=78`,
  so a revoked or rejected agent stays stopped instead of re-enrolling until
  the start limit (5 in 5 min) fails the unit.
- `compose.yaml`: comment that Docker restart policies cannot skip an exit
  code; `docs/runbook.md` documents exit 78 and what to do under compose.

Reason: AUDIT/09 F9-02. The Phase 9 live run showed a revoked agent exiting 1,
which supervisors restart.

### Verification

- `go test -race -count=1 ./cmd/... ./internal/app/`: pass. New
  `TestExitCodeStopsSupervisorRestartsOnlyWhenOperatorMustAct`;
  `TestEnrollmentRejectedStopsAgent` and `TestRevokedLeaseClearsIdentity`
  now also assert `NeedsOperator`.
- `make check`: exit 0 (lint 0 issues).
- Not verified: `systemd-analyze verify` (not installed on the review host;
  the script skips itself) and a real systemd restart.

## 2026-11-18 — Audit Phase 8: protocol module, fuzzing (branch audit/ops)

### Changed

- `protocol/` is now its own module, `github.com/machinarchy/machinarchy-agent/protocol`
  (`protocol/go.mod`), so machinarchy can import `agentv1` without the agent's
  internals or test dependencies. The import path of `agentv1` is unchanged;
  `go.mod` requires it through `replace ... => ./protocol`.
- `Makefile`: `test`, `test-race`, `vet`, `lint`, `vuln` and `tidy-check` run in
  both modules; new `coverage`, `gosec` and `fuzz` targets. `Dockerfile` copies
  `protocol/go.mod` before `go mod download`.
- Added `protocol/agentv1/fuzz_test.go`: `FuzzOpenCommand`,
  `FuzzOpenRegisterRequest`, `FuzzParsePublicKey`, `FuzzDecodeStrict`.
- `AGENTS.md`: the golden-fixture update command runs inside `protocol/`.

- `machinarchy-agent --healthcheck` (`cmd/machinarchy-agent/main.go`,
  `internal/state/state.go` `Health`): exits 0 only when the state file shows an
  enrolled agent with an unexpired lease. Read-only; no HTTP server is added
  (AGENTS.md). Used by the container `HEALTHCHECK`.

- `Dockerfile`: base images pinned by digest (`golang:1.27.4-bookworm`,
  `debian:bookworm-slim`), BuildKit cache mounts, `-buildvcs=false`, and a
  `HEALTHCHECK` running `--healthcheck`. `.dockerignore` is now an allowlist
  (cmd, internal, protocol; no tests, fake controller, state or credentials).
- `Makefile`: `BUILD_TIME` is the commit time (reproducible builds), `build`
  adds `-buildvcs=false`, `docker-build` uses buildx.

- `.github/workflows/ci.yml`: pinned golangci-lint v2.15.0, govulncheck
  v1.1.4 and gosec v2.22.4 (was `latest`); lint and govulncheck cover both
  modules through `make`; adds race tests, a coverage artifact, gosec and a
  20s fuzz smoke. `.github/workflows/docker.yml`: commit-time `BUILD_TIME`,
  and PR builds check the version output, the non-root user and the health
  check.

- `README.md`: machinarchy's agent gateway is now the controller side; quick
  start against it; build, test, configure, deploy and operate sections
  (health check, logs, shutdown). The token is no longer called one-time.
- `docs/runbook.md`: startup failures, health, ignored commands, crashes,
  revocation.

### Verification

- `make test`, `make lint`, `make tidy-check` in both modules.
- `docker buildx build` succeeds; the image reports its version, runs as
  10001:10001 with STOPSIGNAL SIGTERM and the health check;
  `scripts/test-docker-deployment.sh` passes. The first fuzz commit
  left one `revive` unused-parameter finding in `fuzz_test.go`; fixed in the
  next commit, after which `make lint` reports 0 issues in both modules.
- `internal/state/health_test.go` covers missing, unenrolled, live and expired states.
- Each fuzz target ran for 10s without findings; `make fuzz FUZZTIME=2s` passes.

## 2026-11-17 — Audit Phase 4: make the agent build, secure and testable

### Changed

- Removed every package that depended on the non-existent
  `github.com/machinarchy/machinarchy-protocol` module, the in-repo stub of
  `nats.go`, and `scripts/verify-agent-isolated.sh`.
- Added `protocol/agentv1`, a standard-library-only, Ed25519-signed and
  versioned wire contract with golden fixtures.
- Rewrote the runtime as `internal/{state,dispatch,app,config}`. Capabilities
  are decoupled from config. Added `internal/fakecontroller` as a reference
  controller.
- Hardened service control (local verb allowlist, `--`, `--no-ask-password`)
  and fixed a facts compile failure on linux/arm and ppc64le.
- Updated Dockerfile, compose files, systemd unit and env templates, Makefile,
  CI, release and docker workflows, and docs. Deleted stale phase and history
  docs.

### Verification

- `go build ./...`, `go vet ./...` (host, linux/amd64, linux/arm64),
  `go mod verify`, `go mod tidy -diff`.
- `go test -race -count=3 -shuffle=on ./...`, including integration tests
  against an embedded nats-server.
- `golangci-lint run` (strict config): 0 issues. `gosec`: 0 issues.
- `govulncheck` with go1.27.4: no reachable vulnerabilities.
- `make deployment-check` passed. systemd-analyze is unavailable on the review
  host, so that step was skipped.
- `docker build` succeeded. The image runs as 10001:10001, and `--version` /
  `--check-config` were smoke-tested.
- Not verified: a live machinarchy controller (it does not implement the
  protocol yet), real systemd/polkit, and a production NATS ACL setup.

### Follow-up fixes found by repeated test runs

- `internal/app`: commands are consumed only after the dispatcher is ready.
  Previously a restarted agent nak'ed its first command while recovering.
- `internal/app` tests: synchronize on a full round trip before restarting,
  and add a lease-expired nak/redelivery test. Logs are available via
  `AGENT_TEST_LOG=1`.
- Bumped `golang.org/x/crypto` to v0.59.0 (GO-2026-5932, not reachable).
- Final verification: `go test -race -count=5 -shuffle=on ./...` passed,
  `make check` passed, and `govulncheck` reported no vulnerabilities.

## 2026-11-16 — Split the Agent catch-all package by responsibility

### Changed

- Replaced the oversized `internal/agent` package with cohesive packages:
  `app`, `config`, `controlplane`, `transport`, `transport/nats`, `identity`,
  `events`, `operations`, and `capabilities`.
- Kept `cmd/machinarchy-agent` as the composition root; the neutral
  `internal/transport` package owns connection/lifecycle contracts, implemented
  by the NATS adapter without importing `internal/app`.
- Moved tests beside their owning package and replaced formerly shared test
  helpers with package-local fixtures where necessary.
- Exported only the small internal-module helpers required across package
  boundaries (configuration limits/path/subject validation, event bounds and
  identifiers, identity lease/request helpers, and capability registry API).
- Updated repository instructions, architecture/package maps, migration
  guidance, Docker static checks and the isolated verification harness.

### Files changed

- `cmd/machinarchy-agent/main.go`, `internal/**`, `AGENTS.md`,
  `docs/architecture/overview.md`, `docs/architecture/repository-boundary.md`,
  `docs/development/migration-from-monolith.md`,
  `internal/transport/transport.go`, `scripts/test-docker-deployment.sh`,
  `scripts/verify-agent-isolated.sh`, `ChangeLogAI.md`.

### Verification

- Passed `make fmt-check`.
- Passed `make deployment-check` (release packaging/checksum smoke tests,
  systemd unit verification, and Docker deployment static checks).
- Manually inspected the internal import graph; no package cycles or unresolved
  internal package imports were found.
- `go test ./...` is blocked before compilation: the available local toolchain
  is Go 1.23.2 while `go.mod` requires Go 1.26.0. The isolated verification
  harness is additionally blocked because the companion
  `machinarchy-protocol` checkout is not included in the supplied archive.
- `go vet` and production build were not validated for the same toolchain and
  dependency availability reasons.


## 2026-11-16 — Agent reliability and release workflow corrections

### Fixed

- Serialized the dispatcher's durable cancellation, running and completion
  transitions so cancellation cannot interleave between the in-memory
  acceptance check and the persisted running state.
- Recovered pre-execution cancellations as `cancelled` rather than `unknown`,
  while preserving `unknown` for cancellations after execution began.
- Repaired cancellation tombstones that were persisted without a completed
  result, both during startup recovery and event redelivery.
- Preserved acknowledged cancellation results when duplicate operation events
  are redelivered, preventing an acknowledged result from being recreated.
- Rejected operation-store paths that collide with the identity event ledger,
  including paths equivalent after home expansion and lexical normalization.
- Propagated identity-directory open/sync errors instead of reporting a
  successful save when the directory entry was not confirmed durable.
- Restricted Docker `latest` updates to stable SemVer tags; prerelease tags
  remain version-specific. Validated native release tags and mark SemVer
  prereleases as GitHub prereleases.
- Included both `go.mod` and `go.sum` in GitHub Actions module cache keys.
- Removed stale transport comments that referred to a controller-side broker
  package not present in this standalone Agent repository.

### Files changed

- `.github/workflows/ci.yml`, `.github/workflows/docker.yml`,
  `.github/workflows/release.yml`.
- `internal/agent/config.go`, `config_test.go`, `dispatcher.go`,
  `dispatcher_test.go`, `event_ledger.go`, `identity.go`, `nats.go`,
  `operation_store.go`, `operation_store_test.go`, `runtime.go`, `session.go`.
- `docs/architecture/lifecycle.md`, `docs/architecture/operational-runtime.md`,
  `docs/operations/compatibility-matrix.md`,
  `docs/operations/release-process.md`, `ChangeLogAI.md`.

### Documentation

- Clarified the current Agent scope in the compatibility matrix and the
  broader operational architecture decision table.
- Documented stable versus prerelease tagging in the release process and
  distinguished pre-execution cancellation recovery from uncertain started work.
- Corrected the startup lease-renewal comment to match the explicit expired-lease
  re-enrollment policy.

### Tests added

- Operation-store/event-ledger path collision validation.
- Cancellation serialization against the durable running transition.
- Recovery of pre-execution cancellation requests and incomplete cancellation
  tombstones.
- Suppression of duplicate cancellation-result publication after acknowledgement.

### Verification

- Passed `make fmt-check`.
- Passed `make deployment-check` (release archive packaging and SHA-256 checks,
  systemd unit verification, and Docker deployment static checks).
- Go tests, race detection, `go vet`, and production builds are blocked because
  the available local toolchain is Go 1.23.2 while `go.mod` requires Go 1.26.0;
  toolchain download is unavailable in this environment.
- The isolated verification harness is blocked because the companion
  `machinarchy-protocol` checkout is not included in the supplied Agent archive.
- Live NATS/JetStream/controller integration and live Docker/D-Bus/Polkit
  integration were not run.


## 2026-11-14 — Initial repository extraction baseline

### Added

- Extracted agent runtime source and tests from the Machinarchy monolith into
  `internal/agent`.
- Added the standalone `cmd/machinarchy-agent` entry point.
- Moved shared agent v1 wire contracts to the public
  `machinarchy-protocol/agent/v1` module.
- Added repository governance, CI/release workflows, Docker and systemd
  deployment files, configuration examples, and architecture/security docs.

### Deliberately excluded

- Controller-only `internal/agentcontrol` handlers and outbox adapters.
- Controller database models, migrations, workspace/RBAC policy and service
  implementations.
- Any claim of production-ready end-to-end integration.

### Verification

- Isolated Go test, race, vet and build checks are provided by
  `scripts/verify-agent-isolated.sh` and use a compile-time NATS API stub.
- Real NATS/controller integration remains to be run in the actual deployment
  environment.

## 2026-11-14 — Hybrid execution transport support

### Added

- Added opt-in `exec.command` and `exec.script` Agent capabilities backed by
  transport-neutral contracts in `machinarchy-protocol/execution/v1`.
- Added argv-based command execution, fixed-shell script execution, bounded
  stdout/stderr capture, explicit child environments, and Unix process-group
  cancellation.
- Added capability discovery to the `runtime.info` response.
- Added configuration, execution/security documentation, and unit tests for
  command/script behavior and failure output preservation.

### Changed

- The operation dispatcher now preserves normalized execution output for
  non-zero exit, timeout and cancellation outcomes.
- Updated the isolated verification harness to include the new protocol package.

### Verification

- Passed `scripts/verify-agent-isolated.sh`: unit tests, race tests, `go vet`,
  and build using the bundled NATS API stub and local protocol checkout.
- Passed protocol package tests and `go vet` using a temporary Go 1.23-compatible
  copy because the execution environment provides Go 1.23.2 while the repository
  declares Go 1.26.0.
- Real NATS/controller integration has not been performed; the isolated NATS
  stub is not an end-to-end integration test.


## 2026-11-14 — Durable Agent operation lifecycle

### Added

- Added `internal/agent/operation_store.go`, a bounded private atomic snapshot
  store for accepted operations, lifecycle transitions and pending results.
- Persisted operation acceptance before queueing and the running transition
  before invoking a capability.
- Added crash recovery: accepted/unexpired work may resume; interrupted running
  work becomes `unknown` and is never automatically replayed.
- Added result retry until controller acknowledgement, compact deduplication
  tombstones, storage bounds and backpressure.
- Added protocol v2 `operation.result.acknowledged` and `unknown` status
  contracts.

### Changed

- `AgentSession` now opens the durable operation store at the configured path
  or defaults to `<identity-file>.operations.json`.
- Updated lifecycle, execution, protocol compatibility and configuration
  documentation.

### Verification

- Passed `scripts/verify-agent-isolated.sh`: unit tests, race tests, `go vet`,
  and build using the bundled NATS API stub and local protocol checkout.
- Added persistence/reload, result acknowledgement, duplicate operation ID,
  accepted-operation recovery and unknown-after-crash tests.
- Real NATS, JetStream and controller integration remain unverified. The
  current Core NATS inbound subscription does not provide durable delivery.

## 2026-11-14 — Durable Agent operation state (Phase 1)

- Added a bounded, permission-protected local operation store with atomic snapshot replacement and restart recovery.
- Persisted operation acceptance before execution and the `running` transition before invoking a capability.
- Added a durable result outbox with retry-until-controller-acknowledgement semantics; acknowledged records retain compact request digests for deduplication.
- Added protocol v2 result acknowledgements and the `unknown` terminal status for operations interrupted after execution may have started.
- Added recovery, permission, deduplication and acknowledgement tests; updated configuration, security, lifecycle and compatibility documentation.
- Added an operational rollout gate describing the controller changes, release order and required end-to-end failure scenarios.
- Fixed bounded-capacity accounting after acknowledged `unknown` results, prevented late cancellation events from overwriting terminal results, and made shutdown wait for the result-outbox goroutine to exit. Added regression coverage for these paths.
- Reduced sensitive data at rest by removing raw request/event payloads from the durable snapshot at the `running` transition while retaining a digest for duplicate detection; terminal result output remains until controller acknowledgement.
- Verification: isolated Go 1.23-compatible harness with local NATS API stub passed unit tests, race detector, `go vet` and build. The repository declares Go 1.26; real NATS and controller end-to-end tests remain outstanding.
- Rollout constraint: do not pair this Agent build with a protocol-v1 controller. The controller must durably persist results before acknowledging them and must support the protocol-v2 `unknown` status and result-ack event.


## 2026-11-14 — Durable Agent command delivery (Phase 2 implementation slice)

### Added

- Replaced Agent inbound Core NATS event subscription with binding to a
  controller-provisioned JetStream durable pull consumer.
- Added explicit JetStream message acknowledgement after local durable event
  handling, delayed NAK for transient errors, and terminal handling for
  invalid-sized poison messages.
- Added controller overlay code for bounded WorkQueue stream/per-Agent consumer
  provisioning, stable-ID event publishing, a transactional-outbox adapter
  contract, and persist-before-ack result processing.
- Added tests for consumer scoping, acknowledgement behavior, stream policies,
  controller outbox publication, result persistence ordering, and identity
  validation.

### Changed

- Queue-full operation rejections are now committed to the Agent operation
  store/result outbox before the inbound JetStream event is acknowledged.
- Updated Agent transport, configuration, security, protocol and rollout docs
  to distinguish Core NATS request/reply/results from JetStream command delivery.

### Verification

- Passed `scripts/verify-agent-isolated.sh`: unit tests, race detector,
  `go vet`, and build using the bundled compile-time NATS API stub.
- Passed `controller-overlay/scripts/verify-isolated.sh`: unit tests, race
  detector, `go vet`, and build using the bundled compile-time NATS API stub.
- Live NATS/JetStream integration and controller database integration have not
  been run. The actual Machinarchy controller source checkout was not available;
  the controller package is a drop-in integration overlay, not merged into the
  controller repository.


## 2026-11-14 — Host facts capability (Phase 3 initial slice)

### Added

- Added a read-only `system.facts` capability with a versioned and bounded JSON
  response containing selected host identity, OS, kernel, architecture, CPU,
  memory, uptime, root filesystem and Agent runtime facts.
- Added Linux best-effort collection using `/etc/os-release`, `/proc/meminfo`,
  `/proc/uptime` and `statfs`; non-Linux builds return portable baseline facts
  and omit platform metrics until dedicated collectors exist.
- Added tests for schema version, cancellation, strict input validation, bounded
  JSON output and omission of sensitive fields.

### Changed

- Registered `system.facts` as a default read-only capability and included it
  in `runtime.info` capability discovery.
- Updated architecture and user-facing documentation.

### Verification

- Passed the isolated Agent test, race, vet, Linux build and Windows cross-compile
  harness with the bundled compile-time NATS stub and local protocol checkout.
  This is not a real NATS integration test and does not replace the declared
  Go 1.26 CI run.


## 2026-11-14 — Host facts shared contract and controller integration overlay (Phase 4 slice)

### Added

- Added `machinarchy-protocol/hostfacts/v1` with strict JSON decoding, schema versioning, size limits and field consistency validation.
- Added controller host facts result processing, authoritative operation matching, idempotent snapshot-store contract and authenticated HTTP route adapters.
- Added a result-processing hook that runs after generic result persistence and before Agent acknowledgement; a host-facts persistence failure therefore causes a safe retry.

### Changed

- Updated the quick-start, rollout and compatibility documentation to use protocol module v0.2.2.
- Agent facts DTOs now alias the shared protocol types and collected facts are validated before serialization.
- Bumped the Agent protocol-module dependency to v0.2.2. The Agent event envelope remains protocol v2.

### Verification

- Agent isolated harness passed shared facts contract tests, unit tests, race detector, `go vet`, Linux build and Windows cross-compilation using the compile-time NATS stub.
- Controller overlay isolated harness passed shared facts contract tests, unit tests, race detector, `go vet` and build using the compile-time NATS stub.
- No live JetStream/controller database integration was run. The backend archive available in the workspace is an older HTTP-polling controller and does not match the current NATS-based Agent/controller architecture; this remains a controller integration overlay.


## 2026-11-14 — Phase 5 bounded service management

### Added

- Added shared `services/v1` request/response contracts for service status and
  constrained lifecycle operations.
- Added opt-in Linux/systemd `service.status` and `service.control` capabilities.
- Added exact local `.service` allowlisting, a separate mutation opt-in, fixed
  systemctl argument vectors, bounded status parsing and operation cancellation.
- Added a minimal systemctl child environment so Agent broker credentials and
  arbitrary process variables are not inherited.
- Added configuration validation, documentation, rollout notes and tests for
  allowlist enforcement, supported actions, output validation and cancellation.

### Deliberately excluded

- Windows SCM and macOS launchd providers.
- `enable`, `disable`, `reload`, unit-file changes and generic service-manager
  commands.
- Desired-state reconciliation (`service.ensure`), health checks and restart
  policy management.
- Any Agent-side privilege escalation or broad privileged helper.

### Verification

- Isolated shared protocol and Agent unit tests, race detector, `go vet`, Linux
  build and Windows cross-compilation passed with the bundled compile-time NATS
  stub and Go 1.23 compatibility harness.
- Real Go 1.26 CI, real NATS/JetStream, systemd/polkit permission behavior and
  controller authorization/integration remain to be verified.


## 2026-11-14 — Phase 1 minimal Agent core and scope hardening

### Removed

- Removed Agent-side `exec.command` and `exec.script` implementations, tests,
  process-group cancellation helpers and execution-specific configuration.
- Removed obsolete execution environment settings and documentation from the
  Agent configuration template and capability reference.

### Changed

- Narrowed the Agent capability profile to `runtime.info`, `system.facts`, and
  opt-in `service.status` / `service.control` for exact local systemd unit
  allowlists.
- Added regression tests for the baseline capability set, opt-in service
  capability registration, and `runtime.info` capability advertisement.
- Extracted the generic bounded output buffer and normalized capability error
  handling from the removed execution implementation so systemd operations
  retain bounded output capture and structured failure results.
- Clarified that shared `execution/v1` contracts remain in the protocol module
  for the controller's independent SSH transport; the Agent no longer exposes
  generic remote command or shell-script execution.
- Updated the Agent README, architecture, security, configuration and phase
  documentation to match the approved minimal OS-management scope.

### Files changed

- Runtime/configuration: `internal/agent/config.go`,
  `internal/agent/config_test.go`, `internal/agent/dispatcher.go`,
  `internal/agent/dispatcher_test.go`, `internal/agent/capabilities_test.go`,
  and new `internal/agent/capability_output.go`.
- Removed: `internal/agent/execution.go`,
  `internal/agent/execution_test.go`, `internal/agent/process_unix.go`,
  `internal/agent/process_windows.go`, `docs/architecture/execution.md`, and
  `docs/security/execution.md`.
- Configuration and policy: `.env.example`, `AGENTS.md`, `SECURITY.md`,
  `docs/configuration/reference.md`, and `docs/security/threat-model.md`.
- Product and operations documentation: `README.md`, `CHANGELOG.md`,
  `docs/architecture/overview.md`, `docs/architecture/operational-runtime.md`,
  `docs/operations/phase1-minimal-agent-core.md`,
  `docs/operations/phase3-host-facts.md`,
  `docs/operations/phase5-service-management.md`,
  `docs/deployment/docker.md`, and `docs/protocol/compatibility.md`.
- Updated `scripts/verify-agent-isolated.sh` output label.

### Verification

- Passed `scripts/verify-agent-isolated.sh` with the local shared protocol
  checkout: protocol tests and vet, Agent unit tests, race detector, `go vet`,
  Linux build and Windows cross-compilation.
- `make fmt-check` passed.
- The repository declares Go 1.26.0; this environment provides Go 1.23.2 and
  cannot download the required toolchain. Verification therefore used the
  temporary Go 1.23 harness and compile-time NATS stub. Real Go 1.26 CI, actual
  NATS v1.55.0, live JetStream, systemd/Polkit and controller end-to-end tests
  remain outstanding.


## 2026-11-14 — Phase 2 native Linux binary deployment

### Added

- Added versioned Linux AMD64/ARM64 release archive packaging with the Agent
  binary, systemd unit, production environment template, install/uninstall/
  rollback scripts, install guide and build metadata.
- Added release packaging smoke tests and a `make deployment-check` target.
- Added `machinarchy-agent --check-config` and documented validation through a
  transient systemd unit using the same EnvironmentFile and Agent UID/GID.
- Added one-step rollback support that swaps current and previous binary/unit
  copies while preserving Agent identity and operation state.
- Added explicit non-destructive uninstall and separately confirmed purge mode.

### Changed

- Reworked systemd installation to use dynamically allocated system account IDs
  rather than fixed UID/GID values, verify the system manager is reachable,
  preserve existing config/state, atomically replace binaries and units, and
  restart only a service that was already active. Uninstall refuses to remove
  the binary if an active service cannot be stopped cleanly.
- Corrected `/etc/machinarchy-agent` ownership to `root:machagent` mode `0750`,
  allowing the unprivileged Agent to read its configured credentials while
  keeping configuration management restricted to root.
- Updated release CI to run tests/race/vet and deployment packaging checks, then
  publish versioned archives and checksums instead of loose architecture-named
  binaries.
- Updated native installation, release, rollback, compatibility and README
  documentation. Docker host management remains explicitly unsupported in this
  phase.

### Files changed

- `.github/workflows/release.yml`, `Makefile`, `README.md`, `CHANGELOG.md`,
  `docs/deployment/systemd.md`, `docs/operations/release-process.md`,
  `docs/operations/rollback.md`, `docs/operations/compatibility-matrix.md`,
  new `docs/operations/phase2-native-binary-deployment.md`, `ChangeLogAI.md`.
- `cmd/machinarchy-agent/main.go`, `deployments/systemd/machinarchy-agent.service`
  and new `deployments/systemd/agent.env.example`.
- `scripts/install-systemd.sh`, new `scripts/uninstall-systemd.sh`,
  `scripts/rollback-systemd.sh`, `scripts/package-release.sh`,
  `scripts/test-release-package.sh`, `scripts/verify-systemd-unit.sh`, and the
  isolated verification harness `scripts/verify-agent-isolated.sh`.

### Verification

- Shell syntax checks, release archive packaging smoke tests, SHA-256 validation
  and systemd unit verification are run via `make deployment-check`.
- Full Go 1.26 build/test/race/vet and release workflow have not been run in this
  environment because the Go 1.26 toolchain is unavailable and network access to
  the Go toolchain proxy is blocked. Real installation/upgrade/rollback against
  a systemd VM still needs to be exercised before declaring deployment
  production-ready.


## 2026-11-14 — Phase 3 Docker Engine deployment and host OS integration

### Changed
- Added the `systemctl` client to the Docker runtime image while keeping the
  Agent process unprivileged and not running systemd inside the container.
- Added the default host-facts-only Compose deployment and a separate optional
  systemd D-Bus overlay.
- Added a host preparation script that validates D-Bus socket permissions,
  avoids adding a supplemental host group when the socket is already accessible
  to other users, reserves host UID 10001 for `machagent`, and installs a
  Polkit rule restricted to start/stop/restart of explicit service units.
- Added a policy removal script.
- Added container detection so `system.facts` omits the container overlay's
  filesystem size rather than misreporting it as host root filesystem data.
- Mounts host `/etc/os-release` at `/run/machinarchy-host/os-release` rather
  than over the image's potentially symlinked `/etc/os-release`; container
  facts omit distribution metadata when the host mount is missing.
- Updated Docker image publishing to support AMD64 and ARM64.
- Updated Agent repository instructions, threat model, compatibility matrix,
  README, Docker deployment guide, and implementation history.

### Verification
- Shared protocol and Agent unit tests passed in the isolated Go 1.23 harness.
- Agent race detector, `go vet`, Linux build, CLI config validation and Windows
  test cross-compilation passed in the isolated harness.
- Native release packaging, systemd unit verification and Docker deployment
  static shell/Compose checks passed.
- Both Compose YAML files parsed successfully with PyYAML.
- Live Docker image builds, D-Bus connectivity, Polkit authorization and
  controller/NATS end-to-end tests remain unverified in this environment.
