package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
)

func TestProviderManagementRoutesAreRetired(t *testing.T) {
	server := echo.New()
	(Router{}).Register(server)
	for _, path := range []string{"/api/v1/providers", "/api/v1/providers/external", "/api/v1/providers/external/test"} {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete} {
			response := httptest.NewRecorder()
			server.ServeHTTP(response, httptest.NewRequest(method, path, nil))
			if response.Code != http.StatusNotFound {
				t.Fatalf("%s %s = %d", method, path, response.Code)
			}
		}
	}
}
