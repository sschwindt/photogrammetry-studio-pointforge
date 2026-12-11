package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type workflowExportOptions struct {
	Source              string
	Destination         string
	Format              string
	ConfidenceDimension string
	MinConfidence       *float64
	PDALPath            string
	ODMImage            string
}

type workflowPDAL struct {
	executable, docker, image, name string
	dockerOptions                   []string
}

const workflowPDALContainerDir = "/datasets/project"

var pdalDimensionName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func findWorkflowPDAL(path string) (string, error) {
	if path == "" {
		return findEngineBinary("pdal")
	}
	path, err := existingPath(path, false)
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(path), ".exe") {
		return "", errors.New("select the native PDAL executable (.exe)")
	}
	return exec.LookPath(path)
}

func workflowPDALImage(image string) (string, error) {
	image = strings.TrimSpace(image)
	if image == "" {
		return workflowODMImage, nil
	}
	if strings.HasPrefix(image, "-") || strings.ContainsAny(image, " \r\n\t") {
		return "", errors.New("invalid OpenDroneMap Docker image name")
	}
	return image, nil
}

func workflowExportStatus(pdalPath, odmImage string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	pdal, err := findWorkflowPDAL(pdalPath)
	if err == nil {
		output, err := engineExec(ctx, pdal, "--version").Output()
		if err != nil {
			return "Unavailable: PDAL did not respond at " + pdal
		}
		for _, line := range strings.Split(string(output), "\n") {
			if line = strings.TrimSpace(line); strings.HasPrefix(strings.ToLower(line), "pdal ") {
				return "Ready: " + line
			}
		}
		return "Ready: " + pdal
	}
	if pdalPath != "" {
		return "Unavailable: " + err.Error()
	}
	image, err := workflowPDALImage(odmImage)
	if err != nil {
		return "Unavailable: " + err.Error()
	}
	docker, err := findEngineBinary("docker")
	if err != nil {
		return "Missing: install PDAL or start Docker with its Linux engine"
	}
	if output, err := dockerCommand(ctx, docker, "version", "--format", "{{.Server.Os}}").Output(); err == nil && strings.TrimSpace(string(output)) == "linux" {
		return "Ready: Docker Linux engine for PDAL in " + image
	}
	return "Unavailable: install PDAL or start Docker with its Linux engine"
}

func newWorkflowPDAL(ctx context.Context, opts workflowExportOptions) (workflowPDAL, error) {
	pdal, err := findWorkflowPDAL(opts.PDALPath)
	if err == nil {
		return workflowPDAL{executable: pdal}, nil
	}
	if opts.PDALPath != "" {
		return workflowPDAL{}, fmt.Errorf("PDAL executable: %w", err)
	}
	image, err := workflowPDALImage(opts.ODMImage)
	if err != nil {
		return workflowPDAL{}, err
	}
	docker, err := findEngineBinary("docker")
	if err != nil {
		return workflowPDAL{}, errors.New("install PDAL or start Docker to export a point cloud")
	}
	id, err := randomID()
	if err != nil {
		return workflowPDAL{}, err
	}
	var dockerOptions []string
	if runtime.GOOS == "linux" {
		dockerOptions, err = linuxDockerOptions(ctx, docker)
		if err != nil {
			return workflowPDAL{}, err
		}
	}
	return workflowPDAL{docker: docker, image: image, name: "pointforge-export-" + id, dockerOptions: dockerOptions}, nil
}

func (p workflowPDAL) inputName(source string) string {
	if p.docker != "" {
		return "/pointforge-input" + strings.ToLower(filepath.Ext(source))
	}
	return source
}

func (p workflowPDAL) command(ctx context.Context, source, staging string, input io.Reader, args ...string) *exec.Cmd {
	if p.docker == "" {
		cmd := engineExec(ctx, p.executable, args...)
		cmd.Dir = staging
		cmd.Stdin = input
		return cmd
	}
	dockerArgs := []string{"run", "--rm", "--init", "--name", p.name}
	if input != nil {
		dockerArgs = append(dockerArgs, "-i")
	}
	dockerArgs = append(dockerArgs, p.dockerOptions...)
	// Linux Docker options already use /datasets/project as the work directory.
	dockerArgs = append(dockerArgs,
		"--mount", odmBind(source, p.inputName(source), true),
		"--mount", odmBind(staging, workflowPDALContainerDir, false),
		"--entrypoint", "/code/SuperBuild/install/bin/pdal", p.image)
	cmd := dockerCommand(ctx, p.docker, append(dockerArgs, args...)...)
	cmd.Stdin = input
	return cmd
}

