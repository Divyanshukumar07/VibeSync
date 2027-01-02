package helper

import (
	"math"
	"sort"
)

// HelperCapacityState captures live combined System A + System B load for adaptive
// movie allocation (FR-167, FR-168) and oversubscription prevention (FR-175).
type HelperCapacityState struct {
	ID                   string  `json:"id"`
	Healthy              bool    `json:"healthy"`
	Consented            bool    `json:"consented"`
	Eligible             bool    `json:"eligible"`
	SystemAActiveMbps    float64 `json:"systemAActiveMbps"`
	SystemBReservedMbps  float64 `json:"systemBReservedMbps"`
	SystemAAllocatedCPU  float64 `json:"systemAAllocatedCpu"`
	SystemBReservedCPU   float64 `json:"systemBReservedCpu"`
	SystemAAllocatedRAM  int64   `json:"systemAAllocatedRam"`
	SystemBReservedRAM   int64   `json:"systemBReservedRam"`
	SafeTotalCPU         float64 `json:"safeTotalCpu"`
	SafeTotalRAM         int64   `json:"safeTotalRam"`
	SafeTotalUploadMbps  float64 `json:"safeTotalUploadMbps"`
	LatencyMs            float64 `json:"latencyMs"`
	AssignedSegments     int     `json:"assignedSegments"`
}

// CombinedCapacityDecision reports whether adding System A or B work fits safely
// without double reservation or oversubscription (FR-175, BR-032, AC-078).
type CombinedCapacityDecision struct {
	Allowed         bool    `json:"allowed"`
	CombinedCPU     float64 `json:"combinedCpu"`
	CombinedRAM     int64   `json:"combinedRam"`
	CombinedMbps    float64 `json:"combinedMbps"`
	RemainingCPU    float64 `json:"remainingCpu"`
	RemainingRAM    int64   `json:"remainingRam"`
	RemainingMbps   float64 `json:"remainingMbps"`
	OverloadWarning bool    `json:"overloadWarning,omitempty"`
	Reason          string  `json:"reason"`
}

// CheckCombinedCapacity verifies System A + System B combined load stays within
// safe per-device limits and never borrows System B reservations silently.
func CheckCombinedCapacity(st HelperCapacityState, addCPU float64, addRAM int64, addMbps float64, isSystemA bool) CombinedCapacityDecision {
	if !validNonNegFinite(addCPU) || !validNonNegFinite(addMbps) || addRAM < 0 ||
		!validNonNegFinite(st.SafeTotalCPU) || !validNonNegFinite(st.SafeTotalUploadMbps) || st.SafeTotalRAM <= 0 {
		return CombinedCapacityDecision{OverloadWarning: true, Reason: "invalid-capacity-values"}
	}
	combCPU := st.SystemAAllocatedCPU + st.SystemBReservedCPU + addCPU
	combRAM := st.SystemAAllocatedRAM + st.SystemBReservedRAM + addRAM
	combMbps := st.SystemAActiveMbps + st.SystemBReservedMbps + addMbps

	if isSystemA {
		if st.SystemAAllocatedCPU+addCPU > float64(SystemAMaxCPUPercent) ||
			st.SystemAAllocatedRAM+addRAM > SystemAMaxRAMBytes ||
			st.SystemAActiveMbps+addMbps > float64(SystemAMaxUploadMbps) {
			return CombinedCapacityDecision{
				CombinedCPU:     combCPU,
				CombinedRAM:     combRAM,
				CombinedMbps:    combMbps,
				OverloadWarning: true,
				Reason:          "system-a-cap-exceeded",
			}
		}
	}
	remCPU := st.SafeTotalCPU - combCPU
	remRAM := st.SafeTotalRAM - combRAM
	remMbps := st.SafeTotalUploadMbps - combMbps
	if remCPU < 0 || remRAM < 0 || remMbps < 0 {
		return CombinedCapacityDecision{
			CombinedCPU:     combCPU,
			CombinedRAM:     combRAM,
			CombinedMbps:    combMbps,
			RemainingCPU:    math.Max(0, remCPU),
			RemainingRAM:    max(0, remRAM),
			RemainingMbps:   math.Max(0, remMbps),
			OverloadWarning: true,
			Reason:          "combined-device-capacity-exceeded",
		}
	}
	return CombinedCapacityDecision{
		Allowed:       true,
		CombinedCPU:   combCPU,
		CombinedRAM:   combRAM,
		CombinedMbps:  combMbps,
		RemainingCPU:  remCPU,
		RemainingRAM:  remRAM,
		RemainingMbps: remMbps,
		Reason:        "within-combined-capacity",
	}
}

// SegmentAllocRequest describes one adaptive Stage 6 movie segment placement query (FR-167, FR-168).
type SegmentAllocRequest struct {
	HostSystemAEnabled bool
	MovieID            string
	ActiveGeneration   uint64
	AssetGeneration    uint64
	AssetName          string
	DemandMbps         float64
	CacheCovered       bool
	ExcludeHelperIDs   map[string]bool
}

// AllocateSegment picks the best eligible helper proportionally to remaining
// combined headroom and current segment load (avoiding first-helper-until-full, AC-077),
// and deterministically fails over to direct-host when no healthy helper can serve (FR-168, AC-079).
func AllocateSegment(req SegmentAllocRequest, helpers []HelperCapacityState) SourceResolution {
	res := SourceResolution{
		Source:     SourceDirectHost,
		MovieID:    req.MovieID,
		Generation: req.ActiveGeneration,
		AssetName:  req.AssetName,
	}
	if !req.HostSystemAEnabled {
		res.Reason = "host-system-a-off"
		return res
	}
	if req.AssetGeneration == 0 || req.AssetGeneration != req.ActiveGeneration {
		res.Failover = true
		res.Reason = "generation-superseded"
		return res
	}
	if !req.CacheCovered {
		res.Failover = true
		res.Reason = "segment-not-cached"
		return res
	}
	if req.DemandMbps <= 0 || math.IsNaN(req.DemandMbps) || math.IsInf(req.DemandMbps, 0) {
		req.DemandMbps = 5.0
	}

	type candidate struct {
		id    string
		score float64
	}
	var cands []candidate
	for _, h := range helpers {
		if req.ExcludeHelperIDs != nil && req.ExcludeHelperIDs[h.ID] {
			continue
		}
		if !h.Healthy || !h.Consented || !h.Eligible {
			continue
		}
		dec := CheckCombinedCapacity(h, 0, 0, req.DemandMbps, true)
		if !dec.Allowed {
			continue
		}
		latPenalty := 1.0
		if h.LatencyMs > 0 && !math.IsNaN(h.LatencyMs) && !math.IsInf(h.LatencyMs, 0) {
			latPenalty += h.LatencyMs / 100.0
		}
		// Prefer helpers with more remaining upload headroom and fewer active assignments.
		score := dec.RemainingMbps / (latPenalty * float64(1+max(0, h.AssignedSegments)))
		cands = append(cands, candidate{id: h.ID, score: score})
	}
	if len(cands) == 0 {
		res.Failover = len(helpers) > 0
		res.Reason = "no-healthy-helper-fallback-host"
		return res
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].id < cands[j].id
	})
	res.Source = SourceHelperPeer
	res.HelperID = cands[0].id
	res.Failover = len(req.ExcludeHelperIDs) > 0
	res.Reason = "adaptive-helper-selected"
	return res
}
