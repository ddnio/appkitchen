package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"appkitchen/engine"
)

func isLiveDBWrite(r *http.Request) bool {
	if !isMutatingMethod(r.Method) {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/db/"), "/")
	if len(parts) == 3 && parts[2] == "_query" {
		return false
	}
	return true
}

func (p *platform) appDB(w http.ResponseWriter, r *http.Request) {
	who, viaCookie := p.actor(r)
	if !p.checkCSRF(w, r, viaCookie) {
		return
	}
	serveScopedDB(p.DB, w, r, func(app string, operation func() error) error {
		p.namespaces.RLock()
		defer p.namespaces.RUnlock()
		switch {
		case strings.HasPrefix(app, "dev_"):
			if _, err := p.ownedProject(strings.TrimPrefix(app, "dev_"), who); err != nil {
				return err
			}
		case strings.HasPrefix(app, "live_"):
			if _, err := p.Store.PublishedProject(strings.TrimPrefix(app, "live_")); err != nil {
				return err
			}
			if isLiveDBWrite(r) && p.liveWriteLimiter != nil && !p.liveWriteLimiter.allow(p.clientIP(r), time.Now()) {
				return errLiveRateLimited
			}
		default:
			return engine.ErrNotFound
		}
		return operation()
	})
}

var (
	errDataEnv    = errors.New("env 必须为 dev 或 live")
	errDataRecord = errors.New("集合名或记录路径不合法")
	errDataLive   = errors.New("项目尚未发布")
)

func (p *platform) data(w http.ResponseWriter, r *http.Request) {
	who, viaCookie := p.actor(r)
	if who == "" && p.hasSessionCookie(r) {
		send(w, http.StatusUnauthorized, map[string]string{"error": "登录状态已失效，请重新登录", "code": "unauthorized"})
		return
	}
	if !p.checkCSRF(w, r, viaCookie) {
		return
	}
	result, err := p.projectData(r, who)
	switch {
	case errors.Is(err, errDataEnv), errors.Is(err, errDataRecord):
		failure(w, 400, err.Error())
	case errors.Is(err, errDataLive):
		failure(w, 404, err.Error())
	default:
		platformResponse(w, 200, result, err)
	}
}

func (p *platform) projectData(r *http.Request, who string) (any, error) {
	env := r.URL.Query().Get("env")
	if env == "" {
		env = "dev"
	}
	p.namespaces.RLock()
	defer p.namespaces.RUnlock()
	project, err := p.ownedProject(r.PathValue("id"), who)
	if err != nil {
		return nil, err
	}
	var app string
	switch env {
	case "dev":
		app = "dev_" + project.ID
	case "live":
		if project.PublishSlug == "" {
			return nil, errDataLive
		}
		app = "live_" + project.PublishSlug
	default:
		return nil, errDataEnv
	}

	if r.Method == http.MethodDelete {
		coll, rid := r.PathValue("coll"), r.PathValue("rid")
		if coll == "" {
			deleted, err := p.Store.ClearSeedData(app)
			return map[string]int{"deleted": deleted}, err
		}
		if !engine.ValidCollectionName(coll) || !engine.ValidRecordID(rid) {
			return nil, errDataRecord
		}
		return okResponse, p.DB.Remove(app, coll, rid)
	}
	names, err := p.Store.Collections(app)
	if err != nil {
		return nil, err
	}
	collections := make(map[string][]engine.Record, len(names))
	for _, coll := range names {
		items, err := p.Store.ListWithOrigin(app, coll)
		if err != nil {
			return nil, err
		}
		collections[coll] = items
	}
	return map[string]any{"env": env, "app_id": app, "collections": collections}, nil
}
