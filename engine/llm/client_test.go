package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestResponseFormatFallbackIsRemembered(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		var in wireRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		if in.Stream || in.Model != "fast-test" || in.MaxTokens != 800 || in.Temperature != 0 {
			t.Errorf("routing request: %+v", in)
		}
		if n == 1 {
			if in.Format == nil {
				t.Error("missing initial format")
			}
			w.WriteHeader(400)
			_, _ = fmt.Fprint(w, "unknown parameter response_format")
			return
		}
		if in.Format != nil {
			t.Error("format was not removed")
		}
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"route\":\"new_app\"}"}}]}`)
	}))
	defer server.Close()
	conf := Config{BaseURL: server.URL + "/v1", APIKey: "test-key", Models: Models{"fast-test", "strong-test"}}
	for i := 0; i < 2; i++ {
		client, err := NewOpenAI(conf)
		if err != nil {
			t.Fatal(err)
		}
		out, err := client.Complete(context.Background(), Req{Kind: Routing, Schema: map[string]any{"type": "object"}})
		if err != nil || out != `{"route":"new_app"}` {
			t.Fatalf("%q, %v", out, err)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("requests %d", calls.Load())
	}
}

func TestStreamSSEAndFallback(t *testing.T) {
	for _, mode := range []string{"sse", "complete", "unsupported"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				var in wireRequest
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Error(err)
				}
				if in.Model != "strong-test" || in.MaxTokens != 24000 || in.Temperature != 0.2 {
					t.Errorf("coding request: %+v", in)
				}
				if mode == "unsupported" && n == 1 {
					if !in.Stream {
						t.Error("initial stream was disabled")
					}
					w.WriteHeader(400)
					_, _ = fmt.Fprint(w, "stream not supported")
					return
				}
				if mode == "sse" {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"第一段"}}]}`+"\n\n")
					_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"第二段"}}]}`+"\n\n")
					_, _ = fmt.Fprintln(w, "data: [DONE]")
					return
				}
				if mode == "unsupported" && in.Stream {
					t.Error("fallback kept stream option")
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"第一段第二段"}}]}`)
			}))
			defer server.Close()
			client, err := NewOpenAI(Config{BaseURL: server.URL + "/v1", APIKey: "test-key", Models: Models{"fast-test", "strong-test"}})
			if err != nil {
				t.Fatal(err)
			}
			var chunks []string
			raw, err := client.Stream(context.Background(), Req{Kind: Coding}, func(chunk string) { chunks = append(chunks, chunk) })
			want := []string{"第一段第二段"}
			if mode == "sse" {
				want = []string{"第一段", "第二段"}
			}
			if err != nil || raw != "第一段第二段" || !reflect.DeepEqual(chunks, want) {
				t.Fatalf("%q, %q, %v", raw, chunks, err)
			}
		})
	}
}

func TestModelSelectionAndPlanningBudget(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in wireRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		if in.Model != "gpt-6.2-sol" || in.MaxTokens != 8000 || in.Temperature != 0.2 || in.Stream {
			t.Errorf("planning request: %+v", in)
		}
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"{}"}}]}`)
	}))
	defer server.Close()
	client, err := NewOpenAI(Config{
		BaseURL: server.URL + "/v1", APIKey: "test-key",
		Models: Models{Fast: "gpt-6.1-terra", Strong: "gpt-6.2-sol"},
	})
	if err != nil {
		t.Fatal(err)
	}
	fake := NewFake()
	for _, kind := range []Kind{Routing, Planning, Coding, Summarizing, Answering} {
		want, wantFake := "gpt-6.1-terra", "fake-fast"
		if kind == Planning || kind == Coding {
			want, wantFake = "gpt-6.2-sol", "fake-strong"
		}
		if got := ModelFor(client, kind); got != want {
			t.Errorf("ModelFor(%s) = %q, want %q", kind, got, want)
		}
		if got := ModelFor(fake, kind); got != wantFake {
			t.Errorf("fake ModelFor(%s) = %q, want %q", kind, got, wantFake)
		}
	}
	if _, err := client.Complete(context.Background(), Req{Kind: Planning}); err != nil {
		t.Fatal(err)
	}
	if parameters(Planning).timeout != 120*time.Second || parameters(Coding).timeout != 15*time.Minute {
		t.Fatal("unexpected planning or coding timeout budget")
	}
}

type captureClient struct {
	Client
	requests []Req
}

func (c *captureClient) Complete(ctx context.Context, req Req) (string, error) {
	req.Messages = append([]Message{}, req.Messages...)
	c.requests = append(c.requests, req)
	return c.Client.Complete(ctx, req)
}

func TestStructuredFeedsBackInvalidJSON(t *testing.T) {
	client := &captureClient{Client: NewFake(FakeReply{Text: `{"unexpected":1}`}, FakeReply{Text: "```json\n{\"answer\":\"有效\"}\n```"})}
	var retries int
	type output struct {
		Answer string `json:"answer"`
	}
	schema := map[string]any{"type": "object", "required": []string{"answer"}, "properties": map[string]any{"answer": map[string]any{"type": "string"}}}
	out, err := Structured(context.Background(), client, Req{Kind: Routing, Schema: schema}, func(o output) error {
		if o.Answer == "" {
			return fmt.Errorf("answer required")
		}
		return nil
	}, func(error) { retries++ })
	if err != nil || out.Answer != "有效" || retries != 1 || len(client.requests) != 2 {
		t.Fatalf("%+v, retries=%d, err=%v", out, retries, err)
	}
	messages := client.requests[1].Messages
	if messages[0].Role != "assistant" || messages[0].Content != `{"unexpected":1}` ||
		messages[1].Role != "user" || !strings.Contains(messages[1].Content, "上次输出不合格") {
		t.Fatalf("feedback messages %+v", messages)
	}
}

