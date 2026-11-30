package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"appkitchen/engine"
	"appkitchen/platform/runner"
	"appkitchen/store/sqlitestore"
)

func (p *platform) listProjects(w http.ResponseWriter, r *http.Request) {
	who, _ := p.actor(r)
	q := r.URL.Query()
	published := q.Get("scope") == "published" || q.Get("published") == "true"
	if who == "" && !published {
		if p.hasSessionCookie(r) {
			send(w, http.StatusUnauthorized, map[string]string{"error": "登录状态已失效，请重新登录", "code": "unauthorized"})
			return
		}
		failure(w, 403, "缺少 X-Owner")
		return
	}
	projects, err := p.Store.ListProjects(who, published)
	platformResponse(w, 200, map[string]any{"projects": projects}, err)
}

type nameInput struct {
	Name string `json:"name"`
}

func (p *platform) createProject(w http.ResponseWriter, r *http.Request) {
	who, viaCookie := p.actor(r)
	if who == "" && p.hasSessionCookie(r) {
		send(w, http.StatusUnauthorized, map[string]string{"error": "登录状态已失效，请重新登录", "code": "unauthorized"})
		return
	}
	if !p.checkCSRF(w, r, viaCookie) {
		return
	}
	if who == "" {
		failure(w, 403, "缺少 X-Owner")
		return
	}
	var in struct {
		nameInput
		Engine json.RawMessage `json:"engine"`
	}
	if !object(w, r, &in, true) {
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "未命名项目"
	}
	projectEngine := engine.EngineVanilla
	if p.Compiler != nil {
		projectEngine = engine.EngineReact
	}
	if len(in.Engine) > 0 {
		if err := json.Unmarshal(in.Engine, &projectEngine); err != nil || string(in.Engine) == "null" || !engine.ValidEngine(projectEngine) {
			failure(w, 400, engine.ErrInvalidEngine.Error())
			return
		}
	}
	if projectEngine == engine.EngineReact && p.Compiler == nil {
		compilerUnavailable(w)
		return
	}
	id, err := p.Store.CreateProjectWithEngine(who, name, projectEngine)
	p.projectResult(w, 201, id, err)
}

func (p *platform) projectResult(w http.ResponseWriter, status int, id string, err error) {
	if err != nil {
		platformResponse(w, status, nil, err)
		return
	}
	project, err := p.Store.Project(id)
	platformResponse(w, status, map[string]any{"project": project.ProjectSummary}, err)
}

func (p *platform) detail(w http.ResponseWriter, r *http.Request, project sqlitestore.Project) {
	state, err := p.Store.LoadState(project.ID)
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	versions, err := p.Store.Versions(project.ID)
	var active *runner.ActiveRun
	if p.Runner != nil {
		active = p.Runner.Active(project.ID)
	}
	platformResponse(w, 200, map[string]any{
		"project": project.ProjectSummary, "state": slimState(state), "versions": versions, "active_run": active,
	}, err)
}

// omitted shadows a promoted engine.Version field so it is left out of JSON.
type omitted *struct{}

// versionMeta omits source payloads and the spec already included in state.spec.
type versionMeta struct {
	engine.Version
	Code  omitted `json:"code,omitempty"`
	Files omitted `json:"files,omitempty"`
	Spec  omitted `json:"spec,omitempty"`
}

type stateMeta struct {
	engine.ProjectState
	Current *versionMeta `json:"current"`
}

func slimState(state engine.ProjectState) stateMeta {
	slim := stateMeta{ProjectState: state}
	if state.Current != nil {
		slim.Current = &versionMeta{Version: *state.Current}
	}
	return slim
}

func (p *platform) rename(w http.ResponseWriter, r *http.Request, project sqlitestore.Project) {
	var in nameInput
	if !object(w, r, &in, false) {
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		failure(w, 400, "项目名称不能为空")
		return
	}
	p.projectResult(w, 200, project.ID, p.Store.RenameProject(project.ID, name))
}

func (p *platform) deleteProject(w http.ResponseWriter, r *http.Request) {
	who, viaCookie := p.actor(r)
	if who == "" && p.hasSessionCookie(r) {
		send(w, http.StatusUnauthorized, map[string]string{"error": "登录状态已失效，请重新登录", "code": "unauthorized"})
		return
	}
	if !p.checkCSRF(w, r, viaCookie) {
		return
	}
	id := r.PathValue("id")
	err := p.changeNamespace(id, who, func() error {
		return p.whileIdle(id, func() error {
			if p.Runner != nil {
				p.Runner.CancelPlanVisuals(id)
			}
			return p.Store.DeleteProject(id)
		})
	})
	if err == nil {
		if p.Runner != nil {
			p.Runner.CancelPlanVisualsAndWait(id)
		}
		if p.ConceptImagesDir != "" {
			if rmErr := runner.RemoveProjectVisuals(p.ConceptImagesDir, id); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				slog.Warn("删除项目概念图目录失败", "project_id", id, "error", rmErr)
			}
		}
	}
	platformResponse(w, 200, okResponse, err)
}

