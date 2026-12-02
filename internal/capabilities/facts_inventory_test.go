package capabilities

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"reflect"
	"strings"
	"testing"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

func TestParseMounts(t *testing.T) {
	data := `/dev/sda2 / ext4 rw 0 0
proc /proc proc rw 0 0
tmpfs /run tmpfs rw 0 0
/dev/sda2 /var/lib/bind ext4 rw 0 0
/dev/sdb1 /srv/my\040data xfs rw 0 0
server:/export /mnt/nfs nfs4 rw 0 0
/dev/sdc1 /home ext4 rw 0 0
tmpfs /home tmpfs ro 0 0
/dev/sdd1 /bad\012name ext4 rw 0 0
short line
`
	want := []mount{
		{device: "/dev/sda2", path: "/", filesystem: "ext4"},
		{device: "/dev/sdb1", path: "/srv/my data", filesystem: "xfs"},
	}
	if got := parseMounts([]byte(data)); !reflect.DeepEqual(got, want) {
		t.Fatalf("mounts = %+v, want %+v", got, want)
	}
}

func TestDiskFactsAreBoundedAndSkipUnreadable(t *testing.T) {
	mounts := []mount{{path: "/gone"}}
	for i := range agentv1.MaxFactDisks + 3 {
		mounts = append(mounts, mount{path: fmt.Sprintf("/d%02d", i)})
	}
	disks := diskFacts(mounts, func(path string) (agentv1.CapacityFacts, bool) {
		return agentv1.CapacityFacts{TotalBytes: 2, AvailableBytes: 1}, path != "/gone"
	})
	if len(disks) != agentv1.MaxFactDisks || disks[0].Mount != "/d00" || disks[0].TotalBytes != 2 {
		t.Fatalf("disks = %+v", disks)
	}
}

func TestInterfaceFacts(t *testing.T) {
	cidr := func(s string) net.Addr {
		ip, ipNet, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		ipNet.IP = ip
		return ipNet
	}
	interfaces := []net.Interface{
		{Name: "lo", Flags: net.FlagUp | net.FlagLoopback},
		{Name: "veth12ab", Flags: net.FlagUp},
		{Name: "docker0"},
		{Name: "eth1", HardwareAddr: net.HardwareAddr{2, 0, 0, 0, 0, 2}},
		{Name: "tunl0"},
		{Name: "eth0", Flags: net.FlagUp, HardwareAddr: net.HardwareAddr{2, 0, 0, 0, 0, 1}},
	}
	got := interfaceFacts(interfaces, func(i net.Interface) ([]net.Addr, error) {
		if i.Name == "eth1" {
			return nil, errors.New("denied")
		}
		return []net.Addr{cidr("fe80::1/64"), cidr("192.0.2.7/24"), cidr("2001:db8::7/64")}, nil
	})
	want := []agentv1.InterfaceFacts{
		{Name: "eth0", MAC: "02:00:00:00:00:01", Up: true, Addresses: []string{"192.0.2.7/24", "2001:db8::7/64"}},
		{Name: "eth1", MAC: "02:00:00:00:00:02"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("interfaces = %+v, want %+v", got, want)
	}
}

func TestMarshalFactsStaysWithinLimit(t *testing.T) {
	facts := agentv1.SystemFacts{Hostname: "host"}
	for range agentv1.MaxFactDisks {
		// "<" is escaped to six bytes in JSON.
		facts.Disks = append(facts.Disks, agentv1.DiskFacts{Mount: strings.Repeat("<", maxMountLength)})
		facts.Interfaces = append(facts.Interfaces, agentv1.InterfaceFacts{Name: strings.Repeat("<", 64)})
	}
	encoded, err := marshalFacts(facts)
	if err != nil || len(encoded) > maxFactsBytes {
		t.Fatalf("len = %d, err = %v", len(encoded), err)
	}
	var got agentv1.SystemFacts
	if err := json.Unmarshal(encoded, &got); err != nil || got.Hostname != "host" || len(got.Disks) == 0 || len(got.Interfaces) == 0 {
		t.Fatalf("facts = %+v, err = %v", got, err)
	}
}
