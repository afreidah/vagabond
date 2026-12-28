// -------------------------------------------------------------------------------
// Node Status Tests
//
// Author: Alex Freidah
//
// How node status reads a node's state from its record. Listing a connected
// node runs against a real agent in the disable, enable and drain tests.
// -------------------------------------------------------------------------------

package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/api"
)

// A node reads enabled with no record, disabled when turned off or once a
// drain has nothing left to stop, and draining while workloads it will stop
// still run.
func TestNodeState(t *testing.T) {
	deadline := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		node api.NodeListStub
		want string
	}{
		{api.NodeListStub{Executions: 2}, "enabled"},
		{api.NodeListStub{Disabled: &api.Disabled{At: deadline}, Executions: 2}, "disabled"},
		{api.NodeListStub{Disabled: &api.Disabled{At: deadline, Deadline: &deadline}, Executions: 2}, "draining"},
		{api.NodeListStub{Disabled: &api.Disabled{At: deadline, Deadline: &deadline}}, "disabled"},
	} {
		if got := nodeState(&tc.node); got != tc.want {
			t.Errorf("nodeState(%+v) = %q, want %q", tc.node, got, tc.want)
		}
	}
}

// The table has a STATUS column after the pool, with each node's state, then
// the server the node is connected to.
func TestNodeTable(t *testing.T) {
	got := nodeTable([]api.NodeListStub{{Name: "box1", Pool: "homelab", Server: "web1", Disabled: &api.Disabled{}}})

	header, row, _ := strings.Cut(got, "\n")
	if !strings.HasPrefix(header, "NAME  POOL     STATUS    SERVER") || !strings.HasPrefix(row, "box1  homelab  disabled  web1") {
		t.Errorf("table =\n%s\nwant STATUS after POOL reading disabled, then SERVER", got)
	}
}

// An executor the agent cannot reach is marked in the executors column, and a
// line under the table says why; a node without one adds no line.
func TestNodeTable_UnavailableExecutor(t *testing.T) {
	got := nodeTable([]api.NodeListStub{
		{Name: "box1", Executors: []string{"containerd"}},
		{
			Name: "box2", Executors: []string{"containerd", "firecracker"},
			Unavailable: map[string]string{"firecracker": "containerd does not answer"},
		},
	})

	lines := strings.Split(got, "\n")
	if len(lines) != 5 || !strings.Contains(lines[2], "containerd,firecracker(unavailable)") || lines[3] != "" ||
		lines[4] != "box2: firecracker is unavailable: containerd does not answer" {
		t.Errorf("table =\n%s\nwant firecracker marked on box2 and its reason below the table", got)
	}

	if strings.Contains(lines[1], "unavailable") {
		t.Errorf("box1's row = %q, want nothing marked", lines[1])
	}
}