func (p *platform) clone(w http.ResponseWriter, r *http.Request) {
	who, viaCookie := p.actor(r)
	if who == "" && p.hasSessionCookie(r) {
		send(w, http.StatusUnauthorized, map[string]string{"error": "登录状态已失效，请重新登录", "code": "unauthorized"})
		return
	}
	if !p.checkCSRF(w, r, viaCookie) {
		return
	}
	if who == "" {
		failure(w, 403, "缺少 X-Owner")
		return
	}
	var in nameInput
	if !object(w, r, &in, true) {
		return
	}
	id, err := p.Store.CloneProject(r.PathValue("id"), who, strings.TrimSpace(in.Name))
	p.projectResult(w, 201, id, err)
}

func (p *platform) whileIdle(projectID string, mutate func() error) error {
	if p.Runner != nil {
		return p.Runner.WhileIdle(projectID, mutate)
	}
	return mutate()
}

// publication publishes or unpublishes. Publish snapshots the version and publication revision,
// builds outside every lock, then pins the artifact and moves the pointer in one transaction
// that fails if the revision moved meanwhile (for example an unpublish during a slow build).
func (p *platform) publication(w http.ResponseWriter, r *http.Request) {
	who, viaCookie := p.actor(r)
	if who == "" && p.hasSessionCookie(r) {
		send(w, http.StatusUnauthorized, map[string]string{"error": "登录状态已失效，请重新登录", "code": "unauthorized"})
		return
	}
	if !p.checkCSRF(w, r, viaCookie) {
		return
	}
	id := r.PathValue("id")
	if r.Method == http.MethodDelete {
		err := p.changeNamespace(id, who, func() error { return p.Store.Unpublish(id) })
		platformResponse(w, 200, okResponse, err)
		return
	}
	var in struct {
		Version     *int   `json:"version_n"`
		IncludeSeed bool   `json:"include_seed"`
		Slug        string `json:"slug"`
	}
	if !object(w, r, &in, true) {
		return
	}
	n := 0
	if in.Version != nil {
		n = *in.Version
		if n < 1 {
			failure(w, 400, "版本号必须为正整数")
			return
		}
	}
	project, err := p.ownedProject(id, who)
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	customSlug := strings.TrimSpace(in.Slug)
	if customSlug != "" {
		if err := sqlitestore.ValidateSlug(customSlug); err != nil {
			failure(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if project.Engine == engine.EngineReact && p.Compiler == nil {
		// Never publish the stored dev bundle in place of a production build.
		compilerUnavailable(w)
		return
	}
	src, err := p.Store.PublicationSource(id, n)
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	artifact, err := p.publishArtifact(r.Context(), src.Engine, src.VersionSource)
	if err != nil {
		var failed *buildError
		switch {
		case errors.Is(err, errCompilerUnavailable):
			compilerUnavailable(w)
		case errors.As(err, &failed):
			slog.Warn("publish compilation failed", "project_id", id, "version", src.N, "error", err)
			failure(w, 500, "发布编译失败: "+failed.Error())
		default:
			platformResponse(w, 200, nil, err)
		}
		return
	}
	var slug string
	err = p.changeNamespace(id, who, func() error {
		var err error
		slug, err = p.Store.CommitPublicationWithOptions(id, src.N, src.Revision, artifact, in.IncludeSeed, customSlug)
		return err
	})
	switch {
	case errors.Is(err, sqlitestore.ErrSlugInvalid):
		failure(w, http.StatusBadRequest, err.Error())
		return
	case errors.Is(err, sqlitestore.ErrSlugTaken):
		send(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": "slug_taken"})
		return
	case errors.Is(err, sqlitestore.ErrPublicationConflict):
		send(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": "publication_conflict"})
		return
	}
	if err == nil {
		artifact.Pinned = true
		p.cache.Remember(artifact)
	}
	appURL := "/app/" + slug
	if p.PublicBaseURL != "" {
		appURL = p.PublicBaseURL + appURL
	}
	platformResponse(w, 200, map[string]any{"publish_slug": slug, "version_n": src.N, "url": appURL}, err)
}

func compilerUnavailable(w http.ResponseWriter) {
	send(w, http.StatusServiceUnavailable, map[string]string{
		"error": "React 编译器不可用，请检查服务端 runtime 目录", "code": "compiler_unavailable",
	})
}

func (p *platform) changeNamespace(id, who string, change func() error) error {
	p.namespaces.Lock()
	defer p.namespaces.Unlock()
	if _, err := p.ownedProject(id, who); err != nil {
		return err
	}
	return change()
}

func (p *platform) requireRunner(w http.ResponseWriter) bool {
	if p.Runner == nil {
		platformResponse(w, 503, nil, runner.ErrClosed)
		return false
	}
	return true
}

func (p *platform) restore(w http.ResponseWriter, r *http.Request, project sqlitestore.Project) {
	n, ok := versionNumber(w, r)
	if !ok {
		return
	}
	var restored int
	err := p.whileIdle(project.ID, func() error {
		var err error
		restored, err = p.Store.RestoreVersion(project.ID, n)
		return err
	})
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	versions, err := p.Store.Versions(project.ID)
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	for _, v := range versions {
		if v.N == restored {
			send(w, 200, map[string]any{"version": v})
			return
		}
	}
	platformResponse(w, 200, nil, errors.New("找不到已恢复的版本"))
}
