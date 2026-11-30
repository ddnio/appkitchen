package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"appkitchen/engine"
	"appkitchen/harness"
	"appkitchen/store/sqlitestore"
)

func versionNumber(w http.ResponseWriter, r *http.Request) (int, bool) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 {
		failure(w, 400, "版本号必须为正整数")
		return 0, false
	}
	return n, true
}

func (p *platform) getVersion(w http.ResponseWriter, r *http.Request, projectID string) (engine.Version, bool) {
	n, ok := versionNumber(w, r)
	if !ok {
		return engine.Version{}, false
	}
	v, err := p.Store.Version(projectID, n)
	if err != nil {
		platformResponse(w, 200, nil, err)
	}
	return v, err == nil
}

// versionDetail adds the viewports served by /screenshot?viewport=.
type versionDetail struct {
	engine.Version
	Screenshots []string `json:"screenshots"`
}

func (p *platform) version(w http.ResponseWriter, r *http.Request, project sqlitestore.Project) {
	v, ok := p.getVersion(w, r, project.ID)
	if !ok {
		return
	}
	viewports, err := p.Store.VersionScreenshots(project.ID, v.N)
	platformResponse(w, 200, map[string]any{"version": versionDetail{v, viewports}}, err)
}

func (p *platform) versionCode(w http.ResponseWriter, r *http.Request, project sqlitestore.Project) {
	if v, ok := p.getVersion(w, r, project.ID); ok {
		send(w, 200, struct {
			Engine    string            `json:"engine"`
			Code      string            `json:"code"`
			Files     map[string]string `json:"files,omitempty"`
			CompileMS *engine.CompileMS `json:"compile_ms,omitempty"`
		}{project.Engine, v.Code, v.Files, v.CompileMS})
	}
}

// versionFiles returns a version's source files without the compiled bundle.
// Vanilla versions have no files; their source is /code.
func (p *platform) versionFiles(w http.ResponseWriter, r *http.Request, project sqlitestore.Project) {
	if v, ok := p.getVersion(w, r, project.ID); ok {
		files := v.Files
		if files == nil {
			files = map[string]string{}
		}
		send(w, 200, map[string]any{"engine": project.Engine, "n": v.N, "files": files})
	}
}

// render is the JSON preview kept for older clients; new clients load /doc as an iframe src.
func (p *platform) render(w http.ResponseWriter, r *http.Request, project sqlitestore.Project) {
	n, ok := versionNumber(w, r)
	if !ok {
		return
	}
	src, err := p.Store.VersionSource(project.ID, n)
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	if src.Code != "" {
		html, line, col, length, err := harness.InjectFor(src.Code, project.Engine)
		platformResponse(w, 200, map[string]any{"html": html, "inject_line": line, "inject_col": col, "inject_len": length}, err)
		return
	}
	// React versions keep only files on disk; build (or reuse) the preview artifact.
	a, err := p.previewArtifact(r.Context(), project.Engine, src)
	var doc []byte
	if err == nil {
		doc, err = a.HTML()
	}
	if err != nil {
		var failed *buildError
		switch {
		case errors.Is(err, errCompilerUnavailable):
			compilerUnavailable(w)
		case errors.As(err, &failed):
			failure(w, http.StatusUnprocessableEntity, "预览编译失败: "+failed.Error())
		default:
			platformResponse(w, 200, nil, err)
		}
		return
	}
	html := string(doc)
	inserted := harness.Runtime()
	if project.Engine != engine.EngineReact {
		inserted = harness.Injection()
	}
	line, col, length, _ := injectionAt(html, inserted)
	send(w, 200, map[string]any{"html": html, "inject_line": line, "inject_col": col, "inject_len": length})
}

func (p *platform) screenshot(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if query.Has("owner") {
		failure(w, 403, "截图不接受 owner 查询参数")
		return
	}
	who, _ := p.actor(r)
	project, err := p.ownedProject(r.PathValue("id"), who)
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	n, ok := versionNumber(w, r)
	if !ok {
		return
	}
	viewport := query.Get("viewport")
	switch viewport {
	case "":
		viewport = sqlitestore.DesktopViewport
	case sqlitestore.DesktopViewport, "m375":
	default:
		failure(w, 400, "viewport 只能是 d1280 或 m375")
		return
	}
	if _, err := p.Store.VersionSource(project.ID, n); err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	png, err := p.Store.VersionScreenshot(project.ID, n, viewport)
	if errors.Is(err, engine.ErrNotFound) {
		failure(w, 404, "该版本没有截图")
		return
	}
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(png)
}
