package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/tnqbao/kubereel/internal/api/controller"
	"github.com/tnqbao/kubereel/internal/api/middleware"
	"github.com/tnqbao/kubereel/internal/config"
	"github.com/tnqbao/kubereel/internal/database"
	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/repository"
	"github.com/tnqbao/kubereel/internal/service"
	"github.com/tnqbao/kubereel/internal/storage"
)

func TestProjectAssetUploadRangeOwnershipAndArchive(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("FFprobe is required")
	}
	ctx := context.Background()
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
	repo := repository.NewProjectRepository(db)
	projects := service.NewProjects(repo)
	parent, err := projects.Create(ctx, principal.UserID, project.ProjectSpec{Name: "Asset API"})
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewFilesystem(root, 1<<20, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assets, err := service.NewAssets(ctx, repo, store, filepath.Join(root, "temporary"), 1<<20, 5<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer assets.Close()
	server := echo.New()
	(controller.ProjectAssetController{Service: assets, MaxBytes: 1 << 20}).Register(server, middleware.RequireAPIAuth(auth))
	call := func(method, path string, body []byte, status int, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, path, bytes.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+issued.Token)
		for key, value := range headers {
			request.Header.Set(key, value)
		}
		response := httptest.NewRecorder()
		server.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("%s %s = %d %s", method, path, response.Code, response.Body.String())
		}
		return response
	}
	path := "/api/v1/projects/" + parent.ID + "/assets"
	var raw bytes.Buffer
	if err = png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	checksum := sha256.Sum256(raw.Bytes())
	digest := hex.EncodeToString(checksum[:])
	response := call(http.MethodPost, path+"?name="+url.QueryEscape("Nguồn.png"), raw.Bytes(), 201, map[string]string{"X-Content-SHA256": digest})
	var asset project.Asset
	if err = json.Unmarshal(response.Body.Bytes(), &asset); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(response.Body.Bytes(), []byte("storage_key")) || bytes.Contains(response.Body.Bytes(), []byte("lease")) || asset.SHA256 != digest {
		t.Fatal("asset metadata response is invalid")
	}
	location := path + "/" + asset.ID
	if response.Header().Get("Location") != location {
		t.Fatal("missing asset location")
	}
	call(http.MethodGet, path, nil, 200, nil)
	call(http.MethodGet, location, nil, 200, nil)
	ranged := call(http.MethodGet, location+"/download", nil, 206, map[string]string{"Range": "bytes=0-3"})
	if !bytes.Equal(ranged.Body.Bytes(), raw.Bytes()[:4]) || ranged.Header().Get("ETag") != `"`+digest+`"` {
		t.Fatal("invalid Range or ETag")
	}
	head := call(http.MethodHead, location+"/download", nil, 200, nil)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(raw.Len()) {
		t.Fatal("invalid HEAD metadata")
	}
	unauth := httptest.NewRecorder()
	server.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, location+"/download", nil))
	if unauth.Code != 401 {
		t.Fatalf("unprotected asset=%d", unauth.Code)
	}
	other, err := projects.Create(ctx, principal.UserID, project.ProjectSpec{Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	call(http.MethodGet, "/api/v1/projects/"+other.ID+"/assets/"+asset.ID, nil, 404, nil)
	call(http.MethodPost, path+"?name=../bad.png", raw.Bytes(), 400, nil)
	call(http.MethodPost, path+"?name=oversized.png", make([]byte, (1<<20)+1), 413, nil)
	call(http.MethodPost, path+"?name=bad.png", []byte("invalid PNG"), 400, nil)
	call(http.MethodGet, path+"?limit=0", nil, 400, nil)
	latest, err := projects.Get(ctx, principal.UserID, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = projects.Delete(ctx, principal.UserID, parent.ID, latest.Version); err != nil {
		t.Fatal(err)
	}
	// Archiving the workspace retains owner access and deletion rights for its sources.
	call(http.MethodGet, path, nil, 200, nil)
	call(http.MethodGet, location+"/download", nil, 200, nil)
	call(http.MethodDelete, location, nil, 204, nil)
	call(http.MethodGet, location, nil, 404, nil)
}
