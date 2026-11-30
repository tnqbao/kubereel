package controller

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/labstack/echo/v4"
	"github.com/tnqbao/kubereel/internal/api/middleware"
	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/service"
)

type ProjectController struct{ Service *service.Projects }

func (ctrl ProjectController) Register(e *echo.Echo, auth echo.MiddlewareFunc) {
	group := e.Group("/api/v1/projects", noStoreCache, auth)
	group.GET("", ctrl.list)
	group.POST("", ctrl.create)
	group.GET("/:id", ctrl.get)
	group.PUT("/:id", ctrl.update)
	group.DELETE("/:id", ctrl.delete)
	group.GET("/:id/scenes", ctrl.scenes)
	group.POST("/:id/scenes", ctrl.createScene)
	group.PUT("/:id/scenes/order", ctrl.reorder)
	group.GET("/:id/scenes/:scene", ctrl.scene)
	group.PUT("/:id/scenes/:scene", ctrl.updateScene)
	group.DELETE("/:id/scenes/:scene", ctrl.deleteScene)
	group.GET("/:id/scenes/:scene/revisions/:revision", ctrl.revision)
}

func workspaceOwner(c echo.Context) string {
	principal, _ := middleware.PrincipalFromContext(c)
	return principal.UserID
}

func (ctrl ProjectController) list(c echo.Context) error {
	limit := 50
	var err error
	if raw := c.QueryParam("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
	}
	if err != nil {
		return workspaceError(c, project.ErrInvalid)
	}
	page, err := ctrl.Service.List(c.Request().Context(), workspaceOwner(c), c.QueryParam("continue"), limit)
	if err != nil {
		return workspaceError(c, err)
	}
	return c.JSON(http.StatusOK, page)
}

func (ctrl ProjectController) create(c echo.Context) error {
	var req struct {
		Spec project.ProjectSpec `json:"spec"`
	}
	if err := decodeStrictJSON(c.Response(), c.Request(), 64<<10, &req); err != nil {
		return workspaceError(c, project.ErrInvalid)
	}
	item, err := ctrl.Service.Create(c.Request().Context(), workspaceOwner(c), req.Spec)
	if err != nil {
		return workspaceError(c, err)
	}
	c.Response().Header().Set("Location", "/api/v1/projects/"+item.ID)
	return c.JSON(http.StatusCreated, item)
}

func (ctrl ProjectController) get(c echo.Context) error {
	item, err := ctrl.Service.Get(c.Request().Context(), workspaceOwner(c), c.Param("id"))
	if err != nil {
		return workspaceError(c, err)
	}
	return c.JSON(http.StatusOK, item)
}

func (ctrl ProjectController) update(c echo.Context) error {
	var req struct {
		Version int64               `json:"version"`
		Spec    project.ProjectSpec `json:"spec"`
	}
	if err := decodeStrictJSON(c.Response(), c.Request(), 64<<10, &req); err != nil {
		return workspaceError(c, project.ErrInvalid)
	}
	item, err := ctrl.Service.Update(c.Request().Context(), workspaceOwner(c), c.Param("id"), req.Version, req.Spec)
	if err != nil {
		return workspaceError(c, err)
	}
	return c.JSON(http.StatusOK, item)
}

func (ctrl ProjectController) delete(c echo.Context) error {
	version, err := strconv.ParseInt(c.QueryParam("version"), 10, 64)
	if err != nil {
		return workspaceError(c, project.ErrInvalid)
	}
	if err = ctrl.Service.Delete(c.Request().Context(), workspaceOwner(c), c.Param("id"), version); err != nil {
		return workspaceError(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

func (ctrl ProjectController) scenes(c echo.Context) error {
	items, err := ctrl.Service.Scenes(c.Request().Context(), workspaceOwner(c), c.Param("id"))
	if err != nil {
		return workspaceError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"items": items})
}

func (ctrl ProjectController) createScene(c echo.Context) error {
	var req struct {
		Version int64             `json:"version"`
		Spec    project.SceneSpec `json:"spec"`
	}
	if err := decodeStrictJSON(c.Response(), c.Request(), 64<<10, &req); err != nil {
		return workspaceError(c, project.ErrInvalid)
	}
	item, err := ctrl.Service.CreateScene(c.Request().Context(), workspaceOwner(c), c.Param("id"), req.Version, req.Spec)
	if err != nil {
		return workspaceError(c, err)
	}
	c.Response().Header().Set("Location", "/api/v1/projects/"+item.ProjectID+"/scenes/"+item.ID)
	return c.JSON(http.StatusCreated, item)
}

func (ctrl ProjectController) scene(c echo.Context) error {
	item, err := ctrl.Service.Scene(c.Request().Context(), workspaceOwner(c), c.Param("id"), c.Param("scene"))
	if err != nil {
		return workspaceError(c, err)
	}
	return c.JSON(http.StatusOK, item)
}

func (ctrl ProjectController) updateScene(c echo.Context) error {
	var req struct {
		Revision int64             `json:"revision"`
		Spec     project.SceneSpec `json:"spec"`
	}
	if err := decodeStrictJSON(c.Response(), c.Request(), 64<<10, &req); err != nil {
		return workspaceError(c, project.ErrInvalid)
	}
	item, err := ctrl.Service.UpdateScene(c.Request().Context(), workspaceOwner(c), c.Param("id"), c.Param("scene"), req.Revision, req.Spec)
	if err != nil {
		return workspaceError(c, err)
	}
	return c.JSON(http.StatusOK, item)
}

func (ctrl ProjectController) deleteScene(c echo.Context) error {
	revision, err := strconv.ParseInt(c.QueryParam("revision"), 10, 64)
	if err != nil {
		return workspaceError(c, project.ErrInvalid)
	}
	if err = ctrl.Service.DeleteScene(c.Request().Context(), workspaceOwner(c), c.Param("id"), c.Param("scene"), revision); err != nil {
		return workspaceError(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

func (ctrl ProjectController) reorder(c echo.Context) error {
	var req struct {
		Version int64    `json:"version"`
		IDs     []string `json:"sceneIds"`
	}
	if err := decodeStrictJSON(c.Response(), c.Request(), 64<<10, &req); err != nil {
		return workspaceError(c, project.ErrInvalid)
	}
	if err := ctrl.Service.Reorder(c.Request().Context(), workspaceOwner(c), c.Param("id"), req.Version, req.IDs); err != nil {
		return workspaceError(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

func (ctrl ProjectController) revision(c echo.Context) error {
	revision, err := strconv.ParseInt(c.Param("revision"), 10, 64)
	if err != nil {
		return workspaceError(c, project.ErrInvalid)
	}
	item, err := ctrl.Service.Revision(c.Request().Context(), workspaceOwner(c), c.Param("id"), c.Param("scene"), revision)
	if err != nil {
		return workspaceError(c, err)
	}
	return c.JSON(http.StatusOK, item)
}

func workspaceError(c echo.Context, err error) error {
	status, code, message := http.StatusInternalServerError, "internal_error", "workspace operation failed"
	switch {
	case errors.Is(err, project.ErrInvalid):
		status, code, message = http.StatusBadRequest, "invalid_request", err.Error()
	case errors.Is(err, project.ErrNotFound):
		status, code, message = http.StatusNotFound, "not_found", project.ErrNotFound.Error()
	case errors.Is(err, project.ErrConflict):
		status, code, message = http.StatusConflict, "conflict", project.ErrConflict.Error()
	}
	return c.JSON(status, middleware.APIError{Error: code, Message: message})
}
