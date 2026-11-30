package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestExpiredPreviewDocTicket(t *testing.T) {
	p := &platform{}
	ticket := p.mintDocTicket(docTicketClaims{"project", 1, time.Now().Add(-time.Minute).Unix()})
	r := httptest.NewRequest(http.MethodGet, "/api/projects/project/versions/1/doc?ticket="+ticket, nil)
	r.SetPathValue("id", "project")
	r.SetPathValue("n", "1")
	w := httptest.NewRecorder()
	p.doc(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expired ticket: got %d, want 403", w.Code)
	}
}
