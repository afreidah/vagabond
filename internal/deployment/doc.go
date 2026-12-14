// Package deployment holds the record of one version of a service job deployed
// to one provider, and the states it moves through.
//
// The record is written before the platform is asked to deploy, keyed by an ID
// the platform uses as the deployment's name, so a server that crashes between
// the two leaves a row the next pass finishes from rather than an endpoint
// nothing knows about. Every change is a compare-and-set on the state it was
// read in, so several servers can work the same records without a lease.
package deployment
