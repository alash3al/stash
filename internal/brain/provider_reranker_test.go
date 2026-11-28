package brain

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestDeepInfraRerankerUsesParallelQueriesAndPreservesOrdering(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/inference/Qwen/Qwen3-Reranker-0.6B" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Fatalf("authorization = %q", got)
		}
		body, _ := io.ReadAll(r.Body)
		want := `{"queries":["q","q"],"documents":["a","b"]}`
		if string(body) != want {
			t.Fatalf("body = %s, want %s", body, want)
		}
		_, _ = w.Write([]byte(`{"scores":[0.1,0.9]}`))
	}))
	defer server.Close()

	reranker, err := NewDeepInfraReranker(server.URL, "test-key", "Qwen/Qwen3-Reranker-0.6B")
	if err != nil {
		t.Fatal(err)
	}
	scores, err := reranker.Rerank(context.Background(), "q", []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	if len(scores) != 2 || scores[0] != 0.1 || scores[1] != 0.9 {
		t.Fatalf("scores = %#v", scores)
	}
}

func TestDeepInfraRerankerRejectsMismatchedScores(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"scores":[0.1]}`))
	}))
	defer server.Close()
	reranker, err := NewDeepInfraReranker(server.URL, "test-key", "model")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reranker.Rerank(context.Background(), "q", []string{"a", "b"}); err == nil {
		t.Fatal("expected mismatched score error")
	}
}

func TestDeepInfraRerankerCircuitBreakerOpensAndRecovers(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{"scores":[0.7]}`))
	}))
	defer server.Close()

	raw, err := NewDeepInfraReranker(server.URL, "test-key", "model")
	if err != nil {
		t.Fatal(err)
	}
	rr := raw.(*deepInfraReranker)
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	rr.now = func() time.Time { return now }

	if _, err := rr.Rerank(context.Background(), "q", []string{"a"}); err == nil {
		t.Fatal("expected 429 error")
	}
	if _, err := rr.Rerank(context.Background(), "q", []string{"a"}); err == nil {
		t.Fatal("expected circuit-open error")
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected circuit breaker to short-circuit second call, got %d HTTP hits", got)
	}

	now = now.Add(2 * time.Minute)
	scores, err := rr.Rerank(context.Background(), "q", []string{"a"})
	if err != nil {
		t.Fatalf("expected recovery after cooldown, got %v", err)
	}
	if len(scores) != 1 || scores[0] != 0.7 {
		t.Fatalf("unexpected scores after recovery: %#v", scores)
	}
}

func TestDeepInfraRerankerSetsBoundedTimeout(t *testing.T) {
	raw, err := NewDeepInfraReranker("http://example.invalid", "test-key", "model")
	if err != nil {
		t.Fatal(err)
	}
	if got := raw.(*deepInfraReranker).client.Timeout; got != 2500*time.Millisecond {
		t.Fatalf("client.Timeout = %v, want 2.5s", got)
	}
}

func TestDeepInfraRerankerCircuitBreakerCooldownsByStatus(t *testing.T) {
	cases := []struct {
		status int
		want   time.Duration
	}{
		{http.StatusTooManyRequests, defaultRerankRateLimitCooldown},
		{http.StatusPaymentRequired, defaultRerankPaymentCooldown},
		{http.StatusInternalServerError, defaultRerankServerErrCooldown},
	}
	for _, tc := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		}))
		raw, err := NewDeepInfraReranker(server.URL, "test-key", "model")
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		rr := raw.(*deepInfraReranker)
		now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
		rr.now = func() time.Time { return now }
		if _, err := rr.Rerank(context.Background(), "q", []string{"a"}); err == nil {
			server.Close()
			t.Fatalf("status %d: expected error", tc.status)
		}
		server.Close()
		if got := rr.circuitUntil.Sub(now); got != tc.want {
			t.Fatalf("status %d: cooldown = %v, want %v", tc.status, got, tc.want)
		}
	}
}
