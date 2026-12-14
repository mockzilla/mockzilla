package api

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/go-chi/chi/v5"
	chiMw "github.com/go-chi/chi/v5/middleware"
	"github.com/mockzilla/mockzilla/v2/internal/contexts"
	"github.com/mockzilla/mockzilla/v2/pkg/config"
	"github.com/mockzilla/mockzilla/v2/pkg/db"
	"github.com/mockzilla/mockzilla/v2/pkg/middleware"
	"github.com/mockzilla/mockzilla/v2/resources"
)

// Router is the central HTTP router for all services
type Router struct {
	chi.Router

	config             *config.AppConfig
	contexts           []map[string]map[string]any
	serviceCtxProvider ServiceContextFunc
	storage            db.Storage

	mu        sync.RWMutex
	services  map[string]*ServiceItem
	databases map[string]db.DB
}

// Handler defines a minimal interface for request handlers.
type Handler interface {
	Routes() RouteDescriptions
	RegisterRoutes(router chi.Router)
	Generate(w http.ResponseWriter, r *http.Request)
}

// NewRouter creates a new central router with default middleware
func NewRouter(options ...RouterOption) *Router {
	r := chi.NewRouter()

	// create default replacement context
	ctxs := contexts.Load(map[string][]byte{
		"common": resources.CommonContextYAMLContents,
		"fake":   resources.FakeContextYAMLContents,
		"words":  resources.WordsContextYAMLContents,
	}, nil)
	defaultContexts := []map[string]map[string]any{
		{"common": ctxs["common"]},
		{"fake": ctxs["fake"]},
		{"words": ctxs["words"]},
	}

	// Apply default middleware
	r.Use(chiMw.RequestID)
	r.Use(middleware.LoggerMiddleware)
	r.Use(middleware.StartTimeMiddleware)
	r.Use(chiMw.Recoverer)
	r.Use(chiMw.Timeout(60 * time.Second))

	res := &Router{
		Router:    r,
		config:    loadAppConfig("."),
		contexts:  defaultContexts,
		services:  make(map[string]*ServiceItem),
		databases: make(map[string]db.DB),
	}

	for _, opt := range options {
		opt(res)
	}

	// After the options, so a config passed in through WithConfigOption picks
	// its own storage driver. Building it first bound every caller to whatever
	// app.yml happened to sit in the working directory.
	res.storage = db.NewStorage(res.config.Storage)

	if res.config.Upstream != nil {
		if err := res.config.Upstream.Validate(); err != nil {
			panic(err)
		}
	}

	if err := createUIFileStructure(res.config); err != nil {
		slog.Error("Failed to create ui file structure", "error", err)
	}

	return res
}

func (r *Router) upstreamPolicy() middleware.UpstreamPolicy {
	if r.config.Upstream == nil {
		return middleware.UpstreamPolicy{}
	}
	return middleware.UpstreamPolicy{
		AllowPrivate: r.config.Upstream.AllowPrivate,
		AllowHosts:   r.config.Upstream.AllowHosts,
	}
}

// RegisterService registers a service with the router.
// The service config must have a Name field set.
// The service mounts at cfg.Mount when set (allowing multi-segment
// prefixes like "pets/v2"), otherwise at "/<cfg.Name>".
// If a service with the same Name OR the same mount prefix is already
// registered, the call is ignored with a warning - without this guard,
// chi.Mount would panic and crash the process.
func (r *Router) RegisterService(
	cfg *config.ServiceConfig,
	handler Handler,
	opts ...HandlerOption,
) {
	r.register(cfg, func(db.DB) Handler { return handler }, opts...)
}

// RegisterHTTPHandler registers a Handler as a service.
// The handlerFactory receives the service DB and returns the handler.
// The service mounts at cfg.Mount when set (allowing multi-segment
// prefixes like "pets/v2"), otherwise at "/<cfg.Name>".
// If a service with the same Name OR the same mount prefix is already
// registered, the call is ignored with a warning - without this guard,
// chi.Mount would panic and crash the process.
func (r *Router) RegisterHTTPHandler(
	cfg *config.ServiceConfig,
	handlerFactory func(db.DB) Handler,
	opts ...HandlerOption,
) {
	r.register(cfg, handlerFactory, opts...)
}

// Config returns the app configuration
func (r *Router) Config() *config.AppConfig {
	return r.config
}

func (r *Router) GetServices() map[string]*ServiceItem {
	r.mu.RLock()
	defer r.mu.RUnlock()

	res := make(map[string]*ServiceItem, len(r.services))
	for k, v := range r.services {
		res[k] = v
	}

	return res
}

// GetDB returns the database for a specific service.
// Returns nil if the service is not registered.
func (r *Router) GetDB(serviceName string) db.DB {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.databases[serviceName]
}

