package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/tnqbao/kubereel/internal/api"
	"github.com/tnqbao/kubereel/internal/api/controller"
	"github.com/tnqbao/kubereel/internal/api/middleware"
	"github.com/tnqbao/kubereel/internal/config"
	"github.com/tnqbao/kubereel/internal/database"
	"github.com/tnqbao/kubereel/internal/executor"
	"github.com/tnqbao/kubereel/internal/kubernetes"
	"github.com/tnqbao/kubereel/internal/observability"
	"github.com/tnqbao/kubereel/internal/provider"
	"github.com/tnqbao/kubereel/internal/renderer"
	"github.com/tnqbao/kubereel/internal/repository"
	"github.com/tnqbao/kubereel/internal/service"
	"github.com/tnqbao/kubereel/internal/storage"
	"github.com/tnqbao/kubereel/internal/web"
)

const (
	readHeaderTimeout = 5 * time.Second
	shutdownTimeout   = 10 * time.Second
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	if err := executeCommand(ctx, os.Args[1:], cfg); err != nil {
		slog.Error("application stopped", "error", err)
		os.Exit(1)
	}
}

func executeCommand(ctx context.Context, args []string, cfg config.Config) error {
	if len(args) == 0 || (args[0] == "serve" && len(args) == 1) {
		return runServer(ctx, cfg)
	}

	command := args[0]
	if command != kubernetes.StageWorker && command != kubernetes.StageRender {
		return fmt.Errorf("usage: kubereel serve | worker --input PATH --output PATH | render --task PATH | render --input PATH --output PATH")
	}

	if command == kubernetes.StageRender {
		return runRenderCommand(ctx, args[1:], cfg)
	}
	inputPath, outputPath, err := parseTaskFlags(command, args[1:])
	if err != nil {
		return err
	}

	return runTask(ctx, command, inputPath, outputPath, cfg)
}

func parseTaskFlags(command string, args []string) (string, string, error) {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	inputPath := flags.String("input", "", "input artifact path")
	outputPath := flags.String("output", "", "output artifact path")

	if err := flags.Parse(args); err != nil {
		return "", "", err
	}

	if flags.NArg() != 0 || *inputPath == "" || *outputPath == "" {
		return "", "", fmt.Errorf("%s requires --input and --output", command)
	}

	return *inputPath, *outputPath, nil
}

func runTask(ctx context.Context, command, inputPath, outputPath string, cfg config.Config) (runErr error) {
	artifacts, err := openArtifactStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() {
		runErr = errors.Join(runErr, artifacts.Close())
	}()

	inputKey, err := artifacts.Key(inputPath)
	if err != nil {
		return fmt.Errorf("input artifact: %w", err)
	}

	outputKey, err := artifacts.Key(outputPath)
	if err != nil {
		return fmt.Errorf("output artifact: %w", err)
	}

	logger := slog.With("work_id", filepath.Base(filepath.Dir(outputKey)), "stage", command)
	start := time.Now()
	logger.InfoContext(ctx, "task started")
	defer func() {
		outcome := "succeeded"
		if runErr != nil {
			outcome = "failed"
		}
		logger.InfoContext(ctx, "task finished", "outcome", outcome, "duration_seconds", time.Since(start).Seconds())
	}()
	if command == kubernetes.StageWorker {
		return executor.Execute(ctx, artifacts, inputKey, outputKey)
	}

	return renderer.New().RenderFile(ctx, artifacts, inputKey, outputKey)
}