func TestStructuredFeedsBackSchemaLeafErrors(t *testing.T) {
	const invalid = `{"ui":{"layout":5},"features":[{"id":false}]}`
	const valid = `{"ui":{"layout":"单列"},"features":[{"id":"F1"}]}`
	var schema map[string]any
	if err := json.Unmarshal([]byte(`{
		"type":"object",
		"properties":{
			"ui":{"type":"object","properties":{"layout":{"type":"string"}}},
			"features":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"}}}}
		}
	}`), &schema); err != nil {
		t.Fatal(err)
	}
	client := &captureClient{Client: NewFake(FakeReply{Text: invalid}, FakeReply{Text: valid})}
	_, err := Structured(context.Background(), client, Req{Schema: schema}, func(map[string]any) error { return nil }, nil)
	if err != nil || len(client.requests) != 2 {
		t.Fatalf("requests=%d err=%v", len(client.requests), err)
	}
	feedback := client.requests[1].Messages[1].Content
	for _, want := range []string{"/ui/layout: expected string, but got number", "/features/0/id: expected string, but got boolean"} {
		if !strings.Contains(feedback, want) {
			t.Errorf("retry message missing %q: %s", want, feedback)
		}
	}
}

func TestRateLimitRetriesAfterTwoSeconds(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(429)
			return
		}
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"完成"}}]}`)
	}))
	defer server.Close()
	client, err := NewOpenAI(Config{BaseURL: server.URL + "/v1", APIKey: "test-key", Models: Models{"fast-test", "strong-test"}})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	out, err := client.Complete(context.Background(), Req{Kind: Planning, Timeout: 600 * time.Millisecond})
	if err != nil || out != "完成" || calls.Load() != 2 || time.Since(start) < 2*time.Second {
		t.Fatalf("%q, requests=%d, elapsed=%v, err=%v", out, calls.Load(), time.Since(start), err)
	}
}

func TestStreamResetGetsFreshDeadlineAndResumeMessages(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in wireRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 1 {
			_, _ = fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"interrupted"}}]}`)
			return
		}
		if got := in.Messages[len(in.Messages)-1].Content; got != "remaining files only" {
			t.Errorf("missing resume message: %q", got)
		}
		_, _ = fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"resumed"}}]}`)
		_, _ = fmt.Fprintln(w, "data: [DONE]")
	}))
	defer server.Close()
	client := testOpenAI(t, server)
	var chunks []string
	resets := 0
	req := Req{Kind: Coding, Timeout: 600 * time.Millisecond, Messages: []Message{{Role: "user", Content: "generate"}},
		ResetStream: func(err error) {
			resets++
			if !errors.Is(err, io.ErrUnexpectedEOF) || !reflect.DeepEqual(chunks, []string{"interrupted"}) {
				t.Fatalf("reset reason=%v chunks=%v", err, chunks)
			}
		},
		ResumeStream: func() []Message { return []Message{{Role: "user", Content: "remaining files only"}} },
	}
	got, err := client.Stream(context.Background(), req, func(delta string) { chunks = append(chunks, delta) })
	if err != nil || got != "resumed" || calls.Load() != 2 || resets != 1 || !reflect.DeepEqual(chunks, []string{"interrupted", "resumed"}) {
		t.Fatalf("got=%q err=%v calls=%d resets=%d chunks=%v", got, err, calls.Load(), resets, chunks)
	}
}

func TestStreamIdleClosesResponse(t *testing.T) {
	for _, firstFrame := range []bool{false, true} {
		t.Run(fmt.Sprintf("first-frame=%t", firstFrame), func(t *testing.T) {
			handlerDone := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(handlerDone)
				w.Header().Set("Content-Type", "text/event-stream")
				if firstFrame {
					_, _ = fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"partial"}}]}`)
				}
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}))
			defer server.Close()
			client := testOpenAI(t, server)
			client.idleTimeout = 80 * time.Millisecond
			out, err := client.Stream(context.Background(), Req{Kind: Coding, Timeout: time.Second}, nil)
			if !errors.Is(err, ErrStreamIdle) || (firstFrame && out != "partial") {
				t.Fatalf("got %q, %v", out, err)
			}
			select {
			case <-handlerDone:
			case <-time.After(time.Second):
				t.Fatal("server connection remained open after idle timeout")
			}
		})
	}
}

