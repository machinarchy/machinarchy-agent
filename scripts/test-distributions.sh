#!/usr/bin/env bash
# Runs the provider tests as root in a disposable, offline container of each
# supported distribution (machinarchy ADR-067). Needs Docker.
#
# Service items need systemd as PID 1, so each image first gets systemd
# installed (with network access) and then runs it in a --privileged container.
# Run this only on a machine whose Docker you can give that to.
#
# The test binary is built on this machine, statically like a release. The rpm test packages are built first, in one
# container that has network access; the tests themselves have none. GOARCH picks the architecture (default: the
# host's); DISTRO_IMAGES replaces the image list.
set -euo pipefail

# Debian 12 and 13, Ubuntu 24.04 and 26.04, Rocky Linux 9; multi-arch digests.
rocky="rockylinux/rockylinux:9@sha256:bb5755f96bec05ff26165e779ec843d7167544be9e50770508f307019a6d05c4"
default_images=(
	"debian:12@sha256:1d04200c2ece1d4d75a2a6f8e11ebce7d86a2ae28b34bb2c9cbb3ee9f4953e75"
	"debian:13@sha256:3cda3ca472ce45507a5109c6a3907093e24d9ae67d55954c9a07a45665dafba2"
	"ubuntu:24.04@sha256:168a88cc61bdd95c8f871e3903d4e0a525e340c2b28a70dadd6d1503ecc7c391"
	"ubuntu:26.04@sha256:a8417def3fc37c2d8cf513fe69ef871d415a45a27847779fae461c5047710edd"
	"$rocky"
)
if [[ -n "${DISTRO_IMAGES:-}" ]]; then
	read -r -a images <<<"$DISTRO_IMAGES"
else
	images=("${default_images[@]}")
fi

cd "$(dirname "$0")/.."
go=${GO:-go}
arch=${GOARCH:-$("$go" env GOHOSTARCH)}
work=$(mktemp -d)
container=
cleanup() {
	[[ -z "$container" ]] || docker rm -f "$container" >/dev/null
	rm -rf "$work"
}
trap cleanup EXIT
chmod 0755 "$work"

CGO_ENABLED=0 GOOS=linux GOARCH="$arch" "$go" test -c -o "$work/providers.test" ./internal/providers

tests=(TestProvidersTwice TestFileProviderAsRoot TestPackageProviderAsRoot TestServiceProviderAsRoot TestAccountProvidersAsRoot)
pattern="^($(IFS='|'; echo "${tests[*]}"))\$"
if [[ "${images[*]}" == *rocky* ]]; then
	mkdir "$work/rpm"
	docker run --rm --platform "linux/$arch" -e OWNER="$(id -u):$(id -g)" -v "$work/rpm:/out" -v "$PWD/scripts:/scripts:ro" \
		"$rocky" bash /scripts/build-rpm-fixtures.sh /out
fi
for image in "${images[@]}"; do
	echo "== ${image%@*} linux/$arch"
	# The same base, plus systemd where the image has none.
	booted="machinarchy-agent-distro-test:$(printf '%s' "$image-$arch" | cksum | cut -d' ' -f1)"
	docker build -q --platform "linux/$arch" -t "$booted" --build-arg BASE="$image" - >/dev/null <<-'DOCKERFILE'
		ARG BASE
		FROM ${BASE}
		RUN if command -v apt-get >/dev/null; then \
		      apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends systemd; \
		    else dnf install -y -q systemd; fi
	DOCKERFILE
	container=$(docker run -d --privileged --network none --platform "linux/$arch" \
		--tmpfs /run --tmpfs /run/lock -v "$work:/harness:ro" "$booted" /usr/lib/systemd/systemd)
	state=
	for _ in $(seq 60); do
		state=$(docker exec "$container" systemctl is-system-running 2>/dev/null || true)
		[[ "$state" == running || "$state" == degraded ]] && break
		sleep 1
	done
	[[ "$state" == running || "$state" == degraded ]] || { echo "systemd did not start on $image: $state" >&2; exit 1; }
	docker exec -e MACHINARCHY_AGENT_CONTAINER_TEST=1 -e MACHINARCHY_AGENT_RPM_REPO=/harness/rpm "$container" \
		/harness/providers.test -test.count=1 -test.v -test.run "$pattern" | tee "$work/output"
	docker rm -f "$container" >/dev/null
	container=
	# A skipped or renamed test must not count as a pass.
	for name in "${tests[@]}"; do
		grep -q -- "^--- PASS: $name " "$work/output" || { echo "$name did not pass on $image" >&2; exit 1; }
	done
done
