package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestPricingTableDefaultsOverridesAndCredits(t *testing.T) {
	pt := DefaultPricingTable()

	if r := pt.RateFor("gpt-6.1-terra", false); r.InputPer1MUSD != 0.50 || r.OutputPer1MUSD != 2.00 {
		t.Fatalf("gpt-6.1-terra rate = %+v", r)
	}
	if r := pt.RateFor("gpt-6.2-sol", true); r.InputPer1MUSD != 2.50 || r.OutputPer1MUSD != 10.00 {
		t.Fatalf("gpt-6.2-sol rate = %+v", r)
	}
	for _, imgModel := range []string{"gpt-image-2.6-flare", "gpt-image-2.6-sunburst", "gpt-image-1.5", "gpt-image-1"} {
		if r := pt.RateFor(imgModel, false); r.ImagePerUnitUSD != 0.015 {
			t.Fatalf("%s rate = %+v", imgModel, r)
		}
	}
	// Prefix matching picks longest prefix ("gpt-4o-mini" before "gpt-4o").
	if r := pt.RateFor("gpt-4o-mini-2024-07-18", false); r.InputPer1MUSD != 0.15 || r.OutputPer1MUSD != 0.60 {
		t.Fatalf("gpt-4o-mini prefix rate = %+v", r)
	}
	if r := pt.RateFor("claude-3-5-sonnet-20241022", false); r.InputPer1MUSD != 3.00 || r.OutputPer1MUSD != 15.00 {
		t.Fatalf("claude prefix rate = %+v", r)
	}
	if r := pt.RateFor("gemini-2.5-pro-preview", false); r.InputPer1MUSD != 1.25 || r.OutputPer1MUSD != 10.00 {
		t.Fatalf("gemini prefix rate = %+v", r)
	}

	// Unknown model falls back to fast/strong defaults.
	if r := pt.RateFor("custom-unknown", true); r.InputPer1MUSD != 0.50 || r.OutputPer1MUSD != 2.00 {
		t.Fatalf("unknown fast fallback = %+v", r)
	}
	if r := pt.RateFor("custom-unknown", false); r.InputPer1MUSD != 2.50 || r.OutputPer1MUSD != 10.00 {
		t.Fatalf("unknown strong fallback = %+v", r)
	}

	// Overrides take precedence over built-in defaults.
	pt.Overrides["gpt-6.2-sol"] = ModelRate{InputPer1MUSD: 5.00, OutputPer1MUSD: 20.00}
	if r := pt.RateFor("gpt-6.2-sol", false); r.InputPer1MUSD != 5.00 || r.OutputPer1MUSD != 20.00 {
		t.Fatalf("override rate = %+v", r)
	}

	// CalcUSDMicros math check: 100k input @ $0.50/1M = $0.05 = 50,000 micros; 50k output @ $2.00/1M = $0.10 = 100,000 micros.
	micros := pt.CalcUSDMicros("gpt-6.1-terra", true, 100_000, 50_000, 0)
	if micros != 150_000 {
		t.Fatalf("micros = %d, want 150000", micros)
	}
	// 1 image @ $0.015 = 15,000 micros -> 2 credits ($0.02 rounded up).
	imgMicros := pt.CalcUSDMicros("gpt-image-2.6-flare", false, 0, 0, 1)
	if imgMicros != 15_000 {
		t.Fatalf("imgMicros = %d, want 15000", imgMicros)
	}

	for _, tc := range []struct {
		micros int64
		want   int
	}{
		{-5, 0},
		{0, 0},
		{1, 1},
		{10_000, 1},
		{10_001, 2},
		{15_000, 2},
		{1_000_000, 100},
	} {
		if got := CreditsForUSDMicros(tc.micros); got != tc.want {
			t.Errorf("CreditsForUSDMicros(%d) = %d, want %d", tc.micros, got, tc.want)
		}
	}
}

