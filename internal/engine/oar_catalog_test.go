package engine

import (
	"encoding/json"
	"testing"
)

func TestOARCapabilitiesManualCompaction(t *testing.T) {
	var caps oarCapabilities
	if err := json.Unmarshal([]byte(`{"manualCompaction":true,"mcpTransports":["stdio"]}`), &caps); err != nil {
		t.Fatal(err)
	}
	if !caps.ManualCompaction {
		t.Fatal("manualCompaction capability was not decoded")
	}
	if caps.refuses("manualCompaction") {
		t.Fatal("supported manual compaction must not be refused")
	}
}
