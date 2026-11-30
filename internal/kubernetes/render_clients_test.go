package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

func TestRenderClientsUseOnlyConfiguredNamespace(t *testing.T) {
	requests := []string{}
	var mu sync.Mutex
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.URL.Path)
		mu.Unlock()
		if r.Method != "GET" || r.URL.Query().Get("limit") != "1" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer fixture-identity" {
			t.Error("client did not use configured authentication")
		}
		if !strings.Contains(r.UserAgent(), "kubereel-rendering") {
			t.Error("missing rendering user agent")
		}
		kind, version := "PodList", "v1"
		if strings.Contains(r.URL.Path, "/jobs") {
			kind, version = "JobList", "batch/v1"
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"apiVersion": version, "kind": kind, "metadata": map[string]any{}, "items": []any{}})
	}))
	defer api.Close()
	cfg := &rest.Config{Host: api.URL, BearerToken: "fixture-identity", UserAgent: "caller-agent"}
	clients, err := NewRenderClients(cfg, "rendering")
	if err != nil {
		t.Fatal(err)
	}
	if err = clients.CheckAvailability(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 || requests[0] != "/apis/batch/v1/namespaces/rendering/jobs" || requests[1] != "/api/v1/namespaces/rendering/pods" {
		t.Fatalf("unscoped resource access: %v", requests)
	}
	if cfg.UserAgent != "caller-agent" {
		t.Fatal("factory mutated shared REST configuration")
	}
}

func TestRenderClientAvailabilityPreservesErrorsAndCancellation(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(metav1.Status{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: metav1.StatusFailure, Reason: metav1.StatusReasonForbidden, Code: http.StatusForbidden, Message: "fixture namespace permission denied"})
	}))
	defer api.Close()
	clients, err := NewRenderClients(&rest.Config{Host: api.URL}, "rendering")
	if err != nil {
		t.Fatal(err)
	}
	if err = clients.CheckAvailability(context.Background()); !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), "rendering") {
		t.Fatalf("permission cause lost: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err = clients.CheckAvailability(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	for _, namespace := range []string{"", "../other", "all/namespaces", "UPPERCASE"} {
		if _, err := NewRenderClients(&rest.Config{Host: api.URL}, namespace); err == nil {
			t.Fatalf("accepted namespace %q", namespace)
		}
	}
	if _, err := NewRenderClients(nil, "rendering"); err == nil {
		t.Fatal("nil REST configuration accepted")
	}
}