func TestUsageTrackerConcurrentAndSnapshot(t *testing.T) {
	tracker := NewUsageTracker()
	ctx := WithUsageTracker(context.Background(), tracker)
	if TrackerFromContext(ctx) != tracker {
		t.Fatal("TrackerFromContext did not return attached tracker")
	}
	if TrackerFromContext(context.Background()) != nil {
		t.Fatal("expected nil tracker from plain context")
	}

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			tracker.RecordLLM("gpt-6.1-terra", true, 1000, 500)
		}()
		go func() {
			defer wg.Done()
			tracker.RecordLLM("gpt-6.2-sol", false, 2000, 1000)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		tracker.RecordImage("gpt-image-2.6-flare", 2)
	}()
	wg.Wait()

	snap := tracker.Snapshot(DefaultPricingTable())
	// Fast: 10 * (1000*0.50 + 500*2.00) = 10 * 1500 = 15,000 micros
	// Strong: 10 * (2000*2.50 + 1000*10.00) = 10 * 15000 = 150,000 micros
	// Images: 2 * 15,000 = 30,000 micros
	// Total: 195,000 micros -> 20 credits
	if snap.PromptTokens != 30_000 || snap.CompletionTokens != 15_000 || snap.ImageCount != 2 {
		t.Fatalf("unexpected token/image totals: %+v", snap)
	}
	if snap.CostUSDMicros != 195_000 || snap.Credits != 20 {
		t.Fatalf("unexpected cost/credits: %+v", snap)
	}
	if snap.PrimaryModel != "gpt-6.2-sol" {
		t.Fatalf("PrimaryModel = %q, want gpt-6.2-sol", snap.PrimaryModel)
	}
}

