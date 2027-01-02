//go:build !windows

package helper

import (
	"context"
	"errors"
)

type WorkerTelemetry struct {
	PID             int     `json:"pid"`
	InJobObject     bool    `json:"inJobObject"`
	MemAllocBytes   uint64  `json:"memAllocBytes"`
	MemSysBytes     uint64  `json:"memSysBytes"`
	SegmentsCached  int     `json:"segmentsCached"`
	CachedBytes     int64   `json:"cachedBytes"`
	BytesFetched    int64   `json:"bytesFetched"`
	BytesRelayed    int64   `json:"bytesRelayed"`
	SegmentsRelayed int64   `json:"segmentsRelayed"`
	LastLatencyMs   float64 `json:"lastLatencyMs"`
	UploadCapMbps   int     `json:"uploadCapMbps"`
	DiskWrites      int     `json:"diskWrites"`
	UptimeSec       float64 `json:"uptimeSec"`
}

type ManagedWorker struct{}

func SpawnManagedWorker(_ context.Context, _ string, _ ResourceCaps, _ int) (*ManagedWorker, error) {
	return nil, errors.New("managed helper worker process is only supported on Windows in this build")
}
