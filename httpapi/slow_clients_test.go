package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/engine/orchestrator"
)

type blockingResponse struct {
	*httptest.ResponseRecorder
	started chan struct{}
	release chan struct{}
}

func (w *blockingResponse) Write(p []byte) (int, error) {
	close(w.started)
	<-w.release
	return w.ResponseRecorder.Write(p)
}

func TestNamespaceOperationsDoNotHoldLocksWhileWritingResponses(t *testing.T) {
	for _, route := range []string{"db", "project-data", "publish", "unpublish", "delete"} {
		t.Run(route, func(t *testing.T) {
			api := newTestAPI(t, nil)
			id, err := api.db.CreateOwnedProject("alice", "slow client")
			noError(t, err)
			_, err = api.db.SaveVersion(id, engine.Version{Code: "<html></html>"})
			noError(t, err)
			path := "/api/projects/" + id
			slug, _, err := api.db.Publish(id, 1)
			noError(t, err)
			live := "/api/db/live_" + slug + "/items"
			method, slowPath := http.MethodGet, live
			switch route {
			case "project-data":
				slowPath = path + "/data?env=live"
			case "publish":
				method, slowPath = http.MethodPost, path+"/publish"
			case "unpublish":
				method, slowPath = http.MethodDelete, path+"/publish"
			case "delete":
				method, slowPath = http.MethodDelete, path
			}
			writer := &blockingResponse{httptest.NewRecorder(), make(chan struct{}), make(chan struct{})}
			req := httptest.NewRequest(method, slowPath, strings.NewReader("{}"))
			req.Header.Set("X-Owner", "alice")
			done := make(chan struct{})
			go func() {
				defer close(done)
				api.h.ServeHTTP(writer, req)
			}()
			defer func() {
				close(writer.release)
				<-done
			}()

			select {
			case <-writer.started:
			case <-time.After(3 * time.Second):
				t.Fatal("slow response did not start")
			}

			// Reads use the shared lock. Publication needs the exclusive lock.
			method, next, want := http.MethodGet, live, http.StatusOK
			switch route {
			case "db", "project-data":
				method, next = http.MethodDelete, path+"/publish"
			case "unpublish", "delete":
				want = http.StatusNotFound
			}
			nextReq := httptest.NewRequest(method, next, nil)
			nextReq.Header.Set("X-Owner", "alice")
			fast := make(chan int, 1)
			go func() {
				w := httptest.NewRecorder()
				api.h.ServeHTTP(w, nextReq)
				fast <- w.Code
			}()
			select {
			case code := <-fast:
				if code != want {
					t.Fatalf("concurrent response status %d, want %d", code, want)
				}
			case <-time.After(500 * time.Millisecond):
				t.Fatal("slow response blocked an independent namespace operation")
			}
		})
	}
}

type deadlineResponse struct {
	*httptest.ResponseRecorder
	t          *testing.T
	cancel     context.CancelFunc
	deadline   time.Time
	writeError error
	writes     int
	flushes    int
}

func (w *deadlineResponse) SetWriteDeadline(deadline time.Time) error {
	w.deadline = deadline
	return nil
}

func (w *deadlineResponse) checkDeadline() {
	w.t.Helper()
	if remaining := time.Until(w.deadline); remaining < 9*time.Second || remaining > 10*time.Second {
		w.t.Errorf("missing or incorrect write deadline: %v remaining", remaining)
	}
}

func (w *deadlineResponse) Write(p []byte) (int, error) {
	w.checkDeadline()
	w.writes++
	if w.writeError != nil {
		return 0, w.writeError
	}
	return w.ResponseRecorder.Write(p)
}

func (w *deadlineResponse) FlushError() error {
	w.checkDeadline()
	w.flushes++
	w.cancel()
	return nil
}

func TestSSEDeadlinesCoverWritesAndFlushes(t *testing.T) {
	for _, tc := range []struct {
		name       string
		writeError error
	}{
		{name: "flush clears deadline"},
		{name: "timed out writer returns", writeError: os.ErrDeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestAPI(t, testBuilder(func(context.Context, orchestrator.RunInput) (orchestrator.RunResult, error) {
				return orchestrator.RunResult{}, nil
			}))
			id, err := api.db.CreateOwnedProject("alice", "SSE writer")
			noError(t, err)
			_, err = api.db.AppendEvent(events.Event{ProjectID: id, Type: events.Custom})
			noError(t, err)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			req := httptest.NewRequest("GET", "/api/projects/"+id+"/events?owner=alice", nil).WithContext(ctx)
			w := &deadlineResponse{ResponseRecorder: httptest.NewRecorder(), t: t, cancel: cancel, writeError: tc.writeError}
			api.h.ServeHTTP(w, req)
			if w.Code != 200 || w.writes != 1 {
				t.Fatalf("status %d writes %d", w.Code, w.writes)
			}
			if tc.writeError == nil && (w.flushes != 1 || !w.deadline.IsZero()) {
				t.Fatalf("flushes %d, deadline %v", w.flushes, w.deadline)
			}
			if tc.writeError != nil && (w.flushes != 0 || ctx.Err() != nil) {
				t.Fatalf("timed-out write did not end the stream promptly: flushes %d, context %v", w.flushes, ctx.Err())
			}
		})
	}
}