func TestClientUsageTrackingRealAndFallback(t *testing.T) {
	t.Run("non-stream real usage", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in wireRequest
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			if in.StreamOptions != nil {
				t.Errorf("non-stream should not set stream_options: %+v", in.StreamOptions)
			}
			_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":4000,"completion_tokens":1000}}`)
		}))
		defer server.Close()

		client, err := NewOpenAI(Config{BaseURL: server.URL + "/v1", APIKey: "k", Models: Models{"gpt-6.1-terra", "gpt-6.2-sol"}})
		if err != nil {
			t.Fatal(err)
		}
		tracker := NewUsageTracker()
		ctx := WithUsageTracker(context.Background(), tracker)
		if _, err := client.Complete(ctx, Req{Kind: Planning, Messages: []Message{{Role: "user", Content: "plan"}}}); err != nil {
			t.Fatal(err)
		}
		snap := tracker.Snapshot(DefaultPricingTable())
		if snap.PromptTokens != 4000 || snap.CompletionTokens != 1000 || snap.PrimaryModel != "gpt-6.2-sol" {
			t.Fatalf("unexpected snapshot: %+v", snap)
		}
		// 4000*2.5 + 1000*10.0 = 20,000 micros = 2 credits
		if snap.CostUSDMicros != 20_000 || snap.Credits != 2 {
			t.Fatalf("unexpected cost: %+v", snap)
		}
	})

	t.Run("stream include_usage trailing chunk", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in wireRequest
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			if !in.Stream || in.StreamOptions == nil || !in.StreamOptions.IncludeUsage {
				t.Errorf("expected stream_options.include_usage=true, got %+v", in)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello \"}}]}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"world\"},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":1200,\"completion_tokens\":300}}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer server.Close()

		client, err := NewOpenAI(Config{BaseURL: server.URL + "/v1", APIKey: "k", Models: Models{"gpt-6.1-terra", "gpt-6.2-sol"}})
		if err != nil {
			t.Fatal(err)
		}
		tracker := NewUsageTracker()
		ctx := WithUsageTracker(context.Background(), tracker)
		out, err := client.Stream(ctx, Req{Kind: Coding, Messages: []Message{{Role: "user", Content: "code"}}}, nil)
		if err != nil || out != "hello world" {
			t.Fatalf("out=%q err=%v", out, err)
		}
		snap := tracker.Snapshot(DefaultPricingTable())
		if snap.PromptTokens != 1200 || snap.CompletionTokens != 300 || snap.PrimaryModel != "gpt-6.2-sol" {
			t.Fatalf("unexpected stream snapshot: %+v", snap)
		}
	})

	t.Run("stream_options unsupported strips and retries once with estimation", func(t *testing.T) {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			var in wireRequest
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			if n == 1 {
				if !in.Stream || in.StreamOptions == nil || !in.StreamOptions.IncludeUsage {
					t.Errorf("attempt 1 missing stream_options: %+v", in)
				}
				w.WriteHeader(400)
				_, _ = fmt.Fprint(w, `{"error":"unsupported parameter: stream_options"}`)
				return
			}
			if !in.Stream || in.StreamOptions != nil {
				t.Errorf("attempt 2 should keep stream=true without stream_options: %+v", in)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"abcdefgh\"}}]}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer server.Close()

		client, err := NewOpenAI(Config{BaseURL: server.URL + "/v1", APIKey: "k", Models: Models{"gpt-6.1-terra", "gpt-6.2-sol"}})
		if err != nil {
			t.Fatal(err)
		}
		tracker := NewUsageTracker()
		ctx := WithUsageTracker(context.Background(), tracker)
		out, err := client.Stream(ctx, Req{Kind: Coding, Messages: []Message{{Role: "user", Content: strings.Repeat("x", 40)}}}, nil)
		if err != nil || out != "abcdefgh" || calls.Load() != 2 {
			t.Fatalf("out=%q err=%v calls=%d", out, err, calls.Load())
		}
		snap := tracker.Snapshot(DefaultPricingTable())
		// ceil(40 / 3) = 14 prompt tokens, ceil(8 / 3) = 3 completion tokens.
		if snap.PromptTokens != 14 || snap.CompletionTokens != 3 {
			t.Fatalf("estimated tokens = %+v, want prompt=14 completion=3", snap)
		}
	})

	t.Run("mid-stream cancel records partial usage", func(t *testing.T) {
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial-output-12\"}}]}\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer server.Close()
		defer close(release)

		client := testOpenAI(t, server)
		tracker := NewUsageTracker()
		ctx, cancel := context.WithCancel(WithUsageTracker(context.Background(), tracker))
		defer cancel()
		out, err := client.Stream(ctx, Req{Kind: Coding, Messages: []Message{{Role: "user", Content: strings.Repeat("a", 20)}}}, func(string) {
			cancel()
		})
		if !errors.Is(err, context.Canceled) || out != "partial-output-12" {
			t.Fatalf("out=%q err=%v", out, err)
		}
		snap := tracker.Snapshot(DefaultPricingTable())
		// ceil(20 / 3) = 7 prompt tokens, ceil(17 / 3) = 6 completion tokens.
		if snap.PromptTokens != 7 || snap.CompletionTokens != 6 {
			t.Fatalf("partial cancel snapshot = %+v, want prompt=7 completion=6", snap)
		}
	})

	t.Run("mid-flight cancel before first byte still estimates prompt bytes", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer server.Close()
		defer close(release)

		client := testOpenAI(t, server)
		tracker := NewUsageTracker()
		ctx, cancel := context.WithCancel(WithUsageTracker(context.Background(), tracker))
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := client.Stream(ctx, Req{Kind: Coding, Messages: []Message{{Role: "user", Content: "请帮我做一个记账应用"}}}, nil)
			done <- err
		}()
		<-started
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		snap := tracker.Snapshot(DefaultPricingTable())
		wantPrompt := (len("请帮我做一个记账应用") + 2) / 3
		if snap.PromptTokens != wantPrompt || snap.CompletionTokens != 0 {
			t.Fatalf("mid-flight cancel snapshot = %+v, want prompt=%d completion=0", snap, wantPrompt)
		}
	})

	t.Run("HTTP failure before any output records zero", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprint(w, "invalid api key")
		}))
		defer server.Close()

		client := testOpenAI(t, server)
		tracker := NewUsageTracker()
		ctx := WithUsageTracker(context.Background(), tracker)
		if _, err := client.Complete(ctx, Req{Kind: Planning, Messages: []Message{{Role: "user", Content: "hi"}}}); err == nil {
			t.Fatal("expected error on 401")
		}
		snap := tracker.Snapshot(DefaultPricingTable())
		if snap.PromptTokens != 0 || snap.CompletionTokens != 0 || snap.CostUSDMicros != 0 || snap.Credits != 0 {
			t.Fatalf("expected zero usage on failed HTTP call, got %+v", snap)
		}
	})
}

func TestImageClientUsageTracking(t *testing.T) {
	pngBytes := makeTestPNG(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req imageGenRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req.Model == DefaultImageModel {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{
				{"b64_json": base64.StdEncoding.EncodeToString(pngBytes)},
			},
		})
	}))
	defer server.Close()

	client, err := NewOpenAIImageClient(ImageConfig{BaseURL: server.URL + "/v1", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	tracker := NewUsageTracker()
	ctx := WithUsageTracker(context.Background(), tracker)
	if _, err := client.Generate(ctx, "minimal studio workspace"); err != nil {
		t.Fatal(err)
	}
	snap := tracker.Snapshot(DefaultPricingTable())
	if snap.ImageCount != 1 || snap.CostUSDMicros != 15_000 || snap.Credits != 2 || snap.PrimaryModel != FallbackImageModel {
		t.Fatalf("image usage snapshot = %+v", snap)
	}
}
