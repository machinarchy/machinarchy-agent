package providers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// A package item (ADR-0011) is the one type that runs other programs: the
// distribution's package tools, by fixed path and argv, without a shell. Their
// output decides what happens and never leaves the host.

const (
	managerApt = "apt"
	managerDnf = "dnf"

	aptGet    = "/usr/bin/apt-get"
	aptCache  = "/usr/bin/apt-cache"
	dpkgQuery = "/usr/bin/dpkg-query"
	dnf       = "/usr/bin/dnf"
	rpm       = "/usr/bin/rpm"

	packageLockRetry = time.Second
)

// PackageOptions replaces how a package item reaches the host, for tests. The
// zero value is the real host.
type PackageOptions struct {
	// Manager returns "apt" or "dnf".
	Manager func() (string, error)
	// Run runs a program. With ctx ending, the program is killed; a change is
	// given a context that never ends (ADR-0011 D8).
	Run func(ctx context.Context, path string, args ...string) (programResult, error)
	// Protected lists the packages dnf's configuration protects.
	Protected func() []string
	// LockRetry is how long to wait before asking for a held lock again.
	LockRetry time.Duration
}

type programResult struct {
	output string
	code   int
	// cut reports that the start of the output was dropped.
	cut bool
}

// neverRemoved are never removed, whatever the host allows (ADR-0011 D5).
var neverRemoved = []string{
	"apt", "dpkg", "dnf", "dnf-data", "libdnf", "python3-dnf", "rpm", "rpm-libs", "yum",
	"systemd", "libc6", "glibc", "openssh-server", "sudo", "machinarchy-agent",
}

// PackageType is the provider of package items (ADR-0011).
func PackageType(options PackageOptions) Type {
	if options.Manager == nil {
		options.Manager = hostManager
	}
	if options.Run == nil {
		options.Run = runProgram
	}
	if options.Protected == nil {
		options.Protected = func() []string { return dnfProtected("/etc/dnf/protected.d") }
	}
	if options.LockRetry <= 0 {
		options.LockRetry = packageLockRetry
	}
	return func(raw json.RawMessage) (Resource, error) {
		spec, err := configv1.ParsePackageSpec(raw)
		if err != nil {
			return nil, specFailure(err)
		}
		present := spec.State == nil || *spec.State == configv1.StatePresent
		if !present && slices.Contains(neverRemoved, spec.Name) {
			return nil, failure(configv1.ClassNotAllowed, "no item may remove this package")
		}
		return &packageItem{options: options, name: spec.Name, present: present}, nil
	}
}

type packageItem struct {
	options PackageOptions
	name    string
	present bool
}

type packageObservation struct {
	manager   string
	installed bool
}

// Properties covers the managed property only: the version is not managed.
func (o packageObservation) Properties() any {
	return map[string]string{"state": stateName(o.installed)}
}

func stateName(present bool) string {
	if present {
		return configv1.StatePresent
	}
	return configv1.StateAbsent
}

func (p *packageItem) Key() string { return p.name }

// Observe also checks that a needed change is one the item may make, so that a
// plan reports what an apply would refuse.
func (p *packageItem) Observe(ctx context.Context) (Observation, error) {
	manager, err := p.options.Manager()
	if err != nil {
		return nil, err
	}
	installed, err := p.installed(ctx, manager)
	if err != nil {
		return nil, err
	}
	if installed != p.present {
		if err := p.check(ctx, manager); err != nil {
			return nil, err
		}
	}
	return packageObservation{manager: manager, installed: installed}, nil
}

func (p *packageItem) Diff(observed Observation) []configv1.Change {
	o, ok := observed.(packageObservation)
	if !ok || o.installed == p.present {
		return nil
	}
	return []configv1.Change{{Property: "state", From: stateName(o.installed), To: stateName(p.present)}}
}

