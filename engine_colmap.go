package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type colmapBinary struct {
	executable string
}

func findCOLMAP(requested string) (colmapBinary, error) {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		binary, err := findEngineBinary("colmap")
		if err != nil {
			return colmapBinary{}, errors.New("set the COLMAP install directory or add its executable to PATH")
		}
		requested = binary
	}
	if runtime.GOOS == "windows" {
		if info, err := os.Stat(requested); err == nil && info.IsDir() {
			requested = filepath.Join(requested, "bin", "colmap.exe")
		}
		// Official Windows archives place the real executable next to their
		// libraries in bin. Resolve the wrapper without invoking cmd.exe.
		if strings.EqualFold(filepath.Base(requested), "COLMAP.bat") {
			requested = filepath.Join(filepath.Dir(requested), "bin", "colmap.exe")
		}
		if !strings.EqualFold(filepath.Ext(requested), ".exe") {
			return colmapBinary{}, errors.New("select colmap.exe or the official COLMAP Windows archive directory")
		}
	} else if info, err := os.Stat(requested); err == nil && info.IsDir() {
		for _, path := range []string{
			filepath.Join(requested, "bin", "colmap"),
			filepath.Join(requested, "colmap"),
			filepath.Join(requested, "Contents", "MacOS", "colmap"),
		} {
			if binary, err := exec.LookPath(path); err == nil {
				requested = binary
				break
			}
		}
	}
	path, err := engineInputPath(requested, false)
	if err != nil {
		return colmapBinary{}, fmt.Errorf("cannot locate COLMAP: %w", err)
	}
	if runtime.GOOS != "windows" {
		if _, err := exec.LookPath(path); err != nil {
			return colmapBinary{}, fmt.Errorf("COLMAP is not executable: %w", err)
		}
	}
	return colmapBinary{executable: path}, nil
}

func (c colmapBinary) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := engineExec(ctx, c.executable, args...)
	if runtime.GOOS == "windows" {
		bin := filepath.Dir(c.executable)
		plugins := filepath.Join(filepath.Dir(bin), "plugins")
		cmd.Env = append(os.Environ(), "PATH="+bin+";"+os.Getenv("PATH"))
		if info, err := os.Stat(plugins); err == nil && info.IsDir() {
			cmd.Env = append(cmd.Env, "QT_PLUGIN_PATH="+plugins, "QT_QPA_PLATFORM_PLUGIN_PATH="+filepath.Join(plugins, "platforms"))
		}
	} else if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" && os.Getenv("QT_QPA_PLATFORM") == "" {
		cmd.Env = append(os.Environ(), "QT_QPA_PLATFORM=offscreen")
	}
	return cmd
}

func (c colmapBinary) help(ctx context.Context, subcommand ...string) (string, error) {
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := c.command(probe, append(subcommand, "-h")...)
	cmd.WaitDelay = 2 * time.Second
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("could not read COLMAP help (%s): %w", strings.TrimSpace(string(output)), err)
	}
	return string(output), nil
}

type colmapRun struct {
	context.Context
	colmapBinary
	log     io.Writer
	root    string
	threads string
}

func (r colmapRun) run(title, command string, args ...string) error {
	cmd := r.command(r.Context, append([]string{command}, args...)...)
	cmd.Dir = r.root
	return engineCommand(r.Context, r.log, title, cmd)
}

func (r colmapRun) stage(stage string, run func() error) error {
	if err := r.Err(); err != nil {
		return err
	}
	checkpoint := filepath.Join(r.root, "."+stage+".done")
	if _, err := os.Stat(checkpoint); err == nil {
		fmt.Fprintf(r.log, "Resuming after %s\n", stage)
		return nil
	}
	if err := run(); err != nil {
		return err
	}
	return os.WriteFile(checkpoint, []byte("complete\n"), 0644)
}

func (r colmapRun) plyStage(stage, output, element string, dependent []string, run func() error) error {
	return r.checkedStage(stage, dependent, []string{output}, func() error {
		return verifyPLYOutput(r.Context, output, element)
	}, run)
}