func TestParentCancellationStopsBackoffAndStream(t *testing.T) {
	t.Run("backoff", func(t *testing.T) {
		var calls atomic.Int32
		responded := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			w.(http.Flusher).Flush()
			if calls.Add(1) == 1 {
				close(responded)
			}
		}))
		defer server.Close()
		client := testOpenAI(t, server)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		finished := make(chan error, 1)
		go func() { _, err := client.Complete(ctx, Req{Kind: Planning}); finished <- err }()
		<-responded
		// Let the first request finish before canceling the retry timer.
		time.Sleep(30 * time.Millisecond)
		cancel()
		assertCanceled(t, finished)
		if calls.Load() != 1 {
			t.Fatalf("unexpected retry, calls=%d", calls.Load())
		}
	})
	t.Run("stream", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"partial"}}]}`)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}))
		defer server.Close()
		client := testOpenAI(t, server)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		finished := make(chan error, 1)
		go func() {
			_, err := client.Stream(ctx, Req{Kind: Coding}, func(string) { cancel() })
			finished <- err
		}()
		assertCanceled(t, finished)
	})
}

func assertCanceled(t *testing.T, finished <-chan error) {
	t.Helper()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want canceled, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("parent cancellation did not stop the call")
	}
}

func TestWireJSONPreservesSourceCharacters(t *testing.T) {
	const source = `const state = useState<Category | "all">("all"); const visible = a && b;`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		for _, escape := range []string{`\u003c`, `\u003e`, `\u0026`} {
			if strings.Contains(string(body), escape) {
				t.Errorf("wire JSON contains %s: %s", escape, body)
			}
		}
		var in wireRequest
		if err := json.Unmarshal(body, &in); err != nil || len(in.Messages) != 1 || in.Messages[0].Content != source {
			t.Errorf("messages %+v, err=%v", in.Messages, err)
		}
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"{}"}}]}`)
	}))
	defer server.Close()
	_, err := testOpenAI(t, server).Complete(context.Background(), Req{Messages: []Message{{Role: "user", Content: source}}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestStreamLengthLimitReturnsPartialOutput(t *testing.T) {
	const frame = "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"},\"finish_reason\":\"length\"}]}\n"
	got, _, err := readSSE(strings.NewReader(frame+"data: [DONE]\n"), nil, func() {})
	if got != "partial" || !errors.Is(err, ErrStreamTruncated) {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestStreamActiveChunksOutliveIdleTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		for i := 0; i < 6; i++ {
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"%d\"}}]}\n\n", i)
			flusher.Flush()
			time.Sleep(35 * time.Millisecond)
		}
		_, _ = fmt.Fprintln(w, "data: [DONE]")
		flusher.Flush()
	}))
	defer server.Close()
	client := testOpenAI(t, server)
	client.idleTimeout = 80 * time.Millisecond
	got, err := client.Stream(context.Background(), Req{Kind: Coding, Timeout: 2 * time.Second}, nil)
	if err != nil || got != "012345" {
		t.Fatalf("active stream killed unexpectedly: got=%q err=%v", got, err)
	}
}

func testOpenAI(t *testing.T, server *httptest.Server) *openaiClient {
	t.Helper()
	client, err := NewOpenAI(Config{BaseURL: server.URL + "/v1", APIKey: "test-key", Models: Models{"fast-test", "strong-test"}})
	if err != nil {
		t.Fatal(err)
	}
	return client.(*openaiClient)
}
