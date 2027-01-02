package helper

import (
	"math"
	"testing"
)

func TestAdaptiveAllocatorDistributesAndFailsOver(t *testing.T) {
	mk := func(id string, mbps float64, lat float64) HelperCapacityState {
		return HelperCapacityState{
			ID:                  id,
			Healthy:             true,
			Consented:           true,
			Eligible:            true,
			SafeTotalCPU:        80,
			SafeTotalRAM:        4 * 1024 * 1024 * 1024,
			SafeTotalUploadMbps: mbps,
			LatencyMs:           lat,
		}
	}

	// AC-077: 4 equal helpers share segments proportionally (never exhaust first helper first).
	helpers := []HelperCapacityState{mk("h1", 50, 10), mk("h2", 50, 10), mk("h3", 50, 10), mk("h4", 50, 10)}
	counts := make(map[string]int)
	for i := 0; i < 8; i++ {
		res := AllocateSegment(SegmentAllocRequest{
			HostSystemAEnabled: true, MovieID: "m1", ActiveGeneration: 1, AssetGeneration: 1,
			AssetName: "seg-00001.m4s", DemandMbps: 5, CacheCovered: true,
		}, helpers)
		if res.Source != SourceHelperPeer {
			t.Fatalf("expected helper-peer allocation, got %+v", res)
		}
		counts[res.HelperID]++
		for j := range helpers {
			if helpers[j].ID == res.HelperID {
				helpers[j].AssignedSegments++
				helpers[j].SystemAActiveMbps += 5
			}
		}
	}
	for _, id := range []string{"h1", "h2", "h3", "h4"} {
		if counts[id] != 2 {
			t.Fatalf("expected balanced 2/2/2/2 distribution across 4 equal helpers, got %+v", counts)
		}
	}

	// FR-168 / AC-079: Excluding failed helper reroutes; excluding all falls back cleanly to direct-host.
	reroute := AllocateSegment(SegmentAllocRequest{
		HostSystemAEnabled: true, MovieID: "m1", ActiveGeneration: 1, AssetGeneration: 1,
		AssetName: "seg-00002.m4s", DemandMbps: 5, CacheCovered: true,
		ExcludeHelperIDs: map[string]bool{"h1": true},
	}, helpers)
	if reroute.Source != SourceHelperPeer || reroute.HelperID == "h1" || !reroute.Failover {
		t.Fatalf("expected reroute away from failed h1, got %+v", reroute)
	}
	fallback := AllocateSegment(SegmentAllocRequest{
		HostSystemAEnabled: true, MovieID: "m1", ActiveGeneration: 1, AssetGeneration: 1,
		AssetName: "seg-00002.m4s", DemandMbps: 5, CacheCovered: true,
		ExcludeHelperIDs: map[string]bool{"h1": true, "h2": true, "h3": true, "h4": true},
	}, helpers)
	if fallback.Source != SourceDirectHost || !fallback.Failover {
		t.Fatalf("expected direct-host failover when all helpers lost, got %+v", fallback)
	}

	// Host System A OFF -> always direct-host.
	off := AllocateSegment(SegmentAllocRequest{
		HostSystemAEnabled: false, MovieID: "m1", ActiveGeneration: 1, AssetGeneration: 1,
		AssetName: "seg-00002.m4s", DemandMbps: 5, CacheCovered: true,
	}, helpers)
	if off.Source != SourceDirectHost {
		t.Fatalf("host OFF must select direct-host, got %+v", off)
	}

	// Stale generation -> direct-host failover.
	stale := AllocateSegment(SegmentAllocRequest{
		HostSystemAEnabled: true, MovieID: "m1", ActiveGeneration: 2, AssetGeneration: 1,
		AssetName: "seg-00002.m4s", DemandMbps: 5, CacheCovered: true,
	}, helpers)
	if stale.Source != SourceDirectHost || stale.Reason != "generation-superseded" {
		t.Fatalf("stale generation must fail over to host, got %+v", stale)
	}
}

func TestCombinedSystemAAndBAccountingFR175(t *testing.T) {
	st := HelperCapacityState{
		ID: "h1", Healthy: true, Consented: true, Eligible: true,
		SystemAAllocatedCPU: 15, SystemBReservedCPU: 40,
		SystemAAllocatedRAM: 512 * 1024 * 1024, SystemBReservedRAM: 2 * 1024 * 1024 * 1024,
		SystemAActiveMbps: 30, SystemBReservedMbps: 40,
		SafeTotalCPU: 70, SafeTotalRAM: 3 * 1024 * 1024 * 1024, SafeTotalUploadMbps: 80,
	}
	// Adding 5% CPU, 256 MiB RAM, 10 Mbps to System A fits both A caps (20/1GB/50) and combined (60/2.75GB/80).
	ok := CheckCombinedCapacity(st, 5, 256*1024*1024, 10, true)
	if !ok.Allowed || ok.CombinedMbps != 80 || ok.RemainingMbps != 0 {
		t.Fatalf("expected combined fit, got %+v", ok)
	}
	// Exceeding System A cap (15+6 > 20) rejected even though total device CPU (61 <= 70) has room.
	aCap := CheckCombinedCapacity(st, 6, 0, 0, true)
	if aCap.Allowed || aCap.Reason != "system-a-cap-exceeded" {
		t.Fatalf("expected System A cap rejection, got %+v", aCap)
	}
	// Exceeding combined device upload (70+15 > 80) rejected for System B too (no oversubscription!).
	combCap := CheckCombinedCapacity(st, 0, 0, 15, false)
	if combCap.Allowed || combCap.Reason != "combined-device-capacity-exceeded" {
		t.Fatalf("expected combined oversubscription rejection, got %+v", combCap)
	}
	// NaN fails closed.
	bad := CheckCombinedCapacity(st, math.NaN(), 0, 0, false)
	if bad.Allowed || !bad.OverloadWarning {
		t.Fatalf("expected NaN rejected safely, got %+v", bad)
	}
}
