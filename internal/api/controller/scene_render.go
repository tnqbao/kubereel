package controller

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/labstack/echo/v4"
	"github.com/tnqbao/kubereel/internal/api/middleware"
	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/renderer"
	"github.com/tnqbao/kubereel/internal/service"
)

type SceneRenderController struct{ Service *service.SceneRenders }

func (ctrl SceneRenderController) Register(e *echo.Echo, auth echo.MiddlewareFunc) {
	group := e.Group("/api/v1/render-tasks", noStoreCache, auth)
	group.GET("", ctrl.list)
	group.GET("/:task", ctrl.get)
	group.GET("/:task/output", ctrl.output)
	group.HEAD("/:task/output", ctrl.output)
	e.POST("/api/v1/projects/:id/scenes/:scene/render", ctrl.submit, noStoreCache, auth)
}
func (ctrl SceneRenderController) submit(c echo.Context) error {
	var req struct {
		Revision int64            `json:"revision"`
		Render   renderer.Request `json:"render"`
	}
	if err := decodeStrictJSON(c.Response(), c.Request(), 64<<10, &req); err != nil {
		return workspaceError(c, project.ErrInvalid)
	}
	item, err := ctrl.Service.Submit(c.Request().Context(), workspaceOwner(c), c.Param("id"), c.Param("scene"), req.Revision, req.Render)
	if err != nil {
		return renderError(c, err)
	}
	c.Response().Header().Set("Location", "/api/v1/render-tasks/"+item.ID)
	return c.JSON(http.StatusAccepted, item)
}
func (ctrl SceneRenderController) list(c echo.Context) error {
	limit := 50
	var err error
	if raw := c.QueryParam("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
	}
	if err != nil {
		return workspaceError(c, project.ErrInvalid)
	}
	page, err := ctrl.Service.List(c.Request().Context(), workspaceOwner(c), c.QueryParam("projectId"), c.QueryParam("continue"), limit)
	if err != nil {
		return renderError(c, err)
	}
	return c.JSON(http.StatusOK, page)
}
func (ctrl SceneRenderController) get(c echo.Context) error {
	item, err := ctrl.Service.Get(c.Request().Context(), workspaceOwner(c), c.Param("task"))
	if err != nil {
		return renderError(c, err)
	}
	return c.JSON(http.StatusOK, item)
}
func (ctrl SceneRenderController) output(c echo.Context) error {
	item, object, err := ctrl.Service.Open(c.Request().Context(), workspaceOwner(c), c.Param("task"))
	if err != nil {
		return renderError(c, err)
	}
	defer func() {
		if err := object.Close(); err != nil {
			slog.ErrorContext(c.Request().Context(), "close rendered output", "error", err)
		}
	}()
	headers := c.Response().Header()
	headers.Set("Content-Type", "video/mp4")
	headers.Set("Content-Disposition", `inline; filename="scene.mp4"`)
	headers.Set("ETag", `"`+item.Output.SHA256+`"`)
	headers.Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(c.Response(), c.Request(), "scene.mp4", *item.CompletedAt, object)
	return nil
}
func renderError(c echo.Context, err error) error {
	if errors.Is(err, service.ErrRenderUnavailable) {
		return c.JSON(http.StatusServiceUnavailable, middleware.APIError{Error: "render_unavailable", Message: err.Error()})
	}
	return workspaceError(c, err)
}