func runServer(ctx context.Context, cfg config.Config) (runErr error) {
	db, err := openDatabase(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() {
		runErr = errors.Join(runErr, db.Close())
	}()

	artifacts, err := openArtifactStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() {
		runErr = errors.Join(runErr, artifacts.Close())
	}()

	authSvc := service.NewAuthService(repository.NewAuthRepository(db), cfg.Auth)
	if err := authSvc.Bootstrap(ctx); err != nil {
		return fmt.Errorf("bootstrap authentication: %w", err)
	}

	assetSvc, err := service.NewAssets(ctx, repository.NewProjectRepository(db), artifacts, filepath.Join(filepath.Dir(cfg.Database), "temporary"), cfg.ArtifactMaxBytes, cfg.AssetQuotaBytes)
	if err != nil {
		return fmt.Errorf("initialize source assets: %w", err)
	}
	defer func() { runErr = errors.Join(runErr, assetSvc.Close()) }()
	stopAssets := startBackgroundService(ctx, assetSvc.Run)
	defer stopAssets()
	publications, err := service.NewRenderPublications(ctx, repository.NewRenderTasks(db), artifacts, filepath.Join(filepath.Dir(cfg.Database), "temporary"), min(cfg.ArtifactMaxBytes, 1<<30))
	if err != nil {
		return fmt.Errorf("initialize render publication recovery: %w", err)
	}
	defer func() { runErr = errors.Join(runErr, publications.Close()) }()
	stopPublications := startBackgroundService(ctx, publications.Run)
	defer stopPublications()
	renderSvc := service.NewSceneRenders(service.NewProjects(repository.NewProjectRepository(db)), assetSvc, repository.NewRenderTasks(db), artifacts, publications, !cfg.Kubernetes.Enabled, cfg.ArtifactMaxBytes)
	if !cfg.Kubernetes.Enabled {
		stopRenders := startBackgroundService(ctx, func(ctx context.Context) { renderSvc.RunStandalone(ctx, cfg.RenderConcurrency) })
		defer stopRenders()
	}
	providerSvc := service.NewProviderService(provider.NewManager())
	workflowRepo := repository.NewWorkflowRepository(db)
	workflowSvc := service.NewWorkflowService(workflowRepo, artifacts, providerSvc)

	metrics := observability.NewMetrics()
	operator, err := kubernetes.NewControllerFromCluster(ctx, cfg, workflowSvc, artifacts, metrics, repository.NewRenderTasks(db))
	if err != nil {
		return err
	}

	router := newBaseEcho(db)
	(controller.ProjectController{Service: service.NewProjects(repository.NewProjectRepository(db))}).Register(router, middleware.RequireAPIAuth(authSvc))
	(controller.ProjectAssetController{Service: assetSvc, MaxBytes: cfg.ArtifactMaxBytes}).Register(router, middleware.RequireAPIAuth(authSvc))
	(controller.SceneRenderController{Service: renderSvc}).Register(router, middleware.RequireAPIAuth(authSvc))
	router.GET("/metrics", echo.WrapHandler(metrics.Handler()), middleware.RequireAPIAuth(authSvc))
	(controller.WorkspaceController{Kubernetes: cfg.Kubernetes.Enabled, MaxUploadBytes: cfg.ArtifactMaxBytes, RenderConcurrency: cfg.RenderConcurrency}).Register(router, middleware.RequireAPIAuth(authSvc))
	webAuth := web.AuthController{Service: authSvc, HomePath: web.DashboardPath}
	if operator != nil {
		registerClusterControllers(router, authSvc, workflowSvc, providerSvc, service.NewWorkflowDefinitions(operator.WorkflowDefinitions),
			service.NewExecutions(operator.ExecutionRepository, operator.WorkflowDefinitions),
			service.NewArtifacts(operator.ExecutionRepository, artifacts), operator.Schedules)
		stopOperator := startBackgroundService(ctx, operator.Run)
		defer stopOperator()
	} else {
		registerStandaloneControllers(router, authSvc)
	}
	webAuth.Register(router)

	server := &http.Server{
		Addr:              cfg.Address,
		Handler:           router,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       10 * time.Minute,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}

	slog.Info("starting HTTP server", "address", cfg.Address)
	return serveHTTP(ctx, server, shutdownTimeout)
}

func registerClusterControllers(
	e *echo.Echo,
	auth *service.AuthService,
	workflows *service.WorkflowService,
	providers *service.ProviderService,
	definitions *service.WorkflowDefinitions,
	executions *service.Executions,
	artifacts *service.Artifacts,
	schedules *service.Schedules,
) {
	(api.Router{
		Auth:                auth,
		Workflows:           workflows,
		Providers:           providers,
		WorkflowDefinitions: definitions,
		Executions:          executions,
		Artifacts:           artifacts,
		Schedules:           schedules,
	}).Register(e)
	web.RegisterDashboard(e, auth)

	(web.WorkflowController{
		Auth:    auth,
		Service: workflows,
	}).Register(e)
}

func registerStandaloneControllers(e *echo.Echo, auth *service.AuthService) {
	web.RegisterDashboard(e, auth)
	(controller.AuthController{Service: auth}).Register(e)
	e.GET("/workflows", func(c echo.Context) error {
		return c.String(http.StatusServiceUnavailable, "Mock workflows require Kubernetes mode\n")
	}, web.RequireWebAuth(auth))
}

func startBackgroundService(ctx context.Context, run func(context.Context)) func() {
	controllerCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})

	go func() {
		defer close(done)
		run(controllerCtx)
	}()

	return func() {
		cancel()
		<-done
	}
}

