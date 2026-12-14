// -------------------------------------------------------------------------------
// Meters and Periods
//
// Author: Alex Freidah
//
// What an execution consumes, and when the allowance it consumed resets. The
// set of meters is closed because `job plan` prices a job without dispatching
// it, so a charge has to be arithmetic over what the task declared.
// -------------------------------------------------------------------------------

package quota

import (
	"math"
	"strconv"
	"time"
)

// -------------------------------------------------------------------------
// METERS
// -------------------------------------------------------------------------

// Meter is what a pool counts. It fixes the arithmetic too: a pool metering
// gb_seconds is charged memory times duration and cannot be charged otherwise.
type Meter string

// The meters a pool can count.
const (
	MeterExecutions Meter = "executions"  // one per execution
	MeterRequests   Meter = "requests"    // one per request sent to a service
	MeterGBSeconds  Meter = "gb_seconds"  // declared memory times declared duration
	MeterCPUSeconds Meter = "cpu_seconds" // declared CPU times declared duration
	MeterSeconds    Meter = "seconds"     // declared duration alone
)

// Counters are int64 in a meter's base unit, not float64 in its natural one: a
// gibibyte-second is fractional, and fractions accumulated over a month drift.
const (
	mebibytesPerGibibyte = 1024
	millicoresPerVCPU    = 1000
	millisPerSecond      = 1000
)

// Meters returns every meter, for diagnostics that list what an operator could
// have written instead.
func Meters() []Meter {
	return []Meter{MeterExecutions, MeterRequests, MeterGBSeconds, MeterCPUSeconds, MeterSeconds}
}

// Valid reports whether the meter is one this package can charge.
func (m Meter) Valid() bool {
	switch m {
	case MeterExecutions, MeterRequests, MeterGBSeconds, MeterCPUSeconds, MeterSeconds:
		return true
	default:
		return false
	}
}

// Unit names the unit an operator writes a limit in, for diagnostics and usage
// reporting.
func (m Meter) Unit() string {
	switch m {
	case MeterExecutions:
		return "executions"
	case MeterRequests:
		return "requests"
	case MeterGBSeconds:
		return "GB-seconds"
	case MeterCPUSeconds:
		return "vCPU-seconds"
	case MeterSeconds:
		return "seconds"
	default:
		return string(m)
	}
}

// Natural converts base units back to the unit an operator wrote, for display.
// Fractional, because half a GB-second is worth reading as such.
func (m Meter) Natural(base int64) float64 {
	scale := m.scale()
	if scale <= 0 {
		return 0
	}

	return float64(base) / float64(scale)
}

// Amount renders base units as Natural does, written out in full for a
// message: 1000000, never 1e+06.
func (m Meter) Amount(base int64) string {
	return strconv.FormatFloat(m.Natural(base), 'f', -1, 64)
}

// scale converts a limit from the unit an operator writes to the base unit
// counters accumulate in. Zero for an unknown meter, which NewLimits rejects.
func (m Meter) scale() int64 {
	switch m {
	case MeterExecutions, MeterRequests:
		return 1
	case MeterGBSeconds:
		return mebibytesPerGibibyte * millisPerSecond // MiB-milliseconds
	case MeterCPUSeconds:
		return millicoresPerVCPU * millisPerSecond // millicore-milliseconds
	case MeterSeconds:
		return millisPerSecond // milliseconds
	default:
		return 0
	}
}

// -------------------------------------------------------------------------
// PERIODS
// -------------------------------------------------------------------------

// Period is when a pool's allowance resets. Both are UTC, matching the
// providers: Cloudflare's daily budget rolls at UTC midnight wherever the
// operator is.
type Period string

// The periods a pool's allowance can reset on.
const (
	PeriodDaily   Period = "daily"
	PeriodMonthly Period = "monthly"
)

// Calendar key layouts, one per period.
const (
	dailyKeyLayout   = "2006-01-02"
	monthlyKeyLayout = "2006-01"
)

// Periods returns every period, for diagnostics that list what an operator
// could have written instead.
func Periods() []Period {
	return []Period{PeriodDaily, PeriodMonthly}
}

// Valid reports whether the period is one this package can key.
func (p Period) Valid() bool {
	switch p {
	case PeriodDaily, PeriodMonthly:
		return true
	default:
		return false
	}
}

// Key returns the calendar key counters for this period are stored under.
// Keying by calendar is what makes rollover free: a new period is a key nothing
// has written to yet.
func (p Period) Key(t time.Time) string {
	switch p {
	case PeriodDaily:
		return t.UTC().Format(dailyKeyLayout)
	case PeriodMonthly:
		return t.UTC().Format(monthlyKeyLayout)
	default:
		return ""
	}
}

// -------------------------------------------------------------------------
// CHARGING
// -------------------------------------------------------------------------

// Usage is what charging reads: one execution, sized as its task declared, or
// with Service set, a stretch of a service's instance time and the requests
// sent to it, those that failed included. An executions pool never counts a
// service, and a run has no requests, so a requests pool never refuses one.
type Usage struct {
	CPU      int // millicores, matching job.Resources
	Memory   int // MiB, matching job.Resources
	Duration time.Duration
	Requests int64
	Service  bool
}

// charge reports what e costs this meter, in base units. An execution with no
// declared duration still costs one on MeterExecutions.
func (m Meter) charge(e Usage) int64 {
	switch m {
	case MeterExecutions:
		if e.Service {
			return 0
		}

		return 1
	case MeterRequests:
		return max(e.Requests, 0)
	case MeterGBSeconds:
		return int64(max(e.Memory, 0)) * e.millis()
	case MeterCPUSeconds:
		return int64(max(e.CPU, 0)) * e.millis()
	case MeterSeconds:
		return e.millis()
	default:
		return 0
	}
}

// millis is the declared duration in whole milliseconds, rounded up. Up,
// because over-counting wastes free capacity and under-counting spends money.
func (e Usage) millis() int64 {
	if e.Duration <= 0 {
		return 0
	}

	return int64(math.Ceil(float64(e.Duration) / float64(time.Millisecond)))
}
