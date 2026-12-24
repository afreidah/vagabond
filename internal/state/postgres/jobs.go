// -------------------------------------------------------------------------------
// Registered Job Persistence
//
// Author: Alex Freidah
//
// Registering is a read and up to four writes in one serializable
// transaction, retried on conflict, so two registers of the same job cannot
// take the same version number; a new version, a stop and a purge each write
// their event in theirs. A periodic job's launch is claimed in one guarded
// statement, so two servers cannot both make it.
// -------------------------------------------------------------------------------

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/afreidah/vagabond/internal/events"
	"github.com/afreidah/vagabond/internal/job"
	"github.com/afreidah/vagabond/internal/jobs"
	"github.com/afreidah/vagabond/internal/ptr"
	db "github.com/afreidah/vagabond/internal/state/postgres/sqlc"
)

// -------------------------------------------------------------------------
// REGISTRY
// -------------------------------------------------------------------------

// Register stores source and the patches job plugins made to it as the job's
// next version when they differ from the current one, with the schedule and
// type spec declares, and reports the job's version afterwards and whether it
// changed. Registering a stopped job always makes a new version.
func (s *Store) Register(
	ctx context.Context, namespace, name string, source []byte, patches []jobs.Patch, spec *job.Job, now time.Time,
) (int64, bool, error) {
	fingerprint := jobs.Fingerprint(source, patches)
	schedule := jobs.Schedule(spec.Periodic)

	encoded, err := json.Marshal(append([]jobs.Patch{}, patches...))
	if err != nil {
		return 0, false, fmt.Errorf("encode job %s's patches: %w", name, err)
	}

	var (
		version int64
		changed bool
	)

	err = s.change(ctx, func(q *db.Queries) (*events.Event, error) {
		current, err := q.CurrentJobVersion(ctx, db.CurrentJobVersionParams{Namespace: namespace, Name: name})

		switch {
		case errors.Is(err, pgx.ErrNoRows):
			current = db.CurrentJobVersionRow{}
		case err != nil:
			return nil, fmt.Errorf("read job %s: %w", name, err)
		case !current.Stopped && current.Fingerprint == fingerprint:
			version, changed = current.Version, false

			return nil, nil
		}

		version, changed = current.Version+1, true

		err = q.InsertJobVersion(ctx, db.InsertJobVersionParams{
			Namespace:   namespace,
			Name:        name,
			Version:     version,
			Source:      string(source),
			Patches:     string(encoded),
			Fingerprint: fingerprint,
			CreatedAt:   now,
		})
		if err != nil {
			return nil, fmt.Errorf("insert job %s version %d: %w", name, version, err)
		}

		if err := q.PointJobAt(ctx, pointAt(namespace, name, version, spec, schedule, now)); err != nil {
			return nil, fmt.Errorf("point job %s at version %d: %w", name, version, err)
		}

		// A job that has just become periodic waits for the next match after now
		wasPeriodic := !current.Stopped && len(current.Crons) > 0
		if schedule != nil && !wasPeriodic {
			err = q.ResetLaunch(ctx, db.ResetLaunchParams{Namespace: namespace, Name: name, LaunchedAt: now})
			if err != nil {
				return nil, fmt.Errorf("record when job %s became periodic: %w", name, err)
			}
		}

		return new(events.OfJob(namespace, name, version, events.Registered)), nil
	})

	return version, changed, err
}

// pointAt is what points job name in namespace at version as of now, with
// spec's type and the crons, zone and overlap rule of schedule when it has
// one.
func pointAt(namespace, name string, version int64, spec *job.Job, schedule *job.Periodic, now time.Time) db.PointJobAtParams {
	point := db.PointJobAtParams{
		Namespace: namespace, Name: name, Version: version, UpdatedAt: now, Crons: []string{}, Service: spec.IsService(),
	}
	if schedule != nil {
		point.Crons, point.TimeZone, point.ProhibitOverlap = schedule.Crons, *schedule.TimeZone, *schedule.ProhibitOverlap
	}

	return point
}

// PeriodicJobs returns every job in any namespace that launches on a
// schedule, with when each last launched.
func (s *Store) PeriodicJobs(ctx context.Context) ([]*jobs.Job, error) {
	rows, err := s.queries.ListPeriodicJobs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list periodic jobs: %w", err)
	}

	return mapRows(rows, jobOf)
}

// ServiceJobs returns every service job in any namespace that is not stopped.
func (s *Store) ServiceJobs(ctx context.Context) ([]*jobs.Job, error) {
	rows, err := s.queries.ListServiceJobs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list service jobs: %w", err)
	}

	return mapRows(rows, jobOf)
}

// ClaimLaunch moves j's last launch from j.Launched to now, and reports whether
// it did. It does not when another server launched j first, or j changed
// version or stopped since it was read.
func (s *Store) ClaimLaunch(ctx context.Context, j *jobs.Job, now time.Time) (bool, error) {
	claimed, err := s.queries.ClaimLaunch(ctx, db.ClaimLaunchParams{
		Namespace: j.Namespace, Name: j.Name, Version: j.Version, Last: j.Launched, Now: now,
	})
	if err != nil {
		return false, fmt.Errorf("claim launch of job %s: %w", j.Name, err)
	}

	return claimed == 1, nil
}

