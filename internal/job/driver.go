// -------------------------------------------------------------------------------
// Driver Vocabulary - the execution contracts a task can request
//
// Author: Alex Freidah
//
// A task declares a driver, which names the execution contract it needs rather
// than the cloud expected to satisfy it. The vocabulary is closed, so a job file
// naming a driver Vagabond does not implement fails while it is being read,
// with an error listing what is valid. The alternative is that the name reaches
// admission and is turned away by every provider at once, which reads like a
// capacity problem and is actually a typo.
// -------------------------------------------------------------------------------

package job

import "slices"

// -------------------------------------------------------------------------
// DRIVER NAMES
// -------------------------------------------------------------------------

// DriverName is the execution contract a task requests. It is a distinct type
// so a driver cannot be passed where an adjacent provider name is expected.
type DriverName string

// The drivers Vagabond implements. A provider advertises which of these it
// satisfies and cannot introduce its own.
//
// DriverContainer runs an image to completion and takes its exit status as the
// result. DriverFunction invokes a handler satisfying the platform's runtime
// contract, even when it is packaged as a container image. DriverWorker invokes
// a predeployed constrained executor, such as an edge or Wasm runtime.
const (
	DriverContainer DriverName = "container"
	DriverFunction  DriverName = "function"
	DriverWorker    DriverName = "worker"
)

// driverNames is the vocabulary validation checks and error messages print, in
// the order users see.
var driverNames = []DriverName{DriverContainer, DriverFunction, DriverWorker}

// Drivers returns the valid driver names in declaration order, as a copy.
func Drivers() []DriverName {
	return slices.Clone(driverNames)
}

// String returns the driver name as it is written in a job file.
func (d DriverName) String() string {
	return string(d)
}

// -------------------------------------------------------------------------
// VALIDATION
// -------------------------------------------------------------------------

// Valid reports whether d is a driver Vagabond implements. Comparison is exact,
// so one spelling of each driver reaches job files and persisted rows.
func (d DriverName) Valid() bool {
	return slices.Contains(driverNames, d)
}
