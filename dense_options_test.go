package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMacDenseDefaultsToOpenMVSWithoutGPU(t *testing.T) {
	cfg, err := prepareObjectDenseOptions(ReconstructionConfig{Dense: true, Mesh: true, Texture: true}, "darwin")
	if err != nil || cfg.DenseEngine != "openmvs" || cfg.GPU {
		t.Fatalf("macOS dense configuration = %+v, %v", cfg, err)
	}
	if _, err := prepareObjectDenseOptions(ReconstructionConfig{Dense: true, DenseEngine: "colmap"}, "darwin"); err == nil {
		t.Fatal("explicit GPU-only COLMAP dense backend should be rejected on macOS")
	}
}

func TestGPUCheckpointKeepsExistingConfigShape(t *testing.T) {
	cfg, err := prepareObjectDenseOptions(ReconstructionConfig{Dense: true, GPU: true, DenseEngine: "colmap"}, "linux")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "denseEngine") || strings.Contains(string(data), "openmvsPath") {
		t.Fatalf("legacy COLMAP checkpoint fields changed: %s", data)
	}
}
