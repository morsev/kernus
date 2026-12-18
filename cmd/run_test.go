package cmd

import (
	"testing"

	"github.com/morsev/kernus/internal/agent"
)

func TestFilterStaleContainersByFencingToken(t *testing.T) {
	containers := []agent.ContainerMetric{
		{ID: "c1", Name: "api", Status: "running"},
		{ID: "c2", Name: "db", Status: "running"},
		{ID: "c3", Name: "new-worker", Status: "running"},
	}

	startGen := map[string]uint64{
		"c1": 2,
		"c2": 5,
	}
	currentGen := map[string]uint64{
		"c1": 3, // socket event happened while Collect was in flight
		"c2": 5, // unchanged
	}

	fresh := filterStaleContainers(containers, startGen, currentGen)
	if len(fresh) != 2 {
		t.Fatalf("expected 2 fresh containers (c2, c3), got %d: %+v", len(fresh), fresh)
	}
	if fresh[0].ID != "c2" || fresh[1].ID != "c3" {
		t.Fatalf("expected c2 and c3, got %+v", fresh)
	}
}
