package httpapi

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"appkitchen/store/sqlitestore"
)

var (
	conceptRunIDPattern = regexp.MustCompile(`^run_[a-f0-9]+$`)
	conceptIDPattern    = regexp.MustCompile(`^c[1-3]$`)
)

func (p *platform) conceptImage(w http.ResponseWriter, r *http.Request, project sqlitestore.Project) {
	if r.URL.Query().Has("owner") {
		failure(w, 403, "概念图不接受 owner 查询参数")
		return
	}
	runID := r.PathValue("runId")
	conceptID := r.PathValue("conceptId")
	if !conceptRunIDPattern.MatchString(runID) || !conceptIDPattern.MatchString(conceptID) ||
		project.ID == "" || strings.ContainsAny(project.ID, `/\`) || project.ID == "." || project.ID == ".." {
		failure(w, 400, "无效的概念图路径")
		return
	}
	imagesDir := strings.TrimSpace(p.ConceptImagesDir)
	if imagesDir == "" {
		failure(w, 404, "概念图不存在")
		return
	}
	var data []byte
	var err error
	for _, ext := range []string{".jpg", ".png"} {
		imgPath := filepath.Join(imagesDir, project.ID, runID, conceptID+ext)
		data, err = os.ReadFile(imgPath)
		if !errors.Is(err, os.ErrNotExist) {
			break
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		failure(w, 404, "概念图不存在")
		return
	}
	if err != nil {
		platformResponse(w, 500, nil, err)
		return
	}
	contentType := http.DetectContentType(data)
	if contentType != "image/png" && contentType != "image/jpeg" {
		failure(w, 500, "概念图格式无效")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
