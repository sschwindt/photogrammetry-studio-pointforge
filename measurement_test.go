package main

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const measurementCube = `ply
format ascii 1.0
element vertex 8
property float x
property float y
property float z
property uchar red
element face 12
property list uchar int vertex_indices
end_header
0 0 0 255
1 0 0 255
1 1 0 255
0 1 0 255
0 0 1 255
1 0 1 255
1 1 1 255
0 1 1 255
3 0 2 1
3 0 3 2
3 4 5 6
3 4 6 7
3 0 1 5
3 0 5 4
3 1 2 6
3 1 6 5
3 2 3 7
3 2 7 6
3 3 0 4
3 3 4 7
`

func writeMeasurementFixture(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mesh.ply")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertMeasurementNumber(t *testing.T, value, want float64) {
	t.Helper()
	if !measurementFinite(value) || math.Abs(value-want) > 1e-10 {
		t.Errorf("got %.12g, want %.12g", value, want)
	}
}

func TestMeasureClippedCubeAndCalibratedExport(t *testing.T) {
	solid, lance := 0.2, 0.1
	output := filepath.Join(t.TempDir(), "scaled.ply")
	req := MeasurementRequest{
		MeshPath:         writeMeasurementFixture(t, measurementCube),
		ScaleBars:        []ScaleBar{{1, 10}, {2, 20}, {3, 30}},
		Cut:              &MeshCut{Axis: "z", Coordinate: 0.5, Keep: "below"},
		SolidVolumeCM3:   &solid,
		LanceVolumeCM3:   &lance,
		FreezeCorrection: true,
		OutputMeshPath:   output,
	}
	result, err := MeasureMesh(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	assertMeasurementNumber(t, result.MMPerUnit, 10)
	assertMeasurementNumber(t, result.ScaleRMSEMM, 0)
	if !result.ScalePassed || len(result.Warnings) != 0 {
		t.Errorf("expected three clean scale lengths, got %+v", result)
	}
	assertMeasurementNumber(t, result.AreaCM2, 4)
	assertMeasurementNumber(t, result.VolumeCM3, 0.5)
	assertMeasurementNumber(t, result.BulkVolumeCM3, 0.4)
	if result.CorrectedBulkVolumeCM3 == nil || result.PorosityPercent == nil || !strings.Contains(result.PorosityFormula, "Seitz") {
		t.Fatalf("expected corrected volume and porosity, got %+v", result)
	}
	assertMeasurementNumber(t, *result.CorrectedBulkVolumeCM3, 0.38166)
	assertMeasurementNumber(t, *result.PorosityPercent, 100*(1-0.2/0.38166))
	assertMeasurementNumber(t, result.MeshBounds.Max[2], 0.5)
	calibrated, err := MeasureMesh(context.Background(), MeasurementRequest{
		MeshPath: output, ScaleBars: []ScaleBar{{1, 1}},
	})
	if err != nil {
		t.Fatalf("exported cap did not form a closed binary PLY: %v", err)
	}
	assertMeasurementNumber(t, calibrated.AreaCM2, 4)
	assertMeasurementNumber(t, calibrated.VolumeCM3, 0.5)
	assertMeasurementNumber(t, calibrated.MeshBounds.Max[2], 5)
}

func TestMeasureObliqueCutAndInvalidMeshes(t *testing.T) {
	ctx := context.Background()
	mesh := writeMeasurementFixture(t, measurementCube)
	scales := []ScaleBar{{1, 10}}
	result, err := MeasureMesh(ctx, MeasurementRequest{
		MeshPath: mesh, ScaleBars: scales,
		Cut: &MeshCut{Normal: &[3]float64{1, 1, 1}, Coordinate: 1 / math.Sqrt(3), Keep: "below"},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertMeasurementNumber(t, result.AreaCM2, 1.5+math.Sqrt(3)/2)
	assertMeasurementNumber(t, result.VolumeCM3, 1.0/6)
	if result.ScalePassed || len(result.Warnings) != 1 {
		t.Errorf("one scale bar should produce freeze-core guidance, got %+v", result)
	}
	open := strings.Replace(strings.Replace(measurementCube, "element face 12", "element face 11", 1), "3 4 5 6\n", "", 1)
	_, err = MeasureMesh(ctx, MeasurementRequest{MeshPath: writeMeasurementFixture(t, open), ScaleBars: scales})
	if err == nil || !strings.Contains(err.Error(), "mesh is open") {
		t.Errorf("expected open mesh error, got %v", err)
	}
	_, err = MeasureMesh(ctx, MeasurementRequest{
		MeshPath: writeMeasurementFixture(t, open), ScaleBars: scales,
		Cut: &MeshCut{Axis: "z", Coordinate: 0.5, Keep: "above"},
	})
	if err == nil || !strings.Contains(err.Error(), "outside the cut plane") {
		t.Errorf("expected an off-plane hole error, got %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = MeasureMesh(canceled, MeasurementRequest{MeshPath: mesh, ScaleBars: scales})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("expected cancellation, got %v", err)
	}
}
