package main

import (
	"context"
	"fmt"
	"math"
)

type ScaleBar struct {
	ModelDistance float64 `json:"modelDistance"`
	KnownMM       float64 `json:"knownMm"`
}

type MeshCut struct {
	Axis       string      `json:"axis"`
	Coordinate float64     `json:"coordinate"`
	Keep       string      `json:"keep"`
	Normal     *[3]float64 `json:"normal,omitempty"`
}

type MeasurementRequest struct {
	MeshPath             string     `json:"meshPath"`
	ScaleBars            []ScaleBar `json:"scaleBars"`
	ScaleToleranceMM     float64    `json:"scaleToleranceMm"`
	Cut                  *MeshCut   `json:"cut,omitempty"`
	KeepLargestComponent bool       `json:"keepLargestComponent"`
	SolidVolumeCM3       *float64   `json:"solidVolumeCm3,omitempty"`
	LanceVolumeCM3       *float64   `json:"lanceVolumeCm3,omitempty"`
	FreezeCorrection     bool       `json:"freezeCorrection"`
	OutputMeshPath       string     `json:"-"`
}

type scaleBarResult struct {
	ScaleBar
	FittedMM   float64 `json:"fittedMm"`
	ResidualMM float64 `json:"residualMm"`
}

type measurementBounds struct {
	Min meshPoint `json:"min"`
	Max meshPoint `json:"max"`
}

type MeasurementResult struct {
	MMPerUnit              float64           `json:"mmPerUnit"`
	ScaleRMSEMM            float64           `json:"scaleRmseMm"`
	ScaleMaxErrorMM        float64           `json:"scaleMaxErrorMm"`
	ScaleToleranceMM       float64           `json:"scaleToleranceMm"`
	ScalePassed            bool              `json:"scalePassed"`
	ScaleBars              []scaleBarResult  `json:"scaleBars"`
	MeshBounds             measurementBounds `json:"meshBounds"`
	Cut                    *MeshCut          `json:"cut,omitempty"`
	AreaCM2                float64           `json:"areaCm2"`
	VolumeCM3              float64           `json:"volumeCm3"`
	LanceVolumeCM3         *float64          `json:"lanceVolumeCm3,omitempty"`
	BulkVolumeCM3          float64           `json:"bulkVolumeCm3"`
	CorrectedBulkVolumeCM3 *float64          `json:"correctedBulkVolumeCm3,omitempty"`
	SolidVolumeCM3         *float64          `json:"solidVolumeCm3,omitempty"`
	PorosityPercent        *float64          `json:"porosityPercent,omitempty"`
	PorosityFormula        string            `json:"porosityFormula,omitempty"`
	Triangles              int               `json:"triangles"`
	RemovedComponents      int               `json:"removedComponents"`
	Warnings               []string          `json:"warnings"`
}

func MeasureMesh(ctx context.Context, req MeasurementRequest) (MeasurementResult, error) {
	result := MeasurementResult{Cut: req.Cut, Warnings: []string{}}
	if err := result.fitScale(req.ScaleBars, req.ScaleToleranceMM); err != nil {
		return MeasurementResult{}, err
	}
	if err := validateVolumeInputs(req); err != nil {
		return MeasurementResult{}, err
	}
	mesh, err := readMeasurementPLY(ctx, req.MeshPath)
	if err != nil {
		return MeasurementResult{}, fmt.Errorf("read triangle mesh: %w", err)
	}
	var plane *meshPlane
	if req.Cut != nil {
		plane, err = prepareMeshPlane(*req.Cut)
		if err != nil {
			return MeasurementResult{}, err
		}
		if err := mesh.clip(ctx, *plane); err != nil {
			return MeasurementResult{}, err
		}
	}
	removed, err := mesh.filterComponents(ctx, req.KeepLargestComponent)
	if err != nil {
		return MeasurementResult{}, err
	}
	result.RemovedComponents = removed
	if err := mesh.seal(ctx, plane); err != nil {
		return MeasurementResult{}, err
	}
	bounds, area, volume, err := mesh.geometry(ctx)
	if err != nil {
		return MeasurementResult{}, err
	}
	result.MeshBounds = bounds
	result.Triangles = len(mesh.faces)
	cmPerUnit := result.MMPerUnit / 10
	result.AreaCM2 = area * cmPerUnit * cmPerUnit
	result.VolumeCM3 = volume * cmPerUnit * cmPerUnit * cmPerUnit
	if !finitePositive(result.AreaCM2) || !finitePositive(result.VolumeCM3) {
		return MeasurementResult{}, fmt.Errorf("calibrated mesh area or volume is outside the numeric range")
	}
	if err := result.calculatePorosity(req); err != nil {
		return MeasurementResult{}, err
	}
	if req.OutputMeshPath != "" {
		if err := mesh.writeCalibrated(ctx, req.OutputMeshPath, result.MMPerUnit); err != nil {
			return MeasurementResult{}, fmt.Errorf("export calibrated mesh: %w", err)
		}
	}
	return result, nil
}