func (p workflowPDAL) stop(ctx context.Context, log io.Writer) {
	if p.docker == "" || ctx.Err() == nil {
		return
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	stop := dockerCommand(stopCtx, p.docker, "stop", "--timeout", "8", p.name)
	stop.WaitDelay = 2 * time.Second
	if output, err := stop.CombinedOutput(); err != nil && !strings.Contains(string(output), "No such container") {
		fmt.Fprintf(log, "Docker could not confirm that %s stopped: %s %v\n", p.name, strings.TrimSpace(string(output)), err)
	}
}

type pdalSummary struct {
	Version string `json:"pdal_version"`
	Summary struct {
		Points     uint64          `json:"num_points"`
		Dimensions string          `json:"dimensions"`
		SRS        json.RawMessage `json:"srs"`
	} `json:"summary"`
}

type pdalSummaryBuffer struct {
	data bytes.Buffer
}

func (b *pdalSummaryBuffer) Write(content []byte) (int, error) {
	if len(content) > (16<<20)-b.data.Len() {
		return 0, errors.New("the point-cloud metadata exceeds 16 MiB")
	}
	return b.data.Write(content)
}

func runWorkflowExport(ctx context.Context, opts workflowExportOptions, log io.Writer) ([]ReconstructionArtifact, error) {
	if log == nil {
		log = io.Discard
	}
	source, err := existingPath(opts.Source, false)
	if err != nil {
		return nil, fmt.Errorf("input point cloud: %w", err)
	}
	if ext := strings.ToLower(filepath.Ext(source)); ext != ".las" && ext != ".laz" {
		return nil, errors.New("select an existing LAS or LAZ point cloud")
	}
	if !filepath.IsAbs(opts.Destination) || (opts.Format != "laz" && opts.Format != "txt") ||
		!strings.EqualFold(filepath.Ext(opts.Destination), "."+opts.Format) {
		return nil, errors.New("select an absolute export path ending in .laz or .txt")
	}
	sourceInfo, err := os.Stat(source)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(opts.Destination); err == nil && os.SameFile(sourceInfo, info) {
		return nil, errors.New("choose an output path other than the source point cloud")
	}
	if opts.MinConfidence != nil && (math.IsNaN(*opts.MinConfidence) || math.IsInf(*opts.MinConfidence, 0) || *opts.MinConfidence < 0) {
		return nil, errors.New("minimum confidence must be a non-negative number")
	}
	dir := filepath.Dir(opts.Destination)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	staging, err := os.MkdirTemp(dir, ".pointforge-export-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(staging)

	pdal, err := newWorkflowPDAL(ctx, opts)
	if err != nil {
		return nil, err
	}
	defer pdal.stop(ctx, log)
	if pdal.docker != "" {
		fmt.Fprintf(log, "PDAL uses Docker image %s (container %s).\n", pdal.image, pdal.name)
	}
	var raw pdalSummaryBuffer
	probe := pdal.command(ctx, source, staging, nil, "info", "--summary", "--readers.las.use_eb_vlr=true", pdal.inputName(source))
	probe.Stdout, probe.Stderr = &raw, log
	if err := probe.Run(); err != nil {
		return nil, fmt.Errorf("read LAS/LAZ metadata with PDAL: %w", err)
	}
	var info pdalSummary
	if err := json.Unmarshal(raw.data.Bytes(), &info); err != nil {
		return nil, fmt.Errorf("read PDAL summary: %w", err)
	}
	if info.Summary.Points == 0 {
		return nil, errors.New("the source point cloud contains no points")
	}
	dimensions := strings.Split(info.Summary.Dimensions, ",")
	for i := range dimensions {
		dimensions[i] = strings.TrimSpace(dimensions[i])
	}
	stagedOutput := filepath.Join(staging, "export."+opts.Format)
	// PDAL interprets '#' in a writer filename as a tile placeholder.
	// Keep the native writer path relative to the staging directory.
	pdalOutput := filepath.Base(stagedOutput)
	if pdal.docker != "" {
		pdalOutput = workflowPDALContainerDir + "/" + filepath.Base(stagedOutput)
	}
	pipeline, columns, dimension, err := workflowPDALPipeline(opts, pdal.inputName(source), pdalOutput, dimensions)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(log, "Input contains %d points.\n", info.Summary.Points)
	if opts.MinConfidence != nil {
		fmt.Fprintf(log, "Keeping points with %s ≥ %g.\n", dimension, *opts.MinConfidence)
	}
	cmd := pdal.command(ctx, source, staging, bytes.NewReader(pipeline), "pipeline", "--stdin", "--stream")
	if err := engineCommand(ctx, log, "Export point cloud with PDAL", cmd); err != nil {
		return nil, err
	}
	retained, err := workflowExportCount(ctx, stagedOutput, opts.Format)
	if err != nil {
		return nil, fmt.Errorf("verify point-cloud export: %w", err)
	}
	if retained == 0 {
		return nil, errors.New("no points were retained; lower the minimum or check the selected point dimension")
	}
	if retained > info.Summary.Points || (opts.MinConfidence == nil && retained != info.Summary.Points) {
		return nil, errors.New("the number of exported points does not match the source or filter")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	report := struct {
		Source              string          `json:"source"`
		Output              string          `json:"output"`
		Format              string          `json:"format"`
		PDAL                string          `json:"pdalVersion"`
		CRS                 json.RawMessage `json:"sourceCRS,omitempty"`
		SourceDimensions    []string        `json:"sourceDimensions"`
		Columns             []string        `json:"columns,omitempty"`
		Delimiter           string          `json:"delimiter,omitempty"`
		ConfidenceDimension string          `json:"filterDimension,omitempty"`
		MinConfidence       *float64        `json:"minimumInclusive,omitempty"`
		PointsBefore        uint64          `json:"pointsBefore"`
		PointsRetained      uint64          `json:"pointsRetained"`
		PointsExcluded      uint64          `json:"pointsExcluded"`
	}{
		Source: source, Output: filepath.Base(opts.Destination), Format: opts.Format, PDAL: info.Version,
		CRS: info.Summary.SRS, SourceDimensions: dimensions, Columns: columns,
		ConfidenceDimension: dimension, MinConfidence: opts.MinConfidence, PointsBefore: info.Summary.Points,
		PointsRetained: retained, PointsExcluded: info.Summary.Points - retained,
	}
	if opts.Format == "txt" {
		report.Delimiter = "space"
	}
	if err := os.Rename(stagedOutput, opts.Destination); err != nil {
		return nil, fmt.Errorf("publish point-cloud export: %w", err)
	}
	name := "LAZ point cloud export"
	if opts.Format == "txt" {
		name = "XYZ text point cloud export"
	}
	artifacts := []ReconstructionArtifact{{Name: name, Path: opts.Destination, Kind: "point-cloud"}}
	reportPath := opts.Destination + ".json"
	if err := writeJSONFile(reportPath, report); err != nil {
		return artifacts, fmt.Errorf("save point-cloud export metadata: %w", err)
	}
	fmt.Fprintf(log, "Exported %d points (%d excluded) to %s.\n", retained, report.PointsExcluded, opts.Destination)
	return append(artifacts, ReconstructionArtifact{Name: "Point-cloud export metadata", Path: reportPath, Kind: "report"}), nil
}

func workflowPDALPipeline(opts workflowExportOptions, source, output string, dimensions []string) ([]byte, []string, string, error) {
	available := make(map[string]string, len(dimensions))
	for _, dimension := range dimensions {
		available[strings.ToLower(dimension)] = dimension
	}
	if available["x"] == "" || available["y"] == "" || available["z"] == "" {
		return nil, nil, "", errors.New("the source cloud has no XYZ coordinates")
	}
	stages := []map[string]any{{"type": "readers.las", "filename": source, "use_eb_vlr": true}}
	var dimension string
	if opts.MinConfidence != nil {
		requested := strings.TrimSpace(opts.ConfidenceDimension)
		if requested == "" {
			requested = "Confidence"
		}
		dimension = available[strings.ToLower(requested)]
		if !pdalDimensionName.MatchString(dimension) {
			return nil, nil, "", fmt.Errorf("the source cloud has no %s dimension; choose an existing dimension or disable the filter", requested)
		}
		stages = append(stages, map[string]any{"type": "filters.expression",
			"expression": dimension + " >= " + strconv.FormatFloat(*opts.MinConfidence, 'f', -1, 64)})
	}
	var columns []string
	if opts.Format == "laz" {
		// Classification and intensity are mandatory LAS record fields. Write
		// their neutral values in the RGB export, as in the original script.
		stages = append(stages, map[string]any{"type": "filters.assign", "value": []string{"Intensity = 0", "Classification = 0"}})
		format := 6
		if available["red"] != "" && available["green"] != "" && available["blue"] != "" {
			format = 7
			if available["infrared"] != "" {
				format = 8
			}
		}
		stages = append(stages, map[string]any{
			"type": "writers.las", "filename": output, "compression": true,
			"minor_version": 4, "dataformat_id": format, "forward": "scale,offset,vlr", "extra_dims": "all",
		})
	} else {
		var order []string
		columns, order = workflowTextColumns(available, dimensions)
		stages = append(stages, map[string]any{
			"type": "writers.text", "filename": output, "delimiter": " ", "write_header": false,
			"order": strings.Join(order, ","), "keep_unspecified": false, "precision": 15,
		})
	}
	data, err := json.Marshal(stages)
	return data, columns, dimension, err
}

func workflowTextColumns(available map[string]string, dimensions []string) (columns, order []string) {
	// Preserve existing custom dimensions as well as common LAS dimensions.
	// Their order is recorded in the sidecar for downstream scripts.
	preferred := []string{
		"X", "Y", "Z", "Red", "Green", "Blue", "Infrared", "NormalX", "NormalY", "NormalZ",
		"Intensity", "Confidence", "UserData", "ReturnNumber", "NumberOfReturns", "ScanAngleRank",
		"PointSourceId", "GpsTime", "PointId", "PointIndex",
	}
	integer := map[string]bool{
		"Red": true, "Green": true, "Blue": true, "Infrared": true, "Intensity": true,
		"UserData": true, "ReturnNumber": true, "NumberOfReturns": true, "PointSourceId": true,
		"ScanDirectionFlag": true, "EdgeOfFlightLine": true, "PointId": true, "PointIndex": true,
	}
	seen := map[string]bool{"classification": true, "classflags": true, "synthetic": true, "keypoint": true, "withheld": true, "overlap": true}
	for _, name := range append(preferred, dimensions...) {
		key := strings.ToLower(name)
		dimension := available[key]
		if seen[key] || !pdalDimensionName.MatchString(dimension) {
			continue
		}
		seen[key] = true
		columns = append(columns, dimension)
		switch {
		case dimension == "X" || dimension == "Y" || dimension == "Z":
			order = append(order, dimension+":9")
		case integer[dimension]:
			order = append(order, dimension+":0")
		default:
			order = append(order, dimension)
		}
	}
	return columns, order
}

func workflowExportCount(ctx context.Context, path, format string) (uint64, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	if format == "laz" {
		var header [375]byte
		if _, err := io.ReadFull(file, header[:]); err != nil {
			return 0, err
		}
		if string(header[:4]) != "LASF" || header[24] != 1 || header[25] != 4 ||
			binary.LittleEndian.Uint16(header[94:96]) < uint16(len(header)) || header[104]&0x80 == 0 {
			return 0, errors.New("PDAL did not produce a compressed LAS 1.4 file")
		}
		return binary.LittleEndian.Uint64(header[247:255]), nil
	}
	// Count rows with bounded memory. LAS counts and PDAL statistic metadata
	// can use 32-bit counters, which overflow for large survey exports.
	buffer := make([]byte, 1<<20)
	var count uint64
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		size, err := file.Read(buffer)
		count += uint64(bytes.Count(buffer[:size], []byte{'\n'}))
		if errors.Is(err, io.EOF) {
			return count, nil
		}
		if err != nil {
			return 0, err
		}
	}
}