// GetContexts returns the list of contexts
func (r *Router) GetContexts() []map[string]map[string]any {
	return r.contexts
}

// ServiceContext builds the ordered replacement context a service's generator
// resolves values against. When a provider is set (WithServiceContextProvider)
// it may layer extra contexts under the service's own - e.g. a brand default
// shared across API versions; otherwise it's the plain service-over-defaults
// order (service, common, fake, words).
func (r *Router) ServiceContext(serviceName string, serviceCtx []byte) []map[string]any {
	if r.serviceCtxProvider != nil {
		return r.serviceCtxProvider(serviceName, serviceCtx, r.contexts)
	}
	return contexts.LoadOrdered(serviceCtx, r.contexts)
}

func (r *Router) register(
	cfg *config.ServiceConfig,
	handlerFactory func(db.DB) Handler,
	opts ...HandlerOption,
) {
	if r.isServiceRegistered(cfg.Name) {
		slog.Warn("Service already registered, skipping", "name", cfg.Name)
		return
	}

	prefix := ServicePrefix(cfg)
	if existingName, taken := r.mountOwner(prefix); taken {
		slog.Warn("Mount path already in use, skipping",
			"name", cfg.Name, "mount", prefix, "existing", existingName)
		return
	}

	options := &handlerOptions{}
	for _, opt := range opts {
		opt(options)
	}

	// Inject the app-level default history duration (a service's history.duration
	// overrides it) and push down an app-level disable so ROUTER_HISTORY_ENABLED=false
	// stops recording for every service (a service's history.enabled overrides).
	if r.config.History != nil {
		if cfg.History == nil {
			cfg.History = &config.HistoryConfig{}
		}
		if cfg.History.Duration == 0 {
			cfg.History.Duration = r.config.History.Duration
		}
		if r.config.History.Enabled != nil && !*r.config.History.Enabled && cfg.History.Enabled == nil {
			disabled := false
			cfg.History.Enabled = &disabled
		}
	}

	// Inject the app-level default replay duration (a service's replay.duration
	// overrides it) and push down an app-level disable so ROUTER_REPLAY_ENABLED=false
	// stops recording, not just the explorer URL (a service's replay.enabled overrides).
	if r.config.Replay != nil {
		if cfg.Replay == nil {
			cfg.Replay = &config.ReplayConfig{}
		}
		if cfg.Replay.Duration == 0 {
			cfg.Replay.Duration = r.config.Replay.Duration
		}
		if r.config.Replay.Enabled != nil && !*r.config.Replay.Enabled && cfg.Replay.Enabled == nil {
			disabled := false
			cfg.Replay.Enabled = &disabled
		}
	}

	serviceDB := r.storage.NewDB(cfg.Name, cfg.History.Duration)
	handler := handlerFactory(serviceDB)
	mwParams := middleware.NewParams(cfg, serviceDB)
	if err := mwParams.SetUpstreamPolicy(r.upstreamPolicy()); err != nil {
		panic(err)
	}

	registerSubRouter := func(subRouter chi.Router) {
		// Resource resolver (must be before other middleware that read the resource path)
		subRouter.Use(middleware.CreateResourceResolverMiddleware(mwParams))

		// Config override middleware (must be before other middlewares to override config)
		subRouter.Use(middleware.CreateConfigOverrideMiddleware(mwParams))

		// Custom middleware
		for _, createMw := range options.middleware {
			subRouter.Use(createMw(mwParams))
		}

		// Standard middleware (always applied)
		subRouter.Use(middleware.CreateLatencyAndErrorMiddleware(mwParams))
		subRouter.Use(middleware.CreateReplayReadMiddleware(mwParams))
		subRouter.Use(middleware.CreateReplayWriteMiddleware(mwParams))
		subRouter.Use(middleware.CreateCacheReadMiddleware(mwParams))
		subRouter.Use(middleware.CreateUpstreamRequestMiddleware(mwParams))
		subRouter.Use(middleware.CreateCacheWriteMiddleware(mwParams))

		handler.RegisterRoutes(subRouter)
		mwParams.SetRouter(subRouter)
	}

	if prefix == "/" {
		// Root-mounted service: install as the NotFound fallback so
		// explicit routes (`/`, `/.ui`, `/.services/*`, etc.) still
		// win on exact match and the service only serves what's left.
		// chi.Mount("/") would shadow every other route.
		rootRouter := chi.NewRouter()
		registerSubRouter(rootRouter)
		r.NotFound(rootRouter.ServeHTTP)
	} else {
		r.Route(prefix, registerSubRouter)
	}

	// Skip logging for services with history disabled
	if cfg.Name != "" && !cfg.HistoryEnabled() {
		middleware.AddSkipPrefix(prefix)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.services[cfg.Name] = &ServiceItem{
		Name:    cfg.Name,
		Handler: handler,
		Config:  cfg,
	}
	r.databases[cfg.Name] = serviceDB
}

func (r *Router) isServiceRegistered(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.services[name]
	return ok
}

// mountOwner returns the name of the service already mounted at prefix,
// or ("", false) when prefix is free. Used so a second service with a
// different Name but a conflicting `mount:` override is rejected
// before chi.Mount panics on the duplicate path.
func (r *Router) mountOwner(prefix string) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for _, item := range r.services {
		if ServicePrefix(item.Config) == prefix {
			return item.Name, true
		}
	}
	return "", false
}

