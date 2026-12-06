// -------------------------------------------------------------------------------
// Quota Fixtures
//
// Author: Alex Freidah
//
// Compiled budgets shaped after the free tiers behind the three fake
// providers, so the ledger can be exercised with no cloud account. Fixtures,
// not defaults: nothing ships an allowance. They live outside a test file
// because downstream packages reuse them.
// -------------------------------------------------------------------------------

package quota

// FixtureContainer is a container provider's budgets, shaped after IBM Code
// Engine: 100,000 inbound requests, 100,000 vCPU-seconds and 200,000 GB-seconds
// a month. The vCPU budget runs out first at ordinary CPU-to-memory ratios.
func FixtureContainer() Limits {
	return MustLimits(
		PoolSpec{Name: "requests", Meter: MeterExecutions, Limit: 100_000, Period: PeriodMonthly},
		PoolSpec{Name: "cpu", Meter: MeterCPUSeconds, Limit: 100_000, Period: PeriodMonthly},
		PoolSpec{Name: "compute", Meter: MeterGBSeconds, Limit: 200_000, Period: PeriodMonthly},
	)
}

// FixtureFunction is a function provider's budgets, shaped after AWS Lambda:
// a million requests and 400,000 GB-seconds a month, exhausting independently.
func FixtureFunction() Limits {
	return MustLimits(
		PoolSpec{Name: "requests", Meter: MeterExecutions, Limit: 1_000_000, Period: PeriodMonthly},
		PoolSpec{Name: "compute", Meter: MeterGBSeconds, Limit: 400_000, Period: PeriodMonthly},
	)
}

// FixtureWorker is an edge provider's budgets, shaped after Cloudflare
// Workers, whose allowance resets daily rather than monthly.
func FixtureWorker() Limits {
	return MustLimits(PoolSpec{Name: "requests", Meter: MeterExecutions, Limit: 100_000, Period: PeriodDaily})
}

// MustLimits compiles specs a fixture or test wrote itself, panicking on one
// it got wrong.
func MustLimits(specs ...PoolSpec) Limits {
	limits, err := NewLimits(specs)
	if err != nil {
		panic(err)
	}

	return limits
}
