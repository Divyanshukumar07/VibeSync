//go:build !windows

package helper

import (
	"context"
	"errors"
)

type WorkerTelemetry struct {
	PID                  int      `json:"pid"`
	InJobObject          bool     `json:"inJobObject"`
	CPUPercentMeasured   *float64 `json:"cpuPercentMeasured,omitempty"`
	WorkingSetBytes      uint64   `json:"workingSetBytes,omitempty"`
	MemAllocBytes        uint64   `json:"memAllocBytes"`
	MemSysBytes          uint64   `json:"memSysBytes"`
	SegmentsCached       int      `json:"segmentsCached"`
	CachedBytes          int64    `json:"cachedBytes"`
	BytesFetched         int64    `json:"bytesFetched"`
	BytesRelayed         int64    `json:"bytesRelayed"`
	SegmentsRelayed      int64    `json:"segmentsRelayed"`
	ChatMessagesRelayed  int64    `json:"chatMessagesRelayed,omitempty"`
	ChatBytesRelayed     int64    `json:"chatBytesRelayed,omitempty"`
	MeasuredUploadMbps   float64  `json:"measuredUploadMbps"`
	LastSegmentLatencyMs float64  `json:"lastSegmentLatencyMs,omitempty"`
	LastChatLatencyMs    float64  `json:"lastChatLatencyMs,omitempty"`
	LastLatencyMs        float64  `json:"lastLatencyMs"`
	UploadCapMbps        int      `json:"uploadCapMbps"`
	DiskWrites           int      `json:"diskWrites"`
	UptimeSec            float64  `json:"uptimeSec"`
	MeasuredAtUnixMs     int64    `json:"measuredAtUnixMs,omitempty"`
}

var errWorkerUnsupported = errors.New("managed helper worker process is only supported on Windows in this build")

type ManagedWorker struct{}

func SpawnManagedWorker(_ context.Context, _ string, _ ResourceCaps, _ int) (*ManagedWorker, error) {
	return nil, errWorkerUnsupported
}

func SpawnManagedWorkerWithMode(_ context.Context, _ string, _ ResourceCaps, _ int, _ bool) (*ManagedWorker, error) {
	return nil, errWorkerUnsupported
}

func (*ManagedWorker) PID() int                           { return 0 }
func (*ManagedWorker) InJobObject() bool                  { return false }
func (*ManagedWorker) Addr() string                       { return "" }
func (*ManagedWorker) EnforcementReport() EnforcementReport { return EnforcementReport{} }
func (*ManagedWorker) FetchAndCache(_ context.Context, _, _, _ string, _ uint64, _, _ string) (int, string, float64, error) {
	return 0, "", 0, errWorkerUnsupported
}
func (*ManagedWorker) RelayRead(_ context.Context, _ string, _ uint64, _ string) ([]byte, string, error) {
	return nil, "", errWorkerUnsupported
}
func (*ManagedWorker) RelayChat(_ context.Context, _ ChatRelayEnvelope) (ChatRelayReceipt, error) {
	return ChatRelayReceipt{}, errWorkerUnsupported
}
func (*ManagedWorker) Stats(_ context.Context) (WorkerTelemetry, error) {
	return WorkerTelemetry{}, errWorkerUnsupported
}
func (*ManagedWorker) Close() error { return nil }
