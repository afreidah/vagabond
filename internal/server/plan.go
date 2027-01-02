// -------------------------------------------------------------------------------
// Plan Route
//
// Author: Alex Freidah
//
// Where a job would run, from a file or a registered job, without dispatching
// or reserving anything. The same admission and ranking job plan prints.
// -------------------------------------------------------------------------------

package server

import (
	"errors"
	"net/http"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/jobspec"
	"github.com/afreidah/vagabond/internal/scheduler"
	"github.com/afreidah/vagabond/internal/submission"
)

// planJob answers with where each task of a job file or registered job would
// run, priced from the ledger but reserving nothing, and for a periodic job
// file when it would first launch.
func (s *Server) planJob(r *http.Request) (any, error) {
	var req api.PlanRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}

	res, ns, err := s.planned(r, &req)
	if err != nil {
		return nil, err
	}

	j := res.Job
	inputs := s.registry.Inputs(ns, s.ledger.Standing)
	plan := api.Plan{Tasks: make([]api.TaskPlan, 0, len(j.Tasks)), Warnings: res.Warnings}

	for i := range j.Tasks {
		task := &j.Tasks[i]

		taskReq, diags := scheduler.NewRequest(task, j.Routing, s.tiers)
		if diags.HasErrors() {
			return nil, invalidJob(diags)
		}

		plan.Tasks = append(plan.Tasks, taskPlanOf(j.Name, task, scheduler.PlanTask(taskReq, inputs)))
	}

	// A file is not registered yet, so its first launch would count from now
	if req.Source != "" && j.Periodic.Active() {
		plan.NextLaunch = nextLaunch(j.Periodic, s.now())
	}

	return plan, nil
}

// planned loads the job a plan request names, from its Source or its registered
// Name, as the job plugins left it, and resolves the namespace it plans in.
func (s *Server) planned(r *http.Request, req *api.PlanRequest) (*submission.Result, string, error) {
	in := jobspec.Input{Meta: req.Meta}

	switch {
	case req.Source != "" && req.Name != "":
		return nil, "", badRequest(errors.New("a plan names a Source or a Name, not both"))

	case req.Name != "":
		res, origin, err := s.registered(r, submission.Plan, req.Name, in)

		return res, origin.Namespace, err

	default:
		res, origin, err := s.fromSource(r, submission.Plan, req.Source, in)

		return res, origin.Namespace, err
	}
}
