package docker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
)

// The metrics report needs one sample: the request must not stream, and it must ask for a single
// result, or the daemon holds the connection open.
func TestContainerStatsAsksForOneSample(t *testing.T) {
	var gotPath string
	var gotQuery url.Values
	client := fakeDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		gotPath = r.URL.Path
		gotQuery = r.URL.Query()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"cpu_stats":    map[string]any{"cpu_usage": map[string]any{"total_usage": 7}},
			"memory_stats": map[string]any{"usage": 300, "limit": 1000, "stats": map[string]any{"total_inactive_file": 100, "inactive_file": 20}},
			"networks":     map[string]any{"eth0": map[string]any{"rx_bytes": 11, "tx_bytes": 12}},
		})
	})

	stats, err := client.ContainerStats(context.Background(), "abc123")
	if err != nil {
		t.Fatalf("ContainerStats: %v", err)
	}
	if want := "/" + apiVersion + "/containers/abc123/stats"; gotPath != want {
		t.Fatalf("path = %q, want %q", gotPath, want)
	}
	// Compare the parsed parameters, so the order they appear in the query string does not matter.
	if got := gotQuery.Get("stream"); got != "false" {
		t.Fatalf("stream = %q, want false", got)
	}
	if got := gotQuery.Get("one-shot"); got != "true" {
		t.Fatalf("one-shot = %q, want true", got)
	}
	// One nested counter of each kind survives decoding.
	if got := stats.CPU.Usage.Total; got != 7 {
		t.Fatalf("cpu total = %d, want 7", got)
	}
	if network := stats.Networks["eth0"]; network.Received != 11 || network.Sent != 12 {
		t.Fatalf("network = %+v, want rx 11 and tx 12", network)
	}
	if got := stats.MemoryInUse(); got != 200 {
		t.Fatalf("MemoryInUse = %d, want 200", got)
	}
}

// The container id is escaped into the path, as it is everywhere else in the client.
func TestContainerStatsEscapesTheID(t *testing.T) {
	var gotPath string
	client := fakeDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		_ = json.NewEncoder(w).Encode(map[string]any{})
	})

	if _, err := client.ContainerStats(context.Background(), "a/b"); err != nil {
		t.Fatalf("ContainerStats: %v", err)
	}
	if want := "/" + apiVersion + "/containers/a%2Fb/stats"; gotPath != want {
		t.Fatalf("path = %q, want %q", gotPath, want)
	}
}

// MemoryInUse leaves out the reclaimable page cache: cgroup v1 reports it as total_inactive_file,
// cgroup v2 as inactive_file, and a counter that is not below the usage is ignored, as Docker does.
func TestMemoryInUseUsesTheSmallerCacheCounter(t *testing.T) {
	tests := []struct {
		name  string
		usage uint64
		stats map[string]uint64
		want  uint64
	}{
		{
			name:  "both counters, the v1 one first",
			usage: 300,
			stats: map[string]uint64{"total_inactive_file": 100, "inactive_file": 20},
			want:  200,
		},
		{
			name:  "cgroup v2 reports only inactive_file",
			usage: 300,
			stats: map[string]uint64{"inactive_file": 20},
			want:  280,
		},
		{
			name:  "the v1 counter is not below the usage",
			usage: 300,
			stats: map[string]uint64{"total_inactive_file": 300, "inactive_file": 20},
			want:  280,
		},
		{
			name:  "no cache counters at all",
			usage: 300,
			stats: nil,
			want:  300,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stats := ContainerStats{}
			stats.Memory.Usage = test.usage
			stats.Memory.Stats = test.stats
			if got := stats.MemoryInUse(); got != test.want {
				t.Fatalf("MemoryInUse = %d, want %d", got, test.want)
			}
		})
	}
}

// A failing sample is an error, not a zero reading the report would take for an idle container.
func TestContainerStatsReportsAFailingSample(t *testing.T) {
	client := fakeDaemon(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})

	stats, err := client.ContainerStats(context.Background(), "abc123")
	if err == nil {
		t.Fatal("ContainerStats: want an error for a 500")
	}
	if stats.CPU.Usage.Total != 0 || stats.Memory.Usage != 0 || len(stats.Networks) != 0 {
		t.Fatalf("stats = %+v, want the zero value", stats)
	}
}
