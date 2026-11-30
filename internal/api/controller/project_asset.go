package controller

import (
	"context"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"os/exec"
	"strconv"
	"syscall"

	"github.com/labstack/echo/v4"
	"github.com/tnqbao/kubereel/internal/api/middleware"
	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/service"
	"github.com/tnqbao/kubereel/internal/storage"
)

type ProjectAssetController struct {
	Service  *service.Assets
	MaxBytes int64
}

func (ctrl ProjectAssetController) Register(e *echo.Echo, auth echo.MiddlewareFunc) {
	group := e.Group("/api/v1/projects/:id/assets", noStoreCache, auth)
	group.POST("", ctrl.upload)
	group.GET("", ctrl.list)
	group.GET("/:asset", ctrl.get)
	group.GET("/:asset/download", ctrl.download)
	group.HEAD("/:asset/download", ctrl.download)
	group.DELETE("/:asset", ctrl.delete)
}

func (ctrl ProjectAssetController) upload(c echo.Context) error {
	if c.Request().ContentLength > ctrl.MaxBytes {
		return assetError(c, storage.ErrTooLarge)
	}
	c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, ctrl.MaxBytes)
	item, err := ctrl.Service.Upload(c.Request().Context(), workspaceOwner(c), c.Param("id"), c.QueryParam("name"), c.Request().Header.Get("X-Content-SHA256"), c.Request().Body)
	if err != nil {
		return assetError(c, err)
	}
	c.Response().Header().Set("Location", "/api/v1/projects/"+item.ProjectID+"/assets/"+item.ID)
	return c.JSON(http.StatusCreated, item)
}

func (ctrl ProjectAssetController) list(c echo.Context) error {
	limit := 50
	var err error
	if raw := c.QueryParam("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
	}
	if err != nil {
		return assetError(c, project.ErrInvalid)
	}
	page, err := ctrl.Service.List(c.Request().Context(), workspaceOwner(c), c.Param("id"), c.QueryParam("continue"), limit)
	if err != nil {
		return assetError(c, err)
	}
	return c.JSON(http.StatusOK, page)
}

func (ctrl ProjectAssetController) get(c echo.Context) error {
	item, err := ctrl.Service.Get(c.Request().Context(), workspaceOwner(c), c.Param("id"), c.Param("asset"))
	if err != nil {
		return assetError(c, err)
	}
	return c.JSON(http.StatusOK, item)
}

func (ctrl ProjectAssetController) download(c echo.Context) error {
	item, object, err := ctrl.Service.Open(c.Request().Context(), workspaceOwner(c), c.Param("id"), c.Param("asset"))
	if err != nil {
		return assetError(c, err)
	}
	defer func() {
		if err := object.Close(); err != nil {
			slog.ErrorContext(c.Request().Context(), "close source asset", "asset_id", item.ID, "error", err)
		}
	}()
	headers := c.Response().Header()
	headers.Set("Content-Type", item.ContentType)
	headers.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": item.Name}))
	headers.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	headers.Set("X-Content-Type-Options", "nosniff")
	headers.Set("ETag", `"`+item.SHA256+`"`)
	http.ServeContent(c.Response(), c.Request(), item.Name, item.CreatedAt, object)
	return nil
}

func (ctrl ProjectAssetController) delete(c echo.Context) error {
	if err := ctrl.Service.Delete(c.Request().Context(), workspaceOwner(c), c.Param("id"), c.Param("asset")); err != nil {
		return assetError(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

func assetError(c echo.Context, err error) error {
	status, code, message := http.StatusServiceUnavailable, "asset_unavailable", "source asset operation unavailable"
	var sizeError *http.MaxBytesError
	switch {
	case errors.Is(err, exec.ErrNotFound):
		message = "FFprobe is unavailable on the control plane"
	case errors.Is(err, context.DeadlineExceeded):
		message = "source asset processing exceeded its deadline"
	case errors.Is(err, storage.ErrTooLarge), errors.As(err, &sizeError):
		status, code, message = http.StatusRequestEntityTooLarge, "asset_too_large", "source asset exceeds the byte limit"
	case errors.Is(err, project.ErrInvalid):
		status, code, message = http.StatusBadRequest, "invalid_source", "invalid source filename, checksum or media content"
	case errors.Is(err, project.ErrNotFound):
		status, code, message = http.StatusNotFound, "not_found", project.ErrNotFound.Error()
	case errors.Is(err, project.ErrConflict):
		status, code, message = http.StatusConflict, "conflict", "asset is referenced, archived, or changed concurrently"
	case errors.Is(err, syscall.ENOSPC):
		status, code, message = http.StatusInsufficientStorage, "storage_full", "asset storage has insufficient free space"
	case errors.Is(err, project.ErrQuota):
		status, code, message = http.StatusInsufficientStorage, "asset_quota", project.ErrQuota.Error()
	case errors.Is(err, service.ErrAssetBusy):
		headers := c.Response().Header()
		headers.Set("Retry-After", "5")
		message = service.ErrAssetBusy.Error()
	default:
		slog.ErrorContext(c.Request().Context(), "source asset operation failed", "error", err)
	}
	return c.JSON(status, middleware.APIError{Error: code, Message: message})
}
