// -------------------------------------------------------------------------------
// Cache - directories a task keeps from one successful run to the next
//
// Author: Alex Freidah
//
// A task names the directories it wants kept, such as a module or build cache,
// and the key they are kept under. A run whose key was saved before starts
// from that copy; one whose key was not starts from the newest copy under a
// restore key, or empty, and saves its own after exiting zero. Only a provider
// with the caches capability restores and saves; elsewhere the task runs
// without it, since a cache changes how fast a run is, never what it does.
// -------------------------------------------------------------------------------

package job

// Cache is the directories a task keeps and the key they are kept under.
// RestoreKeys are key prefixes, tried in order when nothing is under Key yet.
type Cache struct {
	Key         string   `hcl:"key" json:"key"`
	RestoreKeys []string `hcl:"restore_keys,optional" json:"restore_keys,omitempty"`
	Paths       []string `hcl:"paths" json:"paths"`
}

// CacheTransfer is how one submission restores and saves its cache: the
// paths, the key it saves under, the key it restores from, empty for none,
// and the presigned URLs that read and write them. SaveURL is empty when Key
// is saved already, since a saved key never changes.
type CacheTransfer struct {
	Paths      []string
	Key        string
	Restored   string
	RestoreURL string
	SaveURL    string
}
