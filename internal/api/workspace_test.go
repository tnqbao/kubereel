package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/tnqbao/kubereel/internal/api/controller"
	"github.com/tnqbao/kubereel/internal/api/middleware"
	"github.com/tnqbao/kubereel/internal/config"
	"github.com/tnqbao/kubereel/internal/database"
	"github.com/tnqbao/kubereel/internal/repository"
	"github.com/tnqbao/kubereel/internal/service"
)

func TestWorkspaceCapabilitiesRequireAuthAndReflectRenderingAvailability(t *testing.T) {
	db, err := database.Open(context.Background(), filepath.Join(t.TempDir(), "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	auth := service.NewAuthService(repository.NewAuthRepository(db), config.Defaults().Auth)
	issued, err := auth.Setup(context.Background(), "admin", "workspace-password-123", "", repository.TokenKindAPIToken)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		mode       string
		kubernetes bool
		maxBytes   int64
		canRender  bool
	}{
		{"standalone", false, 1024, true},
		{"kubernetes", true, 1024, false},
		{"standalone", false, 100, false},
	} {
		server := echo.New()
		(controller.WorkspaceController{Kubernetes: test.kubernetes, MaxUploadBytes: test.maxBytes, RenderConcurrency: 2}).Register(server, middleware.RequireAPIAuth(auth))
		anonymous := httptest.NewRecorder()
		server.ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, "/api/v1/workspace", nil))
		if anonymous.Code != http.StatusUnauthorized {
			t.Fatal("anonymous capabilities access")
		}
		request := httptest.NewRequest(http.MethodGet, "/api/v1/workspace", nil)
		request.Header.Set("Authorization", "Bearer "+issued.Token)
		response := httptest.NewRecorder()
		server.ServeHTTP(response, request)
		var value struct {
			ExecutionMode  string `json:"executionMode"`
			CanRender      bool   `json:"canRender"`
			MaxUploadBytes int64  `json:"maxUploadBytes"`
		}
		if err = json.Unmarshal(response.Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		if response.Code != 200 || value.ExecutionMode != test.mode || value.CanRender != test.canRender || value.MaxUploadBytes != test.maxBytes || response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("incorrect capabilities: %+v %d", value, response.Code)
		}
	}
}