// HandlerOption configures service registration behavior.
type HandlerOption func(*handlerOptions)

type handlerOptions struct {
	middleware []func(*middleware.Params) func(http.Handler) http.Handler
}

// WithMiddleware prepends middleware before the built-in middleware chain.
func WithMiddleware(mw []func(*middleware.Params) func(http.Handler) http.Handler) HandlerOption {
	return func(o *handlerOptions) {
		o.middleware = mw
	}
}

type RouterOption func(*Router)

func WithConfigOption(cfg *config.AppConfig) RouterOption {
	return func(r *Router) {
		r.config = cfg
	}
}

// ServiceContextFunc builds the ordered replacement context for a service from
// its own context bytes and the router's default contexts. Returns the maps in
// resolution order (highest precedence first).
type ServiceContextFunc func(serviceName string, serviceCtx []byte, defaults []map[string]map[string]any) []map[string]any

// WithServiceContextProvider overrides how per-service replacement contexts are
// built, letting a consumer layer shared contexts (e.g. a brand default applied
// to every API version) under each service's own context.
func WithServiceContextProvider(fn ServiceContextFunc) RouterOption {
	return func(r *Router) {
		r.serviceCtxProvider = fn
	}
}

// ServicePrefix returns the URL prefix at which a service mounts. When Mount is
// set, it wins (may contain `/` for multi-segment mounts). Otherwise mounts at
// "/<Name>", or "/" for empty Name (surfaced in the UI as `.root`).
func ServicePrefix(cfg *config.ServiceConfig) string {
	if cfg.Mount != "" {
		if strings.HasPrefix(cfg.Mount, "/") {
			return cfg.Mount
		}
		return "/" + cfg.Mount
	}
	if cfg.Name == "" {
		return "/"
	}
	return "/" + cfg.Name
}

// createUIFileStructure creates the necessary directories and files
func createUIFileStructure(config *config.AppConfig) error {
	if config.DisableUI {
		return nil
	}

	paths := config.Paths
	dirs := []string{paths.Resources, paths.UI}

	for _, dir := range dirs {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			if err := os.Mkdir(dir, os.ModePerm); err != nil {
				return err
			}
		}
	}

	return nil
}

// loadAppConfig loads app config from resources/data/app.yml if it exists,
// falling back to defaults. Environment variables override file values.
func loadAppConfig(baseDir string) *config.AppConfig {
	paths := config.NewPaths(baseDir)
	appConfigPath := paths.Data + "/app.yml"

	data, err := os.ReadFile(appConfigPath)
	if err != nil {
		// File doesn't exist or can't be read - use defaults
		cfg := config.NewDefaultAppConfig(baseDir)
		if err := env.Parse(cfg); err != nil {
			slog.Error("Failed to parse env", "error", err)
		}

		if cfg.History != nil && cfg.History.Enabled != nil && !*cfg.History.Enabled {
			cfg.History.URL = ""
		}
		if cfg.Replay != nil && cfg.Replay.Enabled != nil && !*cfg.Replay.Enabled {
			cfg.Replay.URL = ""
		}
		return cfg
	}

	cfg, err := config.NewAppConfigFromBytes(data, baseDir)
	if errors.Is(err, config.ErrInvalidAllowHosts) {
		panic(fmt.Errorf("%s: %w", appConfigPath, err))
	}
	if err != nil {
		slog.Error("Failed to parse app config, using defaults", "error", err, "path", appConfigPath)
		cfg = config.NewDefaultAppConfig(baseDir)
	}

	// Environment variables override file values
	if err := env.Parse(cfg); err != nil {
		slog.Error("Failed to parse env", "error", err)
	}
	if cfg.History != nil && cfg.History.Enabled != nil && !*cfg.History.Enabled {
		cfg.History.URL = ""
	}
	if cfg.Replay != nil && cfg.Replay.Enabled != nil && !*cfg.Replay.Enabled {
		cfg.Replay.URL = ""
	}

	return cfg
}
