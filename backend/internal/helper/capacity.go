package helper

import "math"

// SystemBCapacityInput captures measured or host-specified relay load inputs for FR-178 / BR-031 / AC-080.
// Negative, NaN, or infinite values are rejected safely rather than fabricating phantom capacity.
type SystemBCapacityInput struct {
	DemandMbps           float64 `json:"demandMbps"`
	SystemBAcceptedMbps  float64 `json:"systemBAcceptedMbps"`
	SystemARemainingMbps float64 `json:"systemARemainingMbps"`
	HostSystemAEnabled   bool    `json:"hostSystemAEnabled"`
}

// SystemBCapacityReport reports honest movie-relay capacity shortfalls without ever
// silently enabling System A or double-counting System A/B allocations (FR-178, BR-031, AC-080).
type SystemBCapacityReport struct {
	Valid                 bool    `json:"valid"`
	DemandMbps            float64 `json:"demandMbps"`
	CoveredBySystemBMbps  float64 `json:"coveredBySystemBMbps"`
	ShortfallMbps         float64 `json:"shortfallMbps"`
	SystemACoveredMbps    float64 `json:"systemACoveredMbps"`
	RemainingUnmetMbps    float64 `json:"remainingUnmetMbps"`
	Insufficient          bool    `json:"insufficient"`
	SuggestSystemA        bool    `json:"suggestSystemA"`
	OfferSystemAToggle    bool    `json:"offerSystemAToggle"`
	SystemAAutoEnabled    bool    `json:"systemAAutoEnabled"` // invariant: always false
	HonestBufferingNotice bool    `json:"honestBufferingNotice"`
	Summary               string  `json:"summary"`
}

func validNonNegFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

// EvaluateSystemBCapacity computes unmet System B movie-relay demand cleanly.
// System A is NEVER auto-enabled; if the host has already enabled System A, only
// unmet demand up to SystemARemainingMbps is allocated (zero double counting).
func EvaluateSystemBCapacity(in SystemBCapacityInput) SystemBCapacityReport {
	rep := SystemBCapacityReport{
		SystemAAutoEnabled: false,
	}
	if !validNonNegFinite(in.DemandMbps) || !validNonNegFinite(in.SystemBAcceptedMbps) || !validNonNegFinite(in.SystemARemainingMbps) {
		rep.Summary = "invalid-capacity-input"
		return rep
	}
	rep.Valid = true
	rep.DemandMbps = in.DemandMbps
	coveredB := math.Min(in.DemandMbps, in.SystemBAcceptedMbps)
	shortfall := in.DemandMbps - coveredB
	if shortfall < 0 {
		shortfall = 0
	}
	rep.CoveredBySystemBMbps = coveredB
	rep.ShortfallMbps = shortfall
	rep.Insufficient = shortfall > 0

	if !rep.Insufficient {
		rep.Summary = "system-b-capacity-sufficient"
		return rep
	}
	if !in.HostSystemAEnabled {
		rep.SuggestSystemA = true
		rep.OfferSystemAToggle = true
		rep.RemainingUnmetMbps = shortfall
		rep.HonestBufferingNotice = true
		rep.Summary = "system-b-shortfall-suggest-host-system-a"
		return rep
	}
	coveredA := math.Min(shortfall, in.SystemARemainingMbps)
	unmet := shortfall - coveredA
	if unmet < 0 {
		unmet = 0
	}
	rep.SystemACoveredMbps = coveredA
	rep.RemainingUnmetMbps = unmet
	rep.HonestBufferingNotice = unmet > 0
	if unmet > 0 {
		rep.Summary = "partial-system-a-cover-buffering-possible"
	} else {
		rep.Summary = "unmet-load-covered-by-system-a-no-double-count"
	}
	return rep
}
