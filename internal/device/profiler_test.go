package device

import (
	"context"
	"testing"

	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestProfileAndSyntheticShortBench(t *testing.T) {
	prof := ProfileLocalDevice(t.TempDir())
	if !prof.NoHardwareSerial || !prof.HasDeterministicEngine || prof.NumCPU <= 0 {
		t.Fatalf("unexpected device profile: %+v", prof)
	}

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	bench, err := RunSyntheticShortBench(context.Background(), st, "weekly_report", runtime.NewLocalDeterministicAdapter("local-deterministic"))
	if err != nil || !bench.Passed {
		t.Fatalf("expected synthetic bench pass, got %+v err=%v", bench, err)
	}
	got, err := st.GetDeviceBenchmark(context.Background(), bench.CacheKey)
	if err != nil || got == nil || !got.Passed {
		t.Fatalf("expected benchmark cached in sqlite, got %+v err=%v", got, err)
	}
}
