package capabilities

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// system.packages lists installed packages (ADR-0005). It only reads: a fixed
// binary with fixed arguments, no shell and nothing from the controller.

// maxPackageManagerOutput bounds what is read from the package manager.
const maxPackageManagerOutput = 4 << 20

type packageCommand struct {
	manager string
	path    string
	args    []string
}

// packageSource selects the package manager of the host.
type packageSource func() (packageCommand, error)

var (
	dpkgCommand = packageCommand{
		manager: agentv1.PackageManagerDpkg, path: "/usr/bin/dpkg-query",
		args: []string{"-W", `-f=${db:Status-Status}\t${Package}\t${Version}\t${Architecture}\n`},
	}
	rpmCommand = packageCommand{
		manager: agentv1.PackageManagerRPM, path: "/usr/bin/rpm",
		args: []string{"-qa", "--qf", `%{NAME}\t%{EPOCH}\t%{VERSION}-%{RELEASE}\t%{ARCH}\n`},
	}
)

const dpkgStatusFile = "/var/lib/dpkg/status"

// hostPackageSource prefers dpkg only where it has a database: an rpm host may
// have the dpkg tools installed, and a dpkg host the rpm tool.
func hostPackageSource() packageSource {
	return func() (packageCommand, error) {
		if info, err := os.Stat(dpkgStatusFile); err == nil && info.Size() > 0 && executable(dpkgCommand.path) {
			return dpkgCommand, nil
		}
		if executable(rpmCommand.path) {
			return rpmCommand, nil
		}
		return packageCommand{}, errors.New("no supported package manager (dpkg or rpm)")
	}
}

func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

func systemPackages(source packageSource, maxOutput int) Capability {
	if maxOutput <= 0 || maxOutput > agentv1.MaxPackagesOutput {
		maxOutput = agentv1.MaxPackagesOutput
	}
	return Func(func(ctx context.Context, input json.RawMessage) (json.RawMessage, error) {
		if err := requireEmptyObject(input); err != nil {
			return nil, err
		}
		command, err := source()
		if err != nil {
			return nil, err
		}
		out, cut, err := listPackages(ctx, command)
		if err != nil {
			return nil, err
		}
		packages, truncated := parsePackages(command.manager, out)
		// An empty list would read as "nothing is installed".
		if len(packages) == 0 {
			return nil, fmt.Errorf("%s reported no installed package", command.manager)
		}
		return marshalPackages(agentv1.SystemPackages{
			CollectedAt: time.Now().UTC(), Manager: command.manager,
			Packages: packages, Truncated: truncated || cut,
		}, maxOutput)
	})
}

// listPackages runs the package manager. cut reports output beyond the bound,
// which is dropped along with the line it broke.
func listPackages(ctx context.Context, command packageCommand) (out string, cut bool, err error) {
	cmd := exec.CommandContext(ctx, command.path, command.args...) // #nosec G204 -- fixed binary and arguments.
	stdout := &boundedBuffer{limit: maxPackageManagerOutput}
	cmd.Stdout, cmd.Stderr = stdout, &boundedBuffer{limit: 1024}
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	cmd.Dir = "/"
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", false, ctxErr
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", false, fmt.Errorf("%s exited with status %d", command.manager, exitErr.ExitCode())
		}
		return "", false, fmt.Errorf("%s could not be run", command.manager)
	}
	out = stdout.String()
	if stdout.truncated {
		out = out[:max(strings.LastIndexByte(out, '\n'), 0)]
	}
	return out, stdout.truncated, nil
}

// parsePackages returns the installed packages, sorted. truncated reports an
// installed package that was left out.
func parsePackages(manager, out string) (packages []agentv1.Package, truncated bool) {
	for _, line := range bytes.Split([]byte(out), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		fields := strings.Split(string(line), "\t")
		if len(fields) != 4 {
			truncated = true
			continue
		}
		var p agentv1.Package
		switch manager {
		case agentv1.PackageManagerDpkg:
			if fields[0] != "installed" {
				continue
			}
			p = agentv1.Package{Name: fields[1], Version: fields[2], Architecture: fields[3]}
		default:
			// Imported signing keys are listed as packages.
			if fields[0] == "gpg-pubkey" {
				continue
			}
			p = agentv1.Package{Name: fields[0], Version: fields[2], Architecture: fields[3]}
			if fields[1] != "(none)" {
				p.Version = fields[1] + ":" + p.Version
			}
			if p.Architecture == "(none)" {
				p.Architecture = ""
			}
		}
		if !packageText(p.Name, agentv1.MaxPackageName) || !packageText(p.Version, agentv1.MaxPackageVersion) ||
			(p.Architecture != "" && !packageText(p.Architecture, agentv1.MaxPackageArchitecture)) {
			truncated = true
			continue
		}
		packages = append(packages, p)
	}
	slices.SortFunc(packages, func(a, b agentv1.Package) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Version, b.Version), cmp.Compare(a.Architecture, b.Architecture))
	})
	if len(packages) > agentv1.MaxPackages {
		packages, truncated = packages[:agentv1.MaxPackages], true
	}
	return packages, truncated
}

func packageText(value string, maxLength int) bool {
	return value != "" && len(value) <= maxLength && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl)
}

// marshalPackages keeps as many leading packages as fit in maxOutput bytes.
func marshalPackages(list agentv1.SystemPackages, maxOutput int) (json.RawMessage, error) {
	encoded, err := json.Marshal(list)
	if err != nil || len(encoded) <= maxOutput {
		return encoded, err
	}
	all := list.Packages
	list.Truncated = true
	tooMany := sort.Search(len(all), func(n int) bool {
		list.Packages = all[:n+1]
		encoded, err := json.Marshal(list)
		return err != nil || len(encoded) > maxOutput
	})
	// A limit too small for any package is reported by the dispatcher.
	list.Packages = all[:tooMany]
	return json.Marshal(list)
}