func (result *MeasurementResult) fitScale(bars []ScaleBar, tolerance float64) error {
	if len(bars) == 0 {
		return fmt.Errorf("enter at least one measured and known scale-bar length")
	}
	if tolerance == 0 {
		tolerance = 3
	}
	if !finitePositive(tolerance) {
		return fmt.Errorf("scale tolerance must be positive and finite")
	}
	var maxModelDistance float64
	knownLengths := make(map[float64]struct{})
	for i, bar := range bars {
		if !finitePositive(bar.ModelDistance) || !finitePositive(bar.KnownMM) {
			return fmt.Errorf("scale bar %d needs positive, finite lengths", i+1)
		}
		maxModelDistance = math.Max(maxModelDistance, bar.ModelDistance)
		knownLengths[bar.KnownMM] = struct{}{}
	}
	var cross, squared float64
	for _, bar := range bars {
		normalized := bar.ModelDistance / maxModelDistance
		cross += normalized * bar.KnownMM
		squared += normalized * normalized
	}
	result.MMPerUnit = cross / squared / maxModelDistance
	if !finitePositive(result.MMPerUnit) {
		return fmt.Errorf("fitted scale is outside the numeric range")
	}
	var residualLength float64
	for _, bar := range bars {
		fitted := result.MMPerUnit * bar.ModelDistance
		residual := fitted - bar.KnownMM
		if !measurementFinite(residual) {
			return fmt.Errorf("scale-bar residual is outside the numeric range")
		}
		result.ScaleBars = append(result.ScaleBars, scaleBarResult{bar, fitted, residual})
		residualLength = math.Hypot(residualLength, residual)
		result.ScaleMaxErrorMM = math.Max(result.ScaleMaxErrorMM, math.Abs(residual))
	}
	result.ScaleRMSEMM = residualLength / math.Sqrt(float64(len(bars)))
	if !measurementFinite(result.ScaleRMSEMM) {
		return fmt.Errorf("scale RMSE is outside the numeric range")
	}
	result.ScaleToleranceMM = tolerance
	result.ScalePassed = result.ScaleRMSEMM < tolerance && len(knownLengths) >= 3
	if len(knownLengths) < 3 {
		result.Warnings = append(result.Warnings, "The freeze-core procedure uses at least three scale bars with different known lengths.")
	}
	if result.ScaleRMSEMM >= tolerance {
		result.Warnings = append(result.Warnings, "Scale RMSE reaches or exceeds the specified tolerance.")
	}
	return nil
}

func validateVolumeInputs(req MeasurementRequest) error {
	if req.LanceVolumeCM3 != nil && (!measurementFinite(*req.LanceVolumeCM3) || *req.LanceVolumeCM3 < 0) {
		return fmt.Errorf("enclosed lance volume must be finite and at least zero")
	}
	if req.SolidVolumeCM3 != nil && !finitePositive(*req.SolidVolumeCM3) {
		return fmt.Errorf("measured sediment solid volume must be positive and finite")
	}
	if req.FreezeCorrection && req.SolidVolumeCM3 == nil {
		return fmt.Errorf("freeze correction requires the measured sediment solid volume")
	}
	return nil
}

func (result *MeasurementResult) calculatePorosity(req MeasurementRequest) error {
	result.BulkVolumeCM3 = result.VolumeCM3
	result.LanceVolumeCM3 = req.LanceVolumeCM3
	if req.LanceVolumeCM3 != nil {
		result.BulkVolumeCM3 -= *req.LanceVolumeCM3
		if result.BulkVolumeCM3 <= 0 {
			return fmt.Errorf("enclosed lance volume must be smaller than the measured mesh volume")
		}
	}
	result.SolidVolumeCM3 = req.SolidVolumeCM3
	if req.SolidVolumeCM3 == nil {
		return nil
	}
	solid := *req.SolidVolumeCM3
	if solid > result.BulkVolumeCM3 {
		return fmt.Errorf("sediment solid volume exceeds bulk volume after lance subtraction")
	}
	bulk := result.BulkVolumeCM3
	result.PorosityFormula = "100 × (1 − solid volume / bulk volume)"
	if req.FreezeCorrection {
		// Seitz (2020), equation 3.1, https://d-nb.info/1226156045/34#page=73
		bulk -= (bulk - solid) * 0.0917
		result.CorrectedBulkVolumeCM3 = &bulk
		result.PorosityFormula = "100 × (1 − solid volume / (bulk volume − (bulk volume − solid volume) × 0.0917)), Seitz (2020), equation 3.1"
	}
	porosity := 100 * (1 - solid/bulk)
	result.PorosityPercent = &porosity
	return nil
}

func measurementFinite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func finitePositive(v float64) bool    { return v > 0 && measurementFinite(v) }
