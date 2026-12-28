package commands

import "testing"

func TestBuildHealthView_problemsFirstAndCounts(t *testing.T) {
	v := buildHealthView(healthData{
		PID: 1, Uptime: "1h", DiskFreeStatus: "ok", DiskFreeBytes: "10 GB", DiskKnown: true, DiskUsedPct: 40,
		ScanFailures24h: 2,
		Repos: []healthRepo{
			{Name: "a", RelayKnown: true, RelayOK: true, QueueDepth: 1},
			{Name: "b", RelayKnown: true, RelayError: "exit 128", DeadletterCount: 3},
			{Name: "c"},
		},
	})
	if v.RelayOK != 1 || v.RelayAll != 2 || v.QueueSum != 1 || v.DeadSum != 3 {
		t.Errorf("counts: relay %d/%d queue %d dead %d", v.RelayOK, v.RelayAll, v.QueueSum, v.DeadSum)
	}
	if v.Checks[0].Status != "fail" || v.Checks[0].Name != "Relay: b" {
		t.Errorf("first check = %+v, want the failing relay", v.Checks[0])
	}
	last := v.Checks[len(v.Checks)-1]
	if last.Status != "ok" {
		t.Errorf("ok checks must come last, got %+v", last)
	}
	// failing relay, scan failures, deadletters
	if len(v.Attention) != 3 {
		t.Errorf("attention = %q, want 3 items", v.Attention)
	}
}

func TestBuildHealthView_allGood(t *testing.T) {
	v := buildHealthView(healthData{PID: 1, Uptime: "1h", DiskFreeStatus: "ok", DiskKnown: true, DiskUsedPct: 10, MemPressureStatus: "-", MemPressureDetail: "unavailable"})
	if len(v.Attention) != 0 {
		t.Errorf("no problems, got attention %q", v.Attention)
	}
	for _, c := range v.Resources {
		if c.Name == "Memory pressure" && c.Status != "off" {
			t.Errorf("unknown memory pressure must read as no data, got %q", c.Status)
		}
	}
}
