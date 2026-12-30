// Package cache keeps tasks' caches in an S3-compatible bucket and signs the
// URLs that restore and save them.
//
// The server decides at submission which copy a run restores and whether it
// saves its own, and hands over presigned URLs for exactly those. Whatever
// runs the task, an agent or a helper inside a cloud container, never holds
// the bucket's key, and one namespace's runs never read another's caches.
package cache
