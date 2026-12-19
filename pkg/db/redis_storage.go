package db

import (
	"context"
	"crypto/tls"
	"fmt"
	"sync"
	"time"

	"github.com/mockzilla/mockzilla/v2/internal/envfilter"
	"github.com/mockzilla/mockzilla/v2/pkg/config"
	"github.com/redis/go-redis/v9"
)

func init() {
	RegisterDriver(Driver{Name: "redis", Factory: openRedis, Compat: redisCompat})
}

// redisCompat is generated from what the test matrix runs. Widen the matrix before widening this.
var redisCompat = Compat{
	Kind:    KindServer,
	Min:     "6.2",
	Tested:  []string{"6.2", "7.2", "8"},
	Connect: "Set the host and port, or an address in YAML. The host wins when both are set.",
	Notes:   "Valkey 8 is tested too. Other forks are not.",
	Settings: []Setting{
		{Env: "REDIS_HOST", YAML: "host", Doc: "Server host"},
		{Env: "REDIS_PORT", YAML: "port", Default: "6379", Doc: "Server port"},
		{Env: "REDIS_USERNAME", YAML: "username", Doc: "User name, for a server with ACLs"},
		{Env: "REDIS_PASSWORD", YAML: "password", Doc: "Password", IsSensitive: true},
		{Env: "REDIS_DB", YAML: "db", Default: "0", Doc: "Database number"},
		{Env: "REDIS_TLS", YAML: "tls", Default: "false", Doc: "Connect over TLS"},
	},
}

// Ensure redisStorage implements Storage interface.
var _ Storage = (*redisStorage)(nil)

// redisStorage is a shared Redis-backed storage.
type redisStorage struct {
	client *redis.Client

	mu       sync.RWMutex
	services map[string]*redisServiceDB // track service DBs for cleanup
}

// newRedisStorage creates a new shared Redis storage.
func newRedisStorage(cfg *config.RedisConfig) (*redisStorage, error) {
	if cfg == nil {
		return nil, fmt.Errorf("redis config is nil")
	}

	opts := &redis.Options{
		Addr:     cfg.GetAddress(),
		Username: cfg.Username,
		Password: cfg.Password,
		DB:       cfg.DB,
	}
	if cfg.TLS {
		opts.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}

	client := redis.NewClient(opts)

	// Test connection
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("failed to connect to redis: %w", err)
	}

	return &redisStorage{
		client:   client,
		services: make(map[string]*redisServiceDB),
	}, nil
}

// NewDB returns a DB scoped to a specific service.
func (s *redisStorage) NewDB(serviceName string, historyDuration time.Duration) DB {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Check if we already have a DB for this service
	if db, ok := s.services[serviceName]; ok {
		return db
	}

	db := &redisServiceDB{
		storage:         s,
		serviceName:     serviceName,
		historyDuration: historyDuration,
		tables:          make(map[string]*redisTable),
		history:         newRedisHistoryTable(s.client, serviceName+":history", historyDuration),
	}

	s.services[serviceName] = db
	return db
}

// Close releases resources held by the storage.
func (s *redisStorage) Close() {
	_ = s.client.Close()
}

// redisServiceDB is a service-scoped view into shared Redis storage.
type redisServiceDB struct {
	storage         *redisStorage
	serviceName     string
	historyDuration time.Duration

	mu      sync.RWMutex
	tables  map[string]*redisTable
	history *redisHistoryTable
}

// History returns the history table.
func (db *redisServiceDB) History() HistoryTable {
	return db.history
}

// Table returns a table by name, creating it if it doesn't exist.
func (db *redisServiceDB) Table(name string) Table {
	db.mu.RLock()
	t, ok := db.tables[name]
	db.mu.RUnlock()

	if ok {
		return t
	}

	db.mu.Lock()
	defer db.mu.Unlock()

	// Double-check after acquiring write lock
	if t, ok = db.tables[name]; ok {
		return t
	}

	t = newRedisTable(db.storage.client, db.serviceName, name)
	db.tables[name] = t
	return t
}

// Close releases resources (no-op for Redis service DB, storage handles cleanup).
func (db *redisServiceDB) Close() {
	// Nothing to close - the shared storage owns the Redis client
}

func openRedis(options map[string]any) (Storage, error) {
	cfg, err := ParseOptions[config.RedisConfig](options)
	if err != nil {
		return nil, fmt.Errorf("parsing redis options: %w", err)
	}

	if err := envfilter.Apply(cfg); err != nil {
		return nil, fmt.Errorf("applying redis env overrides: %w", err)
	}

	return newRedisStorage(cfg)
}
