// -------------------------------------------------------------------------------
// Wire Conversions Tests
//
// Author: Alex Freidah
//
// A workload's charge on a node and the room left for one, a node's executor
// found by name, and a status
// whose state internal/execution does not name refused on the way in.
// -------------------------------------------------------------------------------

package agentrpc

import (
	"testing"
	"time"

	"github.com/afreidah/vagabond/internal/execution"
)

// A workload takes what it declared, plus its executor's overhead and its share
// per GiB of the declared memory, rounded up.
func TestCharge(t *testing.T) {
	microVM := &NodeExecutor{Overhead: &Resources{Memory: 32}, MemoryOverheadPerGib: 4}

	tests := []struct {
		name     string
		exec     *NodeExecutor
		declared *Resources
		cpu, mem int64
	}{
		{"no executor", nil, &Resources{Cpu: 1000, Memory: 512}, 1000, 512},
		{"overhead only", &NodeExecutor{Overhead: &Resources{Cpu: 50, Memory: 32}}, &Resources{Cpu: 1000, Memory: 512}, 1050, 544},
		{"whole GiBs", microVM, &Resources{Cpu: 2000, Memory: 8192}, 2000, 8256},
		{"part of a GiB rounds up", microVM, &Resources{Memory: 64}, 0, 97},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.exec.Charge(tt.declared); got.GetCpu() != tt.cpu || got.GetMemory() != tt.mem {
				t.Errorf("Charge() = %+v, want %d and %d", got, tt.cpu, tt.mem)
			}
		})
	}
}

// Room is the largest size whose charge fits: it fits, and a MiB more does
// not.
func TestRoom(t *testing.T) {
	exec := &NodeExecutor{Overhead: &Resources{Cpu: 50, Memory: 32}, MemoryOverheadPerGib: 4}

	for free := int64(33); free <= 20_000; free++ {
		cpu, mem := exec.Room(1000, free)
		if cpu != 950 {
			t.Fatalf("Room(1000, %d) cpu = %d, want 950", free, cpu)
		}

		if got := exec.Charge(&Resources{Memory: mem}).GetMemory(); got > free {
			t.Fatalf("Room(_, %d) = %d, which charges %d", free, mem, got)
		}

		if got := exec.Charge(&Resources{Memory: mem + 1}).GetMemory(); got <= free {
			t.Fatalf("Room(_, %d) = %d, but %d MiB also fits at %d", free, mem, mem+1, got)
		}
	}

	if cpu, mem := (*NodeExecutor)(nil).Room(1000, 512); cpu != 1000 || mem != 512 {
		t.Errorf("Room() with no executor = %d, %d, want 1000, 512", cpu, mem)
	}
}

// A node's executor is found by its name, and one it does not run is nil.
func TestNodeRegisterRequest_Executor(t *testing.T) {
	node := &NodeRegisterRequest{Executors: []*NodeExecutor{
		{Name: ExecutorContainerd},
		{Name: ExecutorFirecracker, Overhead: &Resources{Memory: 32}},
	}}

	if got := node.Executor(ExecutorFirecracker); got.GetOverhead().GetMemory() != 32 {
		t.Errorf("Executor(firecracker) = %+v, want its 32 MiB overhead", got)
	}

	if got := (&NodeRegisterRequest{}).Executor(ExecutorFirecracker); got != nil {
		t.Errorf("Executor() on a node without it = %+v, want nil", got)
	}
}

// A status reads back with its state, and one naming no state is refused
// rather than read as a state nothing moves to.
func TestExecutionStatus_Execution(t *testing.T) {
	var id execution.ID

	now := time.Now()

	st, err := (&ExecutionStatus{State: string(execution.StateRunning), ProviderId: "p"}).Execution(id, now)
	if err != nil || st.State != execution.StateRunning || st.ProviderID != "p" || !st.UpdatedAt.Equal(now) {
		t.Errorf("Execution() = %+v, %v; want running as observed now", st, err)
	}

	if _, err := (&ExecutionStatus{State: "paused"}).Execution(id, now); err == nil {
		t.Error("Execution() of an unknown state = nil, want an error")
	}
}
