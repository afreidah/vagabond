// -------------------------------------------------------------------------------
// Task to Workload
//
// Author: Alex Freidah
//
// What an agent is sent: the task's container, already decoded, so the agent
// only runs it. A task that declares no resources gets defaults, because a
// workload with no declared size would take room nothing accounts for.
// -------------------------------------------------------------------------------

package pool

import (
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/afreidah/vagabond/internal/agentrpc"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/plugin"
)

// defaultResources is what a task that declares no CPU or memory is sized at.
// Published in every node's capabilities, so admission checks the same size
// the workload is placed and run at.
var defaultResources = plugin.Resources{CPU: 1000, Memory: 1024}

// workloadOf translates a task into the workload an agent runs. A task with no
// image, or an unreadable environment or timeout, is an admission failure, not
// the node's. No timeout is no timeout: the agent only stops a workload that
// set one. Only a task that sets network.private reaches the node's private
// networks. Its rendered files go with it, and its cache when this
// submission restores or saves one.
func workloadOf(task *job.Task) (*agentrpc.Workload, error) {
	c, err := plugin.ContainerOf(task, defaultResources)
	if err != nil {
		return nil, err
	}

	w := &agentrpc.Workload{
		Image:          c.Image,
		Command:        c.Command,
		Args:           c.Args,
		Env:            c.Env,
		WorkingDir:     c.WorkingDir,
		Resources:      resourcesOf(c.Resources),
		PrivateNetwork: task.Network.NeedsPrivate(),
	}

	for _, f := range c.Files {
		w.Files = append(w.Files, &agentrpc.File{Path: f.Path, Content: []byte(f.Content), Mode: uint32(f.Mode)})
	}

	if c.Timeout > 0 {
		w.Timeout = durationpb.New(c.Timeout)
	}

	if c.Cache != nil {
		w.Cache = &agentrpc.WorkloadCache{
			Paths: c.Cache.Paths, Key: c.Cache.Key, Restored: c.Cache.Restored,
			RestoreUrl: c.Cache.RestoreURL, SaveUrl: c.Cache.SaveURL,
		}
	}

	return w, nil
}

// resourcesOf is a size as the agent protocol carries it, so a workload and
// its reservation never convert it differently.
func resourcesOf(size plugin.Resources) *agentrpc.Resources {
	return &agentrpc.Resources{Cpu: int64(size.CPU), Memory: int64(size.Memory)}
}
