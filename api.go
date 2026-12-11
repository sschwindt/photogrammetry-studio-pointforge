package main

import (
	"crypto/subtle"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func (a *application) routes(host, token string, ui http.Handler, stop func()) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", a.handleStatus)
	mux.HandleFunc("POST /api/status", a.handleStatus)
	mux.HandleFunc("POST /api/quit", func(w http.ResponseWriter, _ *http.Request) {
		if err := a.stopWhenIdle(); err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"stopping": true})
		stop()
	})
	mux.HandleFunc("GET /api/jobs", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, a.list())
	})
	mux.HandleFunc("POST /api/jobs", a.handleCreate)
	mux.HandleFunc("POST /api/templates/inspect", a.handleTemplateInspect)
	mux.HandleFunc("POST /api/pick", a.handlePick)
	mux.HandleFunc("POST /api/mask-preview", a.handleMaskPreview)
	mux.HandleFunc("GET /api/jobs/{id}", a.withJob(func(w http.ResponseWriter, r *http.Request, j job) {
		writeJSON(w, http.StatusOK, j)
	}))
	mux.HandleFunc("POST /api/jobs/{id}/cancel", a.withJob(a.handleCancel))
	mux.HandleFunc("POST /api/jobs/{id}/resume", a.withJob(a.handleResume))
	mux.HandleFunc("GET /api/jobs/{id}/log", a.withJob(func(w http.ResponseWriter, r *http.Request, j job) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if err := logTail(j.Directory, w); err != nil {
			writeError(w, http.StatusInternalServerError, err)
		}
	}))
	mux.HandleFunc("POST /api/jobs/{id}/open", a.withJob(a.handleOpen))
	mux.HandleFunc("GET /api/jobs/{id}/artifacts/{index}", a.withPublishedArtifacts(a.handleArtifact))
	mux.HandleFunc("GET /api/jobs/{id}/preview", a.withPublishedArtifacts(a.handlePreview))
	mux.HandleFunc("POST /api/jobs/{id}/measure", a.withPublishedArtifacts(a.handleMeasure))
	public := http.NewServeMux()
	public.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		ui.ServeHTTP(w, r)
	}))
	authorization := []byte("Bearer " + token)
	public.Handle("/api/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			writeError(w, http.StatusForbidden, errors.New("use the local Pointforge address"))
			return
		}
		credentials := r.Header.Values("Authorization")
		if len(credentials) != 1 || subtle.ConstantTimeCompare([]byte(credentials[0]), authorization) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="Pointforge"`)
			writeError(w, http.StatusUnauthorized, errors.New("Open Pointforge from the app or use the launch link printed in its terminal."))
			return
		}
		if r.Method == http.MethodPost && r.Header.Get("X-Pointforge") != "1" {
			writeError(w, http.StatusForbidden, errors.New("missing Pointforge request header"))
			return
		}
		mux.ServeHTTP(w, r)
	}))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("Cache-Control", "no-store")
		origins := r.Header.Values("Origin")
		if r.Host != host || len(origins) > 1 || (len(origins) == 1 && origins[0] != "http://"+host) {
			writeError(w, http.StatusForbidden, errors.New("use the local Pointforge address"))
			return
		}
		public.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, result any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(result)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func readJSON(w http.ResponseWriter, r *http.Request, value any) bool {
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, errors.New("send an application/json request"))
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request: %w", err))
		return false
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, errors.New("send one JSON object"))
		return false
	}
	return true
}

func (a *application) withJob(handler func(http.ResponseWriter, *http.Request, job)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		j, ok := a.lookup(r.PathValue("id"))
		if !ok {
			writeError(w, http.StatusNotFound, errors.New("project not found"))
			return
		}
		handler(w, r, j)
	}
}

func (a *application) withPublishedArtifacts(handler func(http.ResponseWriter, *http.Request, job)) http.HandlerFunc {
	return a.withJob(func(w http.ResponseWriter, r *http.Request, snapshot job) {
		current, release, err := a.acquirePublishedArtifacts(snapshot.ID)
		if err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		defer release()
		handler(w, r, current)
	})
}

func (a *application) handleStatus(w http.ResponseWriter, r *http.Request) {
	var engines map[string]string
	if r.Method == http.MethodPost {
		var request struct {
			ODMImage    string `json:"odmImage"`
			COLMAPPath  string `json:"colmapPath"`
			OpenMVSPath string `json:"openmvsPath"`
			PDALPath    string `json:"pdalPath"`
		}
		if !readJSON(w, r, &request) {
			return
		}
		engines = EngineStatus(request.ODMImage, request.COLMAPPath, request.OpenMVSPath)
		engines["pdal"] = workflowExportStatus(request.PDALPath, workflowODMImage)
	} else {
		a.probeMu.Lock()
		if time.Since(a.probedAt) > 15*time.Second {
			a.engines = EngineStatus(defaultODMImage, "", "")
			a.engines["pdal"] = workflowExportStatus("", workflowODMImage)
			a.probedAt = time.Now()
		}
		engines = a.engines
		a.probeMu.Unlock()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"engines": engines, "workspace": a.workspace, "platform": runtime.GOOS,
		"defaults":         map[string]string{"odmImage": defaultODMImage},
		"registryWarnings": a.registryWarnings,
	})
}

func (a *application) handleCreate(w http.ResponseWriter, r *http.Request) {
	var cfg jobConfig
	if !readJSON(w, r, &cfg) {
		return
	}
	cfg.RerunFrom = ""
	j, err := a.create(cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, j)
}

func (a *application) handleTemplateInspect(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Kind      string `json:"kind"`
		Input     string `json:"input"`
		ImageDir  string `json:"imageDir"`
		CloudPath string `json:"cloudPath"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	if err := validateWorkflowKind(request.Kind, request.Input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if request.Input == "pointCloud" {
		path, err := workflowCloudPath(request.CloudPath)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, workflowInventory{
			CaptureStamp: "undated", Examples: []string{filepath.Base(path)}, Warnings: []string{},
		})
		return
	}
	inventory, err := inspectWorkflowPhotos(r.Context(), request.Kind, request.ImageDir)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, inventory)
}

