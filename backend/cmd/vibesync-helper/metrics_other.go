//go:build !windows

package main

import "time"

type osMetricsSampler struct{}

func newOSMetricsSampler() *osMetricsSampler { return &osMetricsSampler{} }

// Non-Windows builds honestly omit OS process CPU% and WorkingSet rather than estimating.
func (*osMetricsSampler) sample(_ time.Time) (*float64, uint64) {
	return nil, 0
}
