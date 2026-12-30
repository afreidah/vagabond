// Package cache is a node's side of tasks' caches: restoring one into a
// workload's directories before it starts, saving them after it exits zero,
// and keeping each archive as a local copy for the next workload on the node.
//
// The server signs a URL for exactly the archive a workload restores and the
// one it saves, so the node never holds the bucket's key. A cache only ever
// makes a run faster, so a restore or save that fails is logged and the
// workload runs, or its result stands, as if it had none.
package cache
