package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/tnqbao/kubereel/internal/api/controller"
	"github.com/tnqbao/kubereel/internal/api/middleware"
	"github.com/tnqbao/kubereel/internal/config"
	"github.com/tnqbao/kubereel/internal/database"
	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/repository"
	"github.com/tnqbao/kubereel/internal/service"
)

func TestProjectAndSceneAPI(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(ctx, filepath.Join(t.TempDir(), "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	auth := service.NewAuthService(repository.NewAuthRepository(db), config.Defaults().Auth)
	issued, err := auth.Setup(ctx, "admin", "workspace-password-123", "", repository.TokenKindAPIToken)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := auth.Login(ctx, "test", "admin", "workspace-password-123", repository.TokenKindSession)
	if err != nil {
		t.Fatal(err)
	}
	server := echo.New()
	(controller.ProjectController{Service: service.NewProjects(repository.NewProjectRepository(db))}).Register(server, middleware.RequireAPIAuth(auth))
	root := "/api/v1/projects"
	call := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+issued.Token)
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		server.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s = %d %s, want %d", method, path, response.Code, response.Body.String(), status)
		}
		if response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("workspace response may be cached")
		}
		return response
	}
	unauth := httptest.NewRecorder()
	server.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, root, nil))
	if unauth.Code != 401 {
		t.Fatalf("unauthenticated=%d", unauth.Code)
	}
	for _, csrf := range []string{"", session.CSRFToken} {
		req := httptest.NewRequest(http.MethodPost, root, strings.NewReader(`{"spec":{"name":"Cookie project"}}`))
		req.AddCookie(&http.Cookie{Name: service.SessionCookieName, Value: session.Token})
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		server.ServeHTTP(response, req)
		want := http.StatusCreated
		if csrf == "" {
			want = http.StatusForbidden
		}
		if response.Code != want {
			t.Fatalf("cookie mutation status=%d, want %d", response.Code, want)
		}
	}
	call(http.MethodPost, root, `{"spec":{"name":"Invalid","settings":{"width":17,"height":16,"fps":24,"aspectRatio":"1:1"}}}`, 400)
	call(http.MethodPost, root, `{"spec":{"name":"Unknown","typo":true}}`, 400)
	created := call(http.MethodPost, root, `{"spec":{"name":"Project"}}`, 201)
	var parent project.Project
	if err = json.Unmarshal(created.Body.Bytes(), &parent); err != nil {
		t.Fatal(err)
	}
	if !project.ValidID(parent.ID) || parent.Spec.Settings != project.DefaultSettings() {
		t.Fatalf("created=%+v", parent)
	}
	path := root + "/" + parent.ID
	if created.Header().Get("Location") != path {
		t.Fatal("missing project location")
	}
	call(http.MethodGet, path, "", 200)
	call(http.MethodGet, root+"?limit=1", "", 200)
	call(http.MethodGet, root+"?limit=0", "", 400)
	call(http.MethodGet, root+"?continue=bad", "", 400)
	sceneResponse := call(http.MethodPost, path+"/scenes", `{"version":1,"spec":{"name":"Scene"}}`, 201)
	var scene project.Scene
	if err = json.Unmarshal(sceneResponse.Body.Bytes(), &scene); err != nil {
		t.Fatal(err)
	}
	scenePath := path + "/scenes/" + scene.ID
	call(http.MethodPost, path+"/scenes", `{"version":1,"spec":{"name":"Stale"}}`, 409)
	call(http.MethodPut, scenePath, `{"revision":1,"spec":{"name":"Edited"}}`, 200)
	call(http.MethodPut, scenePath, `{"revision":1,"spec":{"name":"Stale"}}`, 409)
	original := call(http.MethodGet, scenePath+"/revisions/1", "", 200)
	if !strings.Contains(original.Body.String(), `"name":"Scene"`) {
		t.Fatal("revision mutated")
	}
	call(http.MethodGet, path+"/scenes", "", 200)
	call(http.MethodPut, path+"/scenes/order", fmt.Sprintf(`{"version":3,"sceneIds":["%s"]}`, scene.ID), 204)
	call(http.MethodDelete, scenePath+"?revision=1", "", 409)
	call(http.MethodDelete, scenePath+"?revision=2", "", 204)
	call(http.MethodGet, scenePath, "", 404)
	call(http.MethodGet, scenePath+"/revisions/1", "", 200)
	call(http.MethodDelete, path+"?version=1", "", 409)
	call(http.MethodDelete, path+"?version=5", "", 204)
	call(http.MethodGet, path, "", 404)
	call(http.MethodGet, scenePath+"/revisions/1", "", 404)
}