// query runs a program that changes nothing and may be stopped.
func (p *packageItem) query(ctx context.Context, path string, args ...string) (programResult, error) {
	result, err := p.options.Run(ctx, path, args...)
	if stopped := ctx.Err(); stopped != nil {
		return programResult{}, stopped
	}
	if errors.Is(err, os.ErrNotExist) {
		return programResult{}, failure(configv1.ClassUnsupportedPlatform, "a package tool is missing")
	}
	if err != nil {
		return programResult{}, failure(configv1.ClassIOError, "a package tool could not be run")
	}
	return result, nil
}

// dpkg knows lower-case names only, and its tools reject others.
func aptName(name string) bool { return name == strings.ToLower(name) && !strings.Contains(name, "_") }

func (p *packageItem) installed(ctx context.Context, manager string) (bool, error) {
	unreadable := failure(configv1.ClassIOError, "the package database could not be read")
	if manager == managerDnf {
		result, err := p.query(ctx, rpm, "-q", "--qf", `%{NAME}\n`, "--", p.name)
		switch {
		case err != nil:
			return false, err
		case result.code == 0:
			// rpm also matches "name-version": only the name counts.
			return slices.Contains(strings.Split(result.output, "\n"), p.name), nil
		case strings.Contains(result.output, "is not installed"):
			return false, nil
		}
		return false, unreadable
	}
	if !aptName(p.name) {
		return false, nil
	}
	rows, err := p.dpkgRows(ctx)
	if err != nil {
		return false, err
	}
	broken := false
	for _, row := range rows {
		switch row.status {
		case "installed":
			return true, nil
		case "config-files", "not-installed":
		default:
			broken = true
		}
	}
	if broken {
		return false, failure(configv1.ClassPreconditionFailed, "the package is half installed")
	}
	return false, nil
}

type dpkgRow struct {
	status    string
	protected bool
}

func (p *packageItem) dpkgRows(ctx context.Context) ([]dpkgRow, error) {
	result, err := p.query(ctx, dpkgQuery, "-W", `-f=${Package}\t${db:Status-Status}\t${Essential}\t${Protected}\n`, "--", p.name)
	if err != nil {
		return nil, err
	}
	if result.code == 1 && strings.Contains(result.output, "no packages found") {
		return nil, nil
	}
	if result.code != 0 {
		return nil, failure(configv1.ClassIOError, "the package database could not be read")
	}
	var rows []dpkgRow
	for line := range strings.SplitSeq(result.output, "\n") {
		if fields := strings.Split(line, "\t"); len(fields) == 4 && fields[0] == p.name {
			rows = append(rows, dpkgRow{status: fields[1], protected: fields[2] == "yes" || fields[3] == "yes"})
		}
	}
	return rows, nil
}

// check refuses a change that would do more than the item says (ADR-0011 D2,
// D4 and D5). It only simulates.
func (p *packageItem) check(ctx context.Context, manager string) error {
	if p.present {
		if err := p.available(ctx, manager); err != nil {
			return err
		}
	} else if err := p.removable(ctx, manager); err != nil {
		return err
	}
	if manager == managerDnf {
		return p.simulateDnf(ctx)
	}
	return p.simulateApt(ctx)
}

// available: the repository metadata has a package of exactly this name. Both
// package managers would otherwise take a pattern or a virtual name.
func (p *packageItem) available(ctx context.Context, manager string) error {
	missing := failure(configv1.ClassPreconditionFailed, "no package of exactly this name is available")
	if manager == managerDnf {
		result, err := p.query(ctx, dnf, "-q", "repoquery", "--qf", `%{name}\n`, "--", p.name)
		switch {
		case err != nil:
			return err
		case result.code != 0:
			return failure(configv1.ClassIOError, "the repository metadata could not be read")
		case !slices.Contains(strings.Split(result.output, "\n"), p.name):
			return missing
		}
		return nil
	}
	if !aptName(p.name) {
		return missing
	}
	result, err := p.query(ctx, aptCache, "policy", "--", p.name)
	if err != nil {
		return err
	}
	if result.code != 0 {
		return failure(configv1.ClassIOError, "the repository metadata could not be read")
	}
	found := false
	for line := range strings.SplitSeq(result.output, "\n") {
		switch {
		case !strings.HasPrefix(line, " "):
			found = line == p.name+":"
		case found && strings.HasPrefix(line, "  Candidate: ") && !strings.HasSuffix(line, "(none)"):
			return nil
		}
	}
	return missing
}

