// -------------------------------------------------------------------------------
// Resuming Dispatches
//
// Author: Alex Freidah
//
// A dispatch whose owner died stops having its lease renewed. The server
// claims every lapsed one, at startup and on a timer, and takes each to its
// end in the background, as it would a dispatch it started.
// -------------------------------------------------------------------------------

package server

import (
	"context"

	"github.com/afreidah/vagabond/internal/dispatch"
	"github.com/afreidah/vagabond/internal/execution"
)

// claim takes over every dispatch whose lease lapsed and resumes each in the
// background. Dispatches this server is running are skipped: their leases
// lapse while the store is unreachable, and the process running them is alive.
func (s *Server) claim(ctx context.Context) error {
	now := s.now()

	claimed, err := s.executions.ClaimDispatches(ctx, s.owner, now, now.Add(s.leaseTTL), s.runningIDs())
	if err != nil {
		return err
	}

	for _, d := range claimed {
		s.resume(ctx, d)
	}

	return nil
}

// resume takes a claimed dispatch to its end in the background, on a context
// that outlives the server's so a shutdown leaves it to the next server rather
// than cancelling its executions, and counts it resumed.
func (s *Server) resume(ctx context.Context, d *execution.Dispatch) {
	origin := dispatch.Origin{Namespace: d.Namespace, Job: d.Job, JobVersion: d.JobVersion, Dispatch: d.ID}

	s.background(ctx, "dispatch.resume", origin, func(ctx context.Context) error {
		s.tel.Metrics.Dispatch.Resumed.Inc()
		s.tel.InfoContext(ctx, "dispatch resumed", "epoch", d.Epoch)

		state, reason, err := s.dispatcher.Resume(ctx, d)
		if err != nil {
			s.tel.WarnContext(ctx, "resuming the dispatch failed", "error", err)

			return err
		}

		s.tel.InfoContext(ctx, "resumed dispatch finished", "state", state, "reason", reason)

		return nil
	})
}