func serveHTTP(ctx context.Context, server *http.Server, gracePeriod time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	stopped := make(chan error, 1)
	go func() {
		stopped <- server.ListenAndServe()
	}()

	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
		return shutdownServer(server, stopped, gracePeriod)
	}
}

func shutdownServer(server *http.Server, stopped <-chan error, gracePeriod time.Duration) error {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), gracePeriod)
	defer cancel()

	shutdownErr := server.Shutdown(shutdownCtx)

	var closeErr error
	if shutdownErr != nil {
		closeErr = server.Close()
	}

	serveErr := <-stopped
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}

	if shutdownErr != nil {
		return errors.Join(fmt.Errorf("shut down server: %w", shutdownErr), closeErr, serveErr)
	}

	return serveErr
}

func openArtifactStore(ctx context.Context, cfg config.Config) (storage.ManagedStore, error) {
	if cfg.Storage.Type == config.StorageTypeS3 {
		virtualRoot := "/data"
		if cfg.Database != "" {
			virtualRoot = filepath.Dir(cfg.Database)
		}
		return storage.NewS3(ctx, storage.S3Config{
			Bucket:         cfg.Storage.S3.Bucket,
			Region:         cfg.Storage.S3.Region,
			Prefix:         cfg.Storage.S3.Prefix,
			Endpoint:       cfg.Storage.S3.Endpoint,
			ForcePathStyle: cfg.Storage.S3.ForcePathStyle,
			VirtualRoot:    virtualRoot,
			MaxBytes:       cfg.ArtifactMaxBytes,
			Retention:      cfg.ArtifactRetention,
		})
	}

	if cfg.Database == "" {
		return nil, fmt.Errorf("artifact data directory is required")
	}

	return storage.NewFilesystem(filepath.Dir(cfg.Database), cfg.ArtifactMaxBytes, cfg.ArtifactRetention)
}

func openDatabase(ctx context.Context, cfg config.Config) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(cfg.Database), 0700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}

	db, err := database.Open(ctx, cfg.Database)
	if err != nil {
		return nil, fmt.Errorf("initialize database: %w", err)
	}

	return db, nil
}

func newBaseEcho(db *sql.DB) *echo.Echo {
	e := echo.New()
	e.HideBanner = true
	e.HidePort = true
	e.Use(middleware.SecurityHeaders())

	(controller.SystemController{DB: db}).Register(e)
	return e
}

func runRenderCommand(ctx context.Context, args []string, cfg config.Config) error {
	flags := flag.NewFlagSet("render", flag.ContinueOnError)
	task := flags.String("task", "", "immutable rendering task specification")
	input := flags.String("input", "", "local render request artifact")
	output := flags.String("output", "", "local MP4 artifact")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || (*task != "" && (*input != "" || *output != "")) {
		return fmt.Errorf("render requires either --task or --input with --output")
	}
	if *task == "" && (*input == "" || *output == "") {
		return fmt.Errorf("render requires either --task or --input with --output")
	}
	if *task == "" {
		return runTask(ctx, kubernetes.StageRender, *input, *output, cfg)
	}
	return runRenderTask(ctx, cfg, *task)
}

func runRenderTask(ctx context.Context, cfg config.Config, filename string) (runErr error) {
	artifacts, err := openArtifactStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { runErr = errors.Join(runErr, artifacts.Close()) }()
	key, err := artifacts.Key(filename)
	if err != nil {
		return fmt.Errorf("render task artifact: %w", err)
	}
	result, err := renderer.New().RunTaskFile(ctx, artifacts, key)
	if err != nil {
		return err
	}
	if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
		return fmt.Errorf("write render task result: %w", err)
	}
	return nil
}
