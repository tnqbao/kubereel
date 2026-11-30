package controller

import (
	"net/http"

	"github.com/labstack/echo/v4"
)

// WorkspaceController exposes only capabilities that affect workspace actions.
type WorkspaceController struct {
	Kubernetes        bool
	MaxUploadBytes    int64
	RenderConcurrency int
}

func (ctrl WorkspaceController) Register(e *echo.Echo, auth echo.MiddlewareFunc) {
	e.GET("/api/v1/workspace", func(c echo.Context) error {
		mode := "standalone"
		if ctrl.Kubernetes {
			mode = "kubernetes"
		}
		return c.JSON(http.StatusOK, struct {
			ExecutionMode     string `json:"executionMode"`
			CanRender         bool   `json:"canRender"`
			MaxUploadBytes    int64  `json:"maxUploadBytes"`
			RenderConcurrency int    `json:"renderConcurrency"`
		}{mode, !ctrl.Kubernetes && ctrl.MaxUploadBytes >= 1024, ctrl.MaxUploadBytes, ctrl.RenderConcurrency})
	}, noStoreCache, auth)
}
