package api

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/tnqbao/kubereel/internal/api/controller"
	"github.com/tnqbao/kubereel/internal/api/middleware"
	"github.com/tnqbao/kubereel/internal/config"
	"github.com/tnqbao/kubereel/internal/database"
	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/repository"
	"github.com/tnqbao/kubereel/internal/service"
	"github.com/tnqbao/kubereel/internal/storage"
	"github.com/tnqbao/kubereel/internal/task"
)

func TestStandaloneSceneRenderAPI(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " required")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	root := t.TempDir()
	db, err := database.Open(ctx, filepath.Join(root, "kubereel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	auth := service.NewAuthService(repository.NewAuthRepository(db), config.Defaults().Auth)
	issued, err := auth.Setup(ctx, "admin", "workspace-password-123", "", repository.TokenKindAPIToken)
	if err != nil {
		t.Fatal(err)
	}
	principal, err := auth.Authenticate(ctx, issued.Token)
	if err != nil {
		t.Fatal(err)
	}
	projects := service.NewProjects(repository.NewProjectRepository(db))
	parent, err := projects.Create(ctx, principal.UserID, project.ProjectSpec{Name: "CPU workspace"})
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewFilesystem(root, 1<<20, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assets, err := service.NewAssets(ctx, repository.NewProjectRepository(db), store, filepath.Join(root, "temporary"), 1<<20, 5<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer assets.Close()
	var source bytes.Buffer
	if err = png.Encode(&source, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	asset, err := assets.Upload(ctx, principal.UserID, parent.ID, "source.png", "", &source)
	if err != nil {
		t.Fatal(err)
	}
	parent, err = projects.Get(ctx, principal.UserID, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	scene, err := projects.CreateScene(ctx, principal.UserID, parent.ID, parent.Version, project.SceneSpec{Name: "CPU scene", AssetIDs: []string{asset.ID}, DurationSeconds: 0.5, Settings: project.Settings{Width: 64, Height: 64, FPS: 24, AspectRatio: "1:1"}})
	if err != nil {
		t.Fatal(err)
	}
	tasks := repository.NewRenderTasks(db)
	publisher, err := service.NewRenderPublications(ctx, tasks, store, filepath.Join(root, "temporary"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer publisher.Close()
	renders := service.NewSceneRenders(projects, assets, tasks, store, publisher, true, 1<<20)
	server := echo.New()
	(controller.SceneRenderController{Service: renders}).Register(server, middleware.RequireAPIAuth(auth))
	call := func(method, path, body string, status int, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+issued.Token)
		request.Header.Set("Content-Type", "application/json")
		for key, value := range headers {
			request.Header.Set(key, value)
		}
		response := httptest.NewRecorder()
		server.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("%s %s=%d %s want %d", method, path, response.Code, response.Body.String(), status)
		}
		return response
	}
	submit := "/api/v1/projects/" + parent.ID + "/scenes/" + scene.ID + "/render"
	response := httptest.NewRecorder()
	server.ServeHTTP(response, httptest.NewRequest(http.MethodPost, submit, strings.NewReader(`{"revision":1}`)))
	if response.Code != 401 {
		t.Fatal("anonymous render allowed")
	}
	session, _, err := auth.Login(ctx, "render-test", "admin", "workspace-password-123", repository.TokenKindSession)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, submit, strings.NewReader(`{"revision":1}`))
	request.AddCookie(&http.Cookie{Name: service.SessionCookieName, Value: session.Token})
	request.Header.Set("Content-Type", "application/json")
	blocked := httptest.NewRecorder()
	server.ServeHTTP(blocked, request)
	if blocked.Code != 403 {
		t.Fatal("render bypassed session CSRF")
	}
	call(http.MethodPost, submit, `{"revision":1,"unknown":true}`, 400, nil)
	created := call(http.MethodPost, submit, `{"revision":1,"render":{"preset":"fast"}}`, 202, nil)
	var item task.Task
	if err = json.Unmarshal(created.Body.Bytes(), &item); err != nil {
		t.Fatal(err)
	}
	if item.ExecutionMode != "standalone" || strings.Contains(created.Body.String(), asset.Key) || strings.Contains(created.Body.String(), "\"spec\"") {
		t.Fatal("render response exposed internal storage/specification")
	}
	path := "/api/v1/render-tasks/" + item.ID
	call(http.MethodGet, path+"/output", "", 409, nil)
	call(http.MethodPost, submit, `{"revision":1}`, 409, nil)
	stopped := make(chan struct{})
	go func() { defer close(stopped); renders.RunStandalone(ctx, 1) }()
	defer func() { cancel(); <-stopped }()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for item.State != task.Completed {
		current := call(http.MethodGet, path, "", 200, nil)
		if err = json.Unmarshal(current.Body.Bytes(), &item); err != nil {
			t.Fatal(err)
		}
		if item.State == task.Failed {
			t.Fatalf("render failed: %+v", item.Error)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
	preview := call(http.MethodGet, path+"/output", "", 206, map[string]string{"Range": "bytes=4-7"})
	if preview.Body.String() != "ftyp" || preview.Header().Get("ETag") == "" {
		t.Fatal("rendered output did not support range/ETag")
	}
	head := call(http.MethodHead, path+"/output", "", 200, nil)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatal("invalid output HEAD")
	}
	call(http.MethodGet, "/api/v1/render-tasks?projectId="+parent.ID, "", 200, nil)
	call(http.MethodGet, "/api/v1/render-tasks?limit=0", "", 400, nil)
}