func (p *packageItem) removable(ctx context.Context, manager string) error {
	protected := failure(configv1.ClassNotAllowed, "the distribution protects this package")
	if manager == managerDnf {
		if slices.Contains(p.options.Protected(), p.name) {
			return protected
		}
		return nil
	}
	rows, err := p.dpkgRows(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(rows, func(row dpkgRow) bool { return row.protected }) {
		return protected
	}
	return nil
}

var (
	errOtherPackages = failure(configv1.ClassPreconditionFailed, "the change would remove, upgrade or downgrade another package")
	errUnresolved    = failure(configv1.ClassPreconditionFailed, "the package manager cannot make this change")
)

func (p *packageItem) simulateApt(ctx context.Context) error {
	args := p.aptArgs()
	result, err := p.query(ctx, aptGet, append([]string{"-s"}, args...)...)
	if err != nil {
		return err
	}
	if result.code != 0 || result.cut {
		return errUnresolved
	}
	named := 0
	for line := range strings.SplitSeq(result.output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name, _, _ := strings.Cut(fields[1], ":")
		switch fields[0] {
		case "Inst":
			// "[old]" before the new version: an installed package changes.
			if !p.present || (len(fields) > 2 && strings.HasPrefix(fields[2], "[")) {
				return errOtherPackages
			}
			if name == p.name {
				named++
			}
		case "Remv", "Purg":
			if p.present || name != p.name {
				return errOtherPackages
			}
			named++
		}
	}
	// Removal names the package once: more means several architectures.
	if named == 0 || (!p.present && named > 1) {
		return errUnresolved
	}
	return nil
}

func (p *packageItem) aptArgs() []string {
	args := []string{"-q", "-y", "-o", "APT::Get::AutomaticRemove=false"}
	if !p.present {
		return append(args, "remove", "--", p.name)
	}
	return append(args, "--no-remove",
		"-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold",
		"install", "--", p.name)
}

func (p *packageItem) dnfArgs(answer string) []string {
	args := []string{answer, "--setopt=exit_on_lock=True", "--setopt=obsoletes=False",
		"--setopt=clean_requirements_on_remove=False"}
	verb := "install"
	if !p.present {
		verb = "remove"
	}
	return append(args, verb, "--", p.name)
}

// simulateDnf reads the summary of a transaction dnf is told not to run.
func (p *packageItem) simulateDnf(ctx context.Context) error {
	result, err := p.retryLocked(ctx, func() (programResult, error) {
		return p.query(ctx, dnf, p.dnfArgs("--assumeno")...)
	})
	if err != nil {
		return err
	}
	_, summary, found := strings.Cut(result.output, "\nTransaction Summary\n")
	if !found || result.cut {
		return errUnresolved
	}
	counts := map[string]int{}
	for line := range strings.SplitSeq(summary, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || (fields[len(fields)-1] != "Package" && fields[len(fields)-1] != "Packages") {
			continue
		}
		count, err := strconv.Atoi(fields[len(fields)-2])
		if err != nil {
			return errUnresolved
		}
		counts[strings.Join(fields[:len(fields)-2], " ")] += count
	}
	want := "Install"
	if !p.present {
		want = "Remove"
	}
	for action := range counts {
		if action != want {
			return errOtherPackages
		}
	}
	switch {
	case counts[want] == 0:
		return errUnresolved
	case !p.present && counts[want] > 1:
		return errOtherPackages
	}
	return nil
}

// lockHeld reports the messages with which the tools give up on a held lock.
func lockHeld(result programResult) bool {
	if result.code == 0 {
		return false
	}
	for line := range strings.SplitSeq(result.output, "\n") {
		if strings.HasPrefix(line, "E: Could not get lock ") || strings.HasPrefix(line, "E: Unable to acquire the dpkg frontend lock") ||
			strings.Contains(line, "can't create transaction lock on ") ||
			(strings.HasPrefix(line, "Error: ") && strings.Contains(line, "already locked")) {
			return true
		}
	}
	return false
}

// retryLocked runs again while another process holds the package manager's
// lock, until ctx ends (ADR-0011 D8).
func (p *packageItem) retryLocked(ctx context.Context, run func() (programResult, error)) (programResult, error) {
	for {
		result, err := run()
		if err != nil || !lockHeld(result) {
			return result, err
		}
		select {
		case <-ctx.Done():
			return programResult{}, ctx.Err()
		case <-time.After(p.options.LockRetry):
		}
	}
}

// Apply simulates once more, right before the change: another process may have
// installed something that depends on the package since the observation.
func (p *packageItem) Apply(ctx context.Context, observed Observation) (bool, error) {
	o, ok := observed.(packageObservation)
	if !ok {
		return false, failure(configv1.ClassInternal, "no observation")
	}
	if err := p.check(ctx, o.manager); err != nil {
		return false, err
	}
	path, args := aptGet, p.aptArgs()
	if o.manager == managerDnf {
		path, args = dnf, p.dnfArgs("-y")
	}
	result, err := p.retryLocked(ctx, func() (programResult, error) {
		// The last moment at which the item may still be stopped.
		if err := ctx.Err(); err != nil {
			return programResult{}, err
		}
		// Once started the program is left to finish: a package manager killed
		// half-way can leave its database broken.
		result, err := p.options.Run(context.WithoutCancel(ctx), path, args...)
		if err != nil {
			return programResult{}, failure(configv1.ClassIOError, "the package manager could not be run to its end")
		}
		return result, nil
	})
	var known *Failure
	switch {
	case errors.As(err, &known):
		return true, err
	case err != nil:
		return false, err // stopped before a change
	case result.code == 0:
		return true, nil
	}
	return classify(result.output)
}

// classify names why a change failed. Only the downloading failures are known
// to have changed nothing.
func classify(output string) (bool, error) {
	switch {
	case strings.Contains(output, "No space left on device"):
		return true, failure(configv1.ClassInsufficientResources, "no space left for the package")
	case strings.Contains(output, "E: Failed to fetch ") || strings.Contains(output, "Error downloading packages"):
		return false, failure(configv1.ClassIOError, "the package could not be downloaded")
	}
	return true, failure(configv1.ClassPreconditionFailed, "the package manager reported a failure; see its log on the host")
}

const dpkgDatabase = "/var/lib/dpkg/status"

// hostManager prefers apt only where dpkg has a database, as system.packages
// does: an rpm host may have the dpkg tools installed.
func hostManager() (string, error) {
	if info, err := os.Stat(dpkgDatabase); err == nil && info.Size() > 0 && isProgram(aptGet) {
		return managerApt, nil
	}
	if isProgram(dnf) && isProgram(rpm) {
		return managerDnf, nil
	}
	return "", failure(configv1.ClassUnsupportedPlatform, "this host has neither apt nor dnf")
}

func isProgram(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// dnfProtected reads the names dnf's configuration directory protects.
func dnfProtected(directory string) []string {
	files, err := filepath.Glob(filepath.Join(directory, "*.conf"))
	if err != nil {
		return nil
	}
	var names []string
	for _, file := range files {
		data, err := os.ReadFile(file) //nolint:gosec // G304: root's own dnf configuration
		if err != nil {
			continue
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			if name := strings.TrimSpace(line); name != "" && !strings.HasPrefix(name, "#") {
				names = append(names, name)
			}
		}
	}
	return names
}
