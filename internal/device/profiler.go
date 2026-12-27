package device

import (
	"context"
	"fmt"
	"runtime"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/governor"
	rt "github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/store"
)

// DeviceProfile records ONLY coarse compatibility attributes.
// Hardware serial numbers, MAC addresses, and user documents are never collected.
type DeviceProfile struct {
	OS                     string `json:"os"`
	Arch                   string `json:"arch"`
	NumCPU                 int    `json:"num_cpu"`
	TotalMemMiB            int    `json:"total_mem_mib"`
	MemoryTier             string `json:"memory_tier"` // "8GB", "16GB", "24GB+"
	FreeDiskGiB            int64  `json:"free_disk_gib"`
	HasDeterministicEngine bool   `json:"has_deterministic_engine"`
	NoHardwareSerial       bool   `json:"no_hardware_serial"`
	CollectedAt            string `json:"collected_at"`
}

// ProfileLocalDevice inspects coarse machine capacity without touching private files or network.
func ProfileLocalDevice(dataDir string) DeviceProfile {
	govStatus := governor.New(governor.DefaultConfig()).Status()
	totalMiB := govStatus.TotalMemMiB
	tier := "8GB"
	switch {
	case totalMiB >= 23000:
		tier = "24GB+"
	case totalMiB >= 14000:
		tier = "16GB"
	}
	return DeviceProfile{
		OS:                     runtime.GOOS,
		Arch:                   runtime.GOARCH,
		NumCPU:                 runtime.NumCPU(),
		TotalMemMiB:            totalMiB,
		MemoryTier:             tier,
		FreeDiskGiB:            freeDiskGiB(dataDir),
		HasDeterministicEngine: true,
		NoHardwareSerial:       true,
		CollectedAt:            time.Now().UTC().Format(time.RFC3339),
	}
}

// RunSyntheticShortBench executes a zero-side-effect synthetic Chinese check
// against adapter (never reads private docs, never uploads, never writes files)
// and caches the result inside device_benchmarks.
func RunSyntheticShortBench(ctx context.Context, st *store.Store, taskKind string, adapter rt.ExecutorAdapter) (store.DeviceBenchmark, error) {
	if taskKind == "" {
		taskKind = "weekly_report"
	}
	cacheKey := fmt.Sprintf("%s|%s|%s|%s/%s", taskKind, adapter.ID(), adapter.Version(), runtime.GOOS, runtime.GOARCH)

	req := core.CapabilityRequest{
		RequestID:     store.NewID("bench"),
		Operation:     taskKind,
		Scope:         "synthetic:bench",
		LocalOnly:     true,
		AllowUpload:   false,
		AllowPaidCall: false,
		Deterministic: adapter.Deterministic(),
	}
	grant := core.ContextGrant{
		ID:             "grant-synthetic-bench",
		TaskID:         "synthetic-bench",
		TaskRevision:   1,
		Role:           "author",
		AllowedScopes:  []string{"synthetic:bench"},
		AllowedActions: []string{"read_synthetic", "draft_local"},
	}

	start := time.Now()
	receipt, err := adapter.Execute(ctx, req, grant)
	elapsed := time.Since(start).Milliseconds()
	passed := err == nil && receipt.Status == "completed" && receipt.CostCents == 0

	rec := store.DeviceBenchmark{
		CacheKey:      cacheKey,
		TaskKind:      taskKind,
		EngineID:      adapter.ID(),
		EngineVersion: adapter.Version(),
		Passed:        passed,
		LatencyMs:     elapsed,
		PeakMemMiB:    adapter.EstimatedMemMiB(),
		RecordedAt:    time.Now().UTC(),
	}
	if st != nil {
		if dbErr := st.UpsertDeviceBenchmark(ctx, rec); dbErr != nil {
			return rec, dbErr
		}
	}
	return rec, err
}