// Job returns a registered job's standing, stopped or not.
func (s *Store) Job(ctx context.Context, namespace, name string) (*jobs.Job, error) {
	row, err := s.queries.GetJob(ctx, db.GetJobParams{Namespace: namespace, Name: name})
	if err != nil {
		return nil, readErr(err, jobs.ErrNotFound, jobNamed(namespace, name))
	}

	return jobOf(&row)
}

// Jobs returns every job registered in namespace, by name.
func (s *Store) Jobs(ctx context.Context, namespace string) ([]*jobs.Job, error) {
	rows, err := s.queries.ListJobs(ctx, namespace)
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}

	return mapRows(rows, jobOf)
}

// Version returns one version of a job, source included.
func (s *Store) Version(ctx context.Context, namespace, name string, version int64) (*jobs.Version, error) {
	row, err := s.queries.GetJobVersion(ctx, db.GetJobVersionParams{
		Namespace: namespace, Name: name, Version: version,
	})
	if err != nil {
		return nil, readErr(err, jobs.ErrNotFound, fmt.Sprintf("%q version %d", name, version))
	}

	var patches []jobs.Patch
	if err := json.Unmarshal([]byte(row.Patches), &patches); err != nil {
		return nil, fmt.Errorf("decode the patches of %q version %d: %w", name, version, err)
	}

	return &jobs.Version{
		Namespace:   row.Namespace,
		Name:        row.Name,
		Version:     row.Version,
		Source:      []byte(row.Source),
		Patches:     patches,
		Fingerprint: row.Fingerprint,
		Created:     row.CreatedAt,
	}, nil
}

// Versions returns every version of a job, newest first, without source or
// patches.
func (s *Store) Versions(ctx context.Context, namespace, name string) ([]*jobs.Version, error) {
	rows, err := s.queries.ListJobVersions(ctx, db.ListJobVersionsParams{Namespace: namespace, Name: name})
	if err != nil {
		return nil, fmt.Errorf("list versions of %s: %w", name, err)
	}

	return mapRows(rows, func(row *db.ListJobVersionsRow) (*jobs.Version, error) {
		return &jobs.Version{
			Namespace:   row.Namespace,
			Name:        row.Name,
			Version:     row.Version,
			Fingerprint: row.Fingerprint,
			Created:     row.CreatedAt,
		}, nil
	})
}

// Stop deregisters a job. Its versions are kept; registering it again revives
// it.
func (s *Store) Stop(ctx context.Context, namespace, name string, now time.Time) error {
	return s.change(ctx, func(q *db.Queries) (*events.Event, error) {
		stopped, err := q.StopJob(ctx, db.StopJobParams{Namespace: namespace, Name: name, UpdatedAt: now})
		if err != nil {
			return nil, fmt.Errorf("stop job %s: %w", name, err)
		}

		if err := affected(int64(len(stopped)), jobs.ErrNotFound, jobNamed(namespace, name)); err != nil {
			return nil, err
		}

		return new(events.OfJob(namespace, name, stopped[0], events.Stopped)), nil
	})
}

// Purge deletes a job, every version of it and its last launch, so
// registering the name again starts at version 1. Its dispatches name it as
// text and are kept.
func (s *Store) Purge(ctx context.Context, namespace, name string) error {
	return s.change(ctx, func(q *db.Queries) (*events.Event, error) {
		purged, err := q.PurgeJob(ctx, db.PurgeJobParams{Namespace: namespace, Name: name})
		if err != nil {
			return nil, fmt.Errorf("purge job %s: %w", name, err)
		}

		if err := affected(int64(len(purged)), jobs.ErrNotFound, jobNamed(namespace, name)); err != nil {
			return nil, err
		}

		if err := q.PurgeJobVersions(ctx, db.PurgeJobVersionsParams{Namespace: namespace, Name: name}); err != nil {
			return nil, fmt.Errorf("purge versions of %s: %w", name, err)
		}

		if err := q.PurgeJobLaunch(ctx, db.PurgeJobLaunchParams{Namespace: namespace, Name: name}); err != nil {
			return nil, fmt.Errorf("purge last launch of %s: %w", name, err)
		}

		return new(events.OfJob(namespace, name, purged[0], events.Purged)), nil
	})
}

// jobNamed is how an error names job name in namespace, so a missing read and
// a write to nothing word it the same.
func jobNamed(namespace, name string) string {
	return fmt.Sprintf("%q in namespace %q", name, namespace)
}

// -------------------------------------------------------------------------
// MAPPING
// -------------------------------------------------------------------------

// jobRow is any row a job read selects, which all carry the same columns.
type jobRow interface {
	db.GetJobRow | db.ListJobsRow | db.ListPeriodicJobsRow | db.ListServiceJobsRow
}

// jobOf maps a job's row. Only a job with crons has a schedule, and only a
// schedule has a last launch. It never fails; the error is mapRows' shape.
func jobOf[R jobRow](r *R) (*jobs.Job, error) {
	row := db.GetJobRow(*r)

	j := &jobs.Job{
		Namespace: row.Namespace,
		Name:      row.Name,
		Version:   row.Version,
		Stopped:   row.Stopped,
		Updated:   row.UpdatedAt,
		Service:   row.Service,
	}

	if len(row.Crons) > 0 {
		j.Periodic = &job.Periodic{
			Crons:           row.Crons,
			TimeZone:        new(row.TimeZone),
			ProhibitOverlap: new(row.ProhibitOverlap),
		}
		j.Launched = ptr.Deref(row.LaunchedAt)
	}

	return j, nil
}
