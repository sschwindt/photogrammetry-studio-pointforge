package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestWorkflowTextIncludesOnlyAvailablePointDimensions(t *testing.T) {
	minimum := 2.0
	opts := workflowExportOptions{Format: "txt", ConfidenceDimension: "userdata", MinConfidence: &minimum}
	available := []string{"X", "Y", "Z", "Red", "Green", "Blue", "Classification", "UserData", "RedEdgeReflectance"}
	pipeline, columns, dimension, err := workflowPDALPipeline(opts, "sample.laz", "export.txt", available)
	if err != nil {
		t.Fatal(err)
	}
	expected := []string{"X", "Y", "Z", "Red", "Green", "Blue", "UserData", "RedEdgeReflectance"}
	if !slices.Equal(columns, expected) || dimension != "UserData" {
		t.Fatalf("columns = %v, filter dimension = %q", columns, dimension)
	}
	var stages []map[string]any
	if err := json.Unmarshal(pipeline, &stages); err != nil {
		t.Fatal(err)
	}
	if stages[1]["expression"] != "UserData >= 2" || stages[2]["write_header"] != false || stages[2]["delimiter"] != " " {
		t.Fatalf("unexpected pipeline %s", pipeline)
	}
	opts.ConfidenceDimension = "AgisoftConfidence"
	if _, _, _, err := workflowPDALPipeline(opts, "sample.laz", "export.txt", available); err == nil {
		t.Fatal("filtering must fail if the source lacks the selected dimension")
	}
}

func TestWorkflowExportWithPDAL(t *testing.T) {
	pdal := os.Getenv("POINTFORGE_TEST_PDAL")
	if pdal == "" {
		t.Skip("set POINTFORGE_TEST_PDAL to the native PDAL executable")
	}
	ctx := context.Background()
	dir := t.TempDir()
	csv := filepath.Join(dir, "points.csv")
	const samples = "X,Y,Z,Red,Green,Blue,Intensity,Confidence,NormalX,RedEdgeReflectance,Classification,UserData\n" +
		"500001,5300000,50,768,1024,1280,200,0,0.5,0.125,7,0\n" +
		"500002,5300000,51,15000,17000,19000,300,1,0.5,0.250,7,1\n" +
		"500003,5300000,52,51000,53000,55000,400,2,0.5,0.375,7,2\n" +
		"500004,5300000,53,57000,59000,61000,500,3,0.5,0.500,7,3\n"
	if err := os.WriteFile(csv, []byte(samples), 0600); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "points.las")
	fixture, err := json.Marshal([]map[string]any{
		{"type": "readers.text", "filename": csv},
		{
			"type": "writers.las", "filename": filepath.Base(source), "a_srs": "EPSG:32632", "minor_version": 4,
			"dataformat_id": 7, "scale_x": .001, "scale_y": .001, "scale_z": .001, "offset_y": 5300000,
			"extra_dims": "Confidence=uint8,NormalX=float,RedEdgeReflectance=double",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := engineExec(ctx, pdal, "pipeline", "--stdin", "--stream")
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(fixture)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create fixture: %v\n%s", err, output)
	}
	initial, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	minimum := 2.0
	for _, format := range []string{"laz", "txt"} {
		opts := workflowExportOptions{
			Source: source, Destination: filepath.Join(dir, "export."+format), Format: format,
			MinConfidence: &minimum, ConfidenceDimension: "Confidence", PDALPath: pdal,
		}
		var log bytes.Buffer
		results, err := runWorkflowExport(ctx, opts, &log)
		if err != nil || len(results) != 2 {
			t.Fatalf("export %s: %v %v\n%s", format, results, err, log.String())
		}
		meta, err := os.ReadFile(results[1].Path)
		if err != nil {
			t.Fatal(err)
		}
		var report struct {
			Columns []string        `json:"columns"`
			Before  uint64          `json:"pointsBefore"`
			After   uint64          `json:"pointsRetained"`
			CRS     json.RawMessage `json:"sourceCRS"`
		}
		if err := json.Unmarshal(meta, &report); err != nil {
			t.Fatal(err)
		}
		if report.Before != 4 || report.After != 2 || !bytes.Contains(report.CRS, []byte("32632")) {
			t.Fatalf("wrong counts or CRS in report: %s", meta)
		}
		if format == "txt" {
			out, err := os.ReadFile(opts.Destination)
			if err != nil {
				t.Fatal(err)
			}
			line, _, _ := strings.Cut(string(out), "\n")
			values := strings.Fields(line)
			if len(values) != len(report.Columns) || slices.Contains(report.Columns, "Classification") {
				t.Fatalf("incorrect columns %v for line %q", report.Columns, line)
			}
			for field, result := range map[string]float64{"RedEdgeReflectance": .375, "Red": 51000, "Intensity": 400, "Confidence": 2, "UserData": 2} {
				index := slices.Index(report.Columns, field)
				if index < 0 {
					t.Fatalf("missing field %s", field)
				}
				if actual, err := strconv.ParseFloat(values[index], 64); err != nil || result != actual {
					t.Errorf("%s = %s, expected %g", field, values[index], result)
				}
			}
		}
	}
	unchanged, err := os.ReadFile(source)
	if err != nil || !bytes.Equal(initial, unchanged) {
		t.Fatal("the input cloud was modified")
	}
	opts := workflowExportOptions{
		Source: source, Destination: filepath.Join(dir, "missing.txt"), Format: "txt",
		MinConfidence: &minimum, ConfidenceDimension: "Absent", PDALPath: pdal,
	}
	if _, err := runWorkflowExport(ctx, opts, io.Discard); err == nil {
		t.Fatal("PDAL export accepted a missing confidence field")
	}
}
