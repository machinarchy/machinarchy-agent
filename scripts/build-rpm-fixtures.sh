#!/usr/bin/env bash
# Builds the rpm test packages of the package provider and their repository
# into the directory given. Runs inside a disposable Rocky Linux container with
# network access (scripts/test-distributions.sh). The container runs as root;
# OWNER (uid:gid) gets the files, so the caller can remove them.
set -euo pipefail
out=${1:?usage: build-rpm-fixtures.sh DIRECTORY}
if [[ -n "${OWNER:-}" ]]; then
	# On exit, so that a failed build leaves nothing of root's either.
	trap 'chown -R "$OWNER" "$out"' EXIT
fi

dnf -q -y install rpm-build createrepo_c >/dev/null
specs=$(mktemp -d)

# build NAME VERSION [REQUIRES-OR-CONFLICTS] [POST]
build() {
	cat >"$specs/$1-$2.spec" <<-SPEC
		Name: $1
		Version: $2
		Release: 1
		Summary: test
		License: MIT
		BuildArch: noarch
		${3:-}
		%description
		test
		${4:+%post}
		${4:-}
		%files
	SPEC
	rpmbuild -bb --define "_rpmdir $out" "$specs/$1-$2.spec" >/dev/null
}

build mnh-lib 1
build mnh-lib 2
build mnh-app 1 "Requires: mnh-lib" ": >/var/lib/mnh-app.installed"
build mnh-rival 1 "Conflicts: mnh-app"
build mnh-new 1 "Requires: mnh-lib >= 2"
createrepo_c -q "$out"
chmod -R a+rX "$out"
