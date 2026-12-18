// Package submission passes a submitted job through the job plugins an
// operator configured, programs outside Vagabond that may change the job or
// refuse it, before the server registers, dispatches, runs or plans it.
//
// A plugin is a gRPC server. It describes the hooks it takes, mutate and
// validate, and the operations it wants; the server asks again on every new
// connection. Mutate answers with a JSON patch against the job's JSON form;
// validate with what it refuses the job for. A changed job is loaded back as
// a job file, so a plugin can never make the server accept a job that a job
// file saying the same would be refused for.
//
// Only a submission calls plugins. A registered version keeps the patches its
// plugins made and each launch applies them again, so launching, deploying
// and routing never wait on a plugin.
package submission