func (r colmapRun) checkedStage(stage string, dependent, outputs []string, validate, run func() error) error {
	if err := r.Err(); err != nil {
		return err
	}
	marker := filepath.Join(r.root, "."+stage+".done")
	if _, err := os.Stat(marker); err == nil {
		if err := validate(); err == nil {
			fmt.Fprintf(r.log, "Resuming after %s\n", stage)
			return nil
		} else {
			if r.Err() != nil {
				return r.Err()
			}
			fmt.Fprintf(r.log, "Rebuilding %s checkpoint: %v\n", stage, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Invalidate dependent stages before removing the producer checkpoint.
	// A crash or I/O error partway through leaves a safe retry.
	for _, invalid := range append(append([]string{}, dependent...), stage) {
		if err := removeEngineFile(filepath.Join(r.root, "."+invalid+".done")); err != nil {
			return err
		}
	}
	return r.stage(stage, func() error {
		for _, path := range outputs {
			if err := removeEngineFile(path); err != nil {
				return err
			}
		}
		if err := run(); err != nil {
			return err
		}
		return validate()
	})
}

func removeEngineFile(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func runCOLMAP(ctx context.Context, cfg ReconstructionConfig, log io.Writer) ([]ReconstructionArtifact, error) {
	colmap, err := findCOLMAP(cfg.COLMAPPath)
	if err != nil {
		return nil, err
	}
	help, err := colmap.help(ctx)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(help, "feature_extractor") {
		return nil, errors.New("the selected executable does not advertise COLMAP reconstruction commands")
	}
	cpuDense := cfg.Dense && cfg.DenseEngine == "openmvs"
	if cfg.Dense && !cpuDense && (!strings.Contains(help, "patch_match_stereo") ||
		(strings.Contains(help, "without CUDA") && !strings.Contains(help, "with HIP"))) {
		return nil, errors.New("the selected COLMAP build does not provide GPU dense stereo; install a CUDA-enabled build")
	}
	if cfg.Texture && !cpuDense && !strings.Contains(help, "mesh_texturer") {
		return nil, errors.New("this COLMAP build has no mesh_texturer command; use a build with that command or disable texture generation")
	}
	var nativeMVS openMVSBinary
	if cpuDense {
		nativeMVS, err = findOpenMVS(cfg.OpenMVSPath, cfg.Mesh, cfg.Texture)
		if err != nil {
			return nil, err
		}
		cfg.OpenMVSPath = nativeMVS.directory
	}
	work := filepath.Join(cfg.ProjectDir, "colmap")
	if err := os.MkdirAll(work, 0755); err != nil {
		return nil, err
	}
	if err := recordCOLMAPInputs(work, cfg, colmap.executable); err != nil {
		return nil, err
	}
	run := colmapRun{Context: ctx, colmapBinary: colmap, log: log, root: work, threads: strconv.Itoa(cfg.Threads)}
	caps, err := colmapOptions(ctx, colmap, cfg.Matcher)
	if err != nil {
		return nil, err
	}
	size, features := colmapQuality(cfg.Quality)
	database := filepath.Join(work, "database.db")
	paths := []string{"--database_path", database, "--image_path", cfg.ImageDir}
	extractArgs, matchArgs := colmapSparseArguments(cfg, caps, paths, database, size, features, run.threads)
	if err := run.stage("features", func() error {
		return run.run("Extract photo features", "feature_extractor", extractArgs...)
	}); err != nil {
		return nil, err
	}
	if err := run.stage("matching", func() error {
		return run.run("Match photo features", cfg.Matcher+"_matcher", matchArgs...)
	}); err != nil {
		return nil, err
	}
	sparse := filepath.Join(work, "sparse")
	if err := run.stage("mapping", func() error {
		return run.mapModel(sparse, paths, cfg.Threads)
	}); err != nil {
		return nil, err
	}
	model, count, models, err := largestCOLMAPModel(sparse)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(log, "Selected %s with %d registered photos from %d separate sparse reconstruction(s).\n", filepath.Base(model), count, models)
	sparseOutput := filepath.Join(work, "sparse.ply")
	if err := run.plyStage("sparse-export", sparseOutput, "vertex", nil, func() error {
		return run.run("Export sparse point cloud", "model_converter",
			"--input_path", model, "--output_path", sparseOutput, "--output_type", "PLY")
	}); err != nil {
		return nil, err
	}
	artifacts := appendEngineArtifact(nil, engineArtifact(work, "Sparse point cloud", "point-cloud", "sparse.ply"))
	if !cfg.Dense {
		return artifacts, nil
	}
	if cpuDense {
		return run.denseOpenMVS(cfg, nativeMVS, size, model, artifacts)
	}
	return run.dense(cfg, size, model, artifacts)
}

type colmapOptionGroups struct {
	extract string
	match   string
}

func colmapOptions(ctx context.Context, colmap colmapBinary, matcher string) (colmapOptionGroups, error) {
	extractorHelp, err := colmap.help(ctx, "feature_extractor")
	if err != nil {
		return colmapOptionGroups{}, err
	}
	matcherHelp, err := colmap.help(ctx, matcher+"_matcher")
	if err != nil {
		return colmapOptionGroups{}, err
	}
	groups := colmapOptionGroups{extract: "SiftExtraction", match: "SiftMatching"}
	if strings.Contains(extractorHelp, "--FeatureExtraction.use_gpu") {
		groups.extract = "FeatureExtraction"
	}
	if strings.Contains(matcherHelp, "--FeatureMatching.use_gpu") {
		groups.match = "FeatureMatching"
	}
	return groups, nil
}

func colmapSparseArguments(cfg ReconstructionConfig, groups colmapOptionGroups, paths []string, database, size, features, threads string) ([]string, []string) {
	gpu := strconv.FormatBool(cfg.GPU)
	extract := append(append([]string{}, paths...),
		"--"+groups.extract+".use_gpu", gpu,
		"--"+groups.extract+".max_image_size", size,
		"--SiftExtraction.max_num_features", features,
	)
	match := []string{"--database_path", database, "--" + groups.match + ".use_gpu", gpu}
	if cfg.Threads > 0 {
		extract = append(extract, "--"+groups.extract+".num_threads", threads)
		match = append(match, "--"+groups.match+".num_threads", threads)
	}
	if cfg.CameraMode == "folder" {
		extract = append(extract, "--ImageReader.single_camera_per_folder", "1")
	}
	if cfg.MaskDir != "" {
		extract = append(extract, "--ImageReader.mask_path", cfg.MaskDir)
	}
	if cfg.ImageListPath != "" {
		extract = append(extract, "--image_list_path", cfg.ImageListPath)
	}
	return extract, match
}

func colmapQuality(quality string) (size, features string) {
	switch quality {
	case "draft":
		return "1600", "4096"
	case "high":
		return "4000", "16384"
	default:
		return "2400", "8192"
	}
}

func recordCOLMAPInputs(root string, cfg ReconstructionConfig, executable string) error {
	path := filepath.Join(root, "inputs.json")
	// Preserve the fingerprint of saved COLMAP-only jobs across the release
	// that added an optional dense backend.
	if !cfg.Dense || cfg.DenseEngine == "colmap" {
		cfg.DenseEngine, cfg.OpenMVSPath = "", ""
	}
	input := struct {
		ReconstructionConfig
		Executable string `json:"executable"`
		ImageList  string `json:"imageList"`
	}{cfg, executable, cfg.ImageListPath}
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	previous, err := os.ReadFile(path)
	if err == nil {
		if !bytes.Equal(previous, data) {
			return errors.New("the saved COLMAP work belongs to different inputs or settings; start a new job for changed settings")
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

func (r colmapRun) mapModel(sparse string, paths []string, threads int) error {
	if _, err := os.Stat(sparse); err == nil {
		// A completed directory may have been promoted before its marker.
		_, _, _, err = largestCOLMAPModel(sparse)
		return err
	}
	staging, err := os.MkdirTemp(r.root, "mapping-")
	if err != nil {
		return err
	}
	// staging is an absolute, newly created child of this job's work directory.
	if filepath.Dir(staging) == r.root {
		defer os.RemoveAll(staging)
	}
	args := append(append([]string{}, paths...), "--output_path", staging)
	if threads > 0 {
		args = append(args, "--Mapper.num_threads", r.threads)
	}
	if err := r.run("Align cameras and triangulate points", "mapper", args...); err != nil {
		return err
	}
	if _, _, _, err := largestCOLMAPModel(staging); err != nil {
		return err
	}
	return os.Rename(staging, sparse)
}

func largestCOLMAPModel(sparse string) (model string, registered uint64, models int, err error) {
	entries, err := os.ReadDir(sparse)
	if err != nil {
		return "", 0, 0, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		folder := filepath.Join(sparse, entry.Name())
		file, err := os.Open(filepath.Join(folder, "images.bin"))
		if err != nil {
			continue
		}
		var count uint64
		err = binary.Read(file, binary.LittleEndian, &count)
		file.Close()
		if err != nil || count < 2 {
			continue
		}
		models++
		if count > registered {
			model, registered = folder, count
		}
	}
	if model == "" {
		return "", 0, 0, errors.New("COLMAP could not align the photos into a usable model; review overlap, masks and camera grouping")
	}
	return model, registered, models, nil
}

func (r colmapRun) undistortDensePhotos(cfg ReconstructionConfig, size, model, workspace, stage string) ([]string, error) {
	if err := os.MkdirAll(workspace, 0755); err != nil {
		return nil, err
	}
	options := []string{"--output_type", "COLMAP", "--max_image_size", size}
	if err := r.stage(stage, func() error {
		args := append(append([]string{}, options...),
			"--image_path", cfg.ImageDir, "--input_path", model, "--output_path", workspace)
		return r.run("Prepare undistorted photos for dense stereo", "image_undistorter", args...)
	}); err != nil {
		return nil, err
	}
	return options, nil
}

func (r colmapRun) dense(cfg ReconstructionConfig, size, model string, artifacts []ReconstructionArtifact) ([]ReconstructionArtifact, error) {
	workspace := filepath.Join(r.root, "dense")
	options, err := r.undistortDensePhotos(cfg, size, model, workspace, "undistortion")
	if err != nil {
		return artifacts, err
	}
	maskWorkspace := filepath.Join(r.root, "dense-masks")
	if cfg.MaskDir != "" {
		names, err := colmapMaskNames(r.Context, model)
		if err != nil {
			return artifacts, err
		}
		masks := make([]calibratedMask, 0, len(names))
		for _, name := range names {
			masks = append(masks, calibratedMask{
				name: name, photo: filepath.Join(workspace, "images", strings.TrimSuffix(name, ".png")),
				path: filepath.Join(maskWorkspace, "images", name),
			})
		}
		if err := r.calibratedMaskStage("verified-mask-undistortion", []string{"fusion", "meshing", "texturing"}, masks, func() error {
			_, err := r.undistortMasks(model, cfg.MaskDir, maskWorkspace, options)
			return err
		}); err != nil {
			return artifacts, err
		}
	}
	workspaceArgs := []string{"--workspace_path", workspace, "--workspace_format", "COLMAP"}
	if err := r.stage("stereo", func() error {
		args := append(append([]string{}, workspaceArgs...), "--PatchMatchStereo.geom_consistency", "true",
			"--PatchMatchStereo.max_image_size", size)
		return r.run("Compute depth maps", "patch_match_stereo", args...)
	}); err != nil {
		return artifacts, err
	}
	fused := filepath.Join(workspace, "fused.ply")
	if err := r.plyStage("fusion", fused, "vertex", []string{"meshing", "texturing"}, func() error {
		args := append(append([]string{}, workspaceArgs...), "--input_type", "geometric", "--output_path", fused)
		if cfg.MaskDir != "" {
			args = append(args, "--StereoFusion.mask_path", filepath.Join(maskWorkspace, "images"))
		}
		if cfg.Threads > 0 {
			args = append(args, "--StereoFusion.num_threads", r.threads)
		}
		args = append(args, "--StereoFusion.use_cache", "1")
		return r.run("Fuse dense point cloud", "stereo_fusion", args...)
	}); err != nil {
		return artifacts, err
	}
	artifacts = appendEngineArtifact(artifacts, engineArtifact(workspace, "Dense point cloud", "point-cloud", "fused.ply"))
	if !cfg.Mesh {
		return artifacts, nil
	}
	surface := filepath.Join(workspace, "surface.ply")
	if err := r.plyStage("meshing", surface, "face", []string{"texturing"}, func() error {
		// Density trimming removes faces and can open a surface intended for
		// volume measurement. The measurement workflow verifies closure.
		args := []string{"--input_path", fused, "--output_path", surface, "--PoissonMeshing.trim", "0"}
		if cfg.Threads > 0 {
			args = append(args, "--PoissonMeshing.num_threads", r.threads)
		}
		return r.run("Build Poisson surface mesh", "poisson_mesher", args...)
	}); err != nil {
		return artifacts, err
	}
	artifacts = appendEngineArtifact(artifacts, engineArtifact(workspace, "Poisson surface mesh", "mesh", "surface.ply"))
	if !cfg.Texture {
		return artifacts, nil
	}
	textured := filepath.Join(workspace, "textured")
	texturedMesh := filepath.Join(textured, "mesh.ply")
	atlas := filepath.Join(textured, "texture.png")
	if err := r.checkedStage("texturing", nil, []string{texturedMesh, atlas}, func() error {
		if file := engineArtifact(textured, "Texture atlas", "texture", "texture.png"); file.Path == "" {
			return errors.New("COLMAP did not produce the mesh texture atlas")
		}
		return verifyPLYOutput(r.Context, texturedMesh, "face")
	}, func() error {
		return r.run("Texture surface mesh", "mesh_texturer", "--workspace_path", workspace,
			"--input_path", surface, "--output_path", textured)
	}); err != nil {
		return artifacts, err
	}
	artifacts = appendEngineArtifact(artifacts, engineArtifact(textured, "Textured surface mesh", "mesh", "mesh.ply"))
	artifacts = appendEngineArtifact(artifacts, engineArtifact(textured, "Texture atlas", "texture", "texture.png"))
	return artifacts, nil
}