func (a *application) handleCancel(w http.ResponseWriter, r *http.Request, j job) {
	j, err := a.cancelJob(j.ID)
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (a *application) handleResume(w http.ResponseWriter, r *http.Request, j job) {
	var request struct {
		RerunFrom string `json:"rerunFrom"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	j, err := a.resume(j.ID, request.RerunFrom)
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (a *application) handlePick(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Kind  string `json:"kind"`
		Title string `json:"title"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	if request.Kind != "file" && request.Kind != "directory" {
		writeError(w, http.StatusBadRequest, errors.New("choose a file or directory"))
		return
	}
	select {
	case a.picker <- struct{}{}:
		defer func() { <-a.picker }()
	default:
		writeError(w, http.StatusConflict, errors.New("a file picker is already open"))
		return
	}
	path, err := pickPath(r.Context(), request.Kind, request.Title)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": path})
}

func (a *application) handleMaskPreview(w http.ResponseWriter, r *http.Request) {
	var request maskPreviewRequest
	if !readJSON(w, r, &request) {
		return
	}
	select {
	case a.measure <- struct{}{}:
		defer func() { <-a.measure }()
	default:
		writeError(w, http.StatusConflict, errors.New("another preview or measurement is in progress"))
		return
	}
	pic, err := previewMask(r.Context(), request)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_ = png.Encode(w, pic)
}

func artifactPath(j job, index int) (string, error) {
	if index < 0 || index >= len(j.Artifacts) {
		return "", errors.New("artifact not found")
	}
	return trustedArtifact(j.Directory, j.Artifacts[index].Path)
}

func (a *application) handleOpen(w http.ResponseWriter, r *http.Request, j job) {
	var request struct {
		Artifact *int `json:"artifact"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	path := j.Directory
	if request.Artifact != nil {
		current, release, err := a.acquirePublishedArtifacts(j.ID)
		if err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		defer release()
		path, err = artifactPath(current, *request.Artifact)
		if err != nil {
			writeError(w, http.StatusNotFound, err)
			return
		}
	}
	if err := openTarget(path); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": path})
}

func (a *application) handleArtifact(w http.ResponseWriter, r *http.Request, j job) {
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid artifact index"))
		return
	}
	path, err := artifactPath(j, index)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeError(w, http.StatusBadRequest, errors.New("open the project folder to access this directory"))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": info.Name()}))
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
}

func (a *application) handlePreview(w http.ResponseWriter, r *http.Request, j job) {
	index, err := strconv.Atoi(r.URL.Query().Get("artifact"))
	if err != nil {
		writeError(w, http.StatusBadRequest, errors.New("choose a PLY artifact"))
		return
	}
	path, err := artifactPath(j, index)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if !strings.EqualFold(filepath.Ext(path), ".ply") {
		writeError(w, http.StatusUnsupportedMediaType, errors.New("the local preview supports PLY files"))
		return
	}
	select {
	case a.measure <- struct{}{}:
		defer func() { <-a.measure }()
	default:
		writeError(w, http.StatusConflict, errors.New("another preview or measurement is in progress"))
		return
	}
	result, err := readPreview(r.Context(), path)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (a *application) handleMeasure(w http.ResponseWriter, r *http.Request, j job) {
	var request struct {
		MeasurementRequest
		Artifact *int `json:"artifact"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	if j.Config.Workflow != "object" {
		writeError(w, http.StatusConflict, errors.New("measurements need an idle close-range project"))
		return
	}
	select {
	case a.measure <- struct{}{}:
		defer func() { <-a.measure }()
	default:
		writeError(w, http.StatusConflict, errors.New("another preview or measurement is in progress"))
		return
	}
	path := request.MeshPath
	var err error
	if request.Artifact != nil {
		path, err = artifactPath(j, *request.Artifact)
	} else {
		path, err = existingPath(path, false)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("mesh: %w", err))
		return
	}
	request.MeshPath = path
	id, err := randomID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	dir := filepath.Join(j.Directory, "measurements")
	if err := os.MkdirAll(dir, 0755); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	request.OutputMeshPath = filepath.Join(dir, "mesh-mm-"+id[:8]+".ply")
	reportPath := filepath.Join(dir, "measurement-"+id[:8]+".json")
	csvPath := filepath.Join(dir, "measurement-"+id[:8]+".csv")
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(request.OutputMeshPath)
			_ = os.Remove(reportPath)
			_ = os.Remove(csvPath)
		}
	}()
	result, err := MeasureMesh(r.Context(), request.MeasurementRequest)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err)
		return
	}
	if err := writeJSONFile(reportPath, struct {
		Created time.Time          `json:"createdAt"`
		Source  MeasurementRequest `json:"input"`
		Result  MeasurementResult  `json:"result"`
	}{time.Now(), request.MeasurementRequest, result}); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := writeMeasurementCSV(csvPath, result); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	a.mu.Lock()
	saved := a.jobs[j.ID]
	saved.Measurements = append(append([]MeasurementResult{}, saved.Measurements...), result)
	items := []ReconstructionArtifact{
		{Name: "Measurement report", Path: reportPath, Kind: "report"},
		{Name: "Spreadsheet export", Path: csvPath, Kind: "report"},
		{Name: "Calibrated mesh (mm)", Path: request.OutputMeshPath, Kind: "mesh"},
	}
	saved.Artifacts = mergeArtifacts(saved.Artifacts, usableArtifacts(j.Directory, items))
	if err = a.persist(saved); err == nil {
		a.jobs[j.ID] = saved
	}
	a.mu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	committed = true
	writeJSON(w, http.StatusOK, result)
}

func writeMeasurementCSV(path string, r MeasurementResult) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	format := func(value float64) string { return strconv.FormatFloat(value, 'g', -1, 64) }
	optional := func(value *float64) string {
		if value == nil {
			return ""
		}
		return format(*value)
	}
	writer := csv.NewWriter(file)
	err = writer.WriteAll([][]string{
		{"mm_per_model_unit", "scale_rmse_mm", "scale_max_error_mm", "scale_tolerance_mm", "scale_passed", "area_cm2",
			"mesh_volume_cm3", "lance_volume_cm3", "bulk_volume_cm3", "corrected_bulk_volume_cm3", "solid_volume_cm3", "porosity_percent"},
		{format(r.MMPerUnit), format(r.ScaleRMSEMM), format(r.ScaleMaxErrorMM), format(r.ScaleToleranceMM),
			strconv.FormatBool(r.ScalePassed), format(r.AreaCM2), format(r.VolumeCM3), optional(r.LanceVolumeCM3),
			format(r.BulkVolumeCM3), optional(r.CorrectedBulkVolumeCM3), optional(r.SolidVolumeCM3), optional(r.PorosityPercent)},
	})
	closeErr := file.Close()
	if err != nil {
		return err
	}
	return closeErr
}
