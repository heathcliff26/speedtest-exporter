package cache

import (
	"log/slog"
	"sync"
	"time"

	"github.com/heathcliff26/speedtest-exporter/pkg/speedtest"
)

// Minimum grace period for cache.
// Ensures that if the service is monitored in intervals, new tests will be run roughly every cacheTime.
const (
	minimumGraceDuration    = 30 * time.Second
	additionalGraceDuration = 5 * time.Second
)

type storage interface {
	// Persist the result
	Write(result *speedtest.SpeedtestResult) error
	// Read the result
	Read() (*speedtest.SpeedtestResult, error)
}

type Cache struct {
	cacheTime    time.Duration
	cachedResult *speedtest.SpeedtestResult

	storage storage

	sync.RWMutex
}

// Create a new Cache instance and try to initialize it from disk if persist is true.
// If the path is not writable, the cache will not persist to disk.
// This function does not fail if it cannot read from disk, it will just log the error.
func NewCache(persist bool, path string, cacheTime time.Duration) *Cache {
	cache := &Cache{
		cacheTime: cacheTime,
	}

	if !persist || path == "" {
		return cache
	}

	cache.storage = NewFileStorage(path)
	if cache.storage == nil {
		slog.Warn("Failed to initialize cache storage, will not persist cache")
		return cache
	}

	cachedResult, err := cache.storage.Read()
	if err != nil {
		slog.Error("Failed to read cached result", slog.Any("error", err))
	}
	cache.cachedResult = cachedResult

	slog.Info("Read cache from storage")
	return cache
}

// Return the currently cached result and whether it is still valid.
// This method is safe to call even if the Cache instance is nil.
func (c *Cache) Read() (result *speedtest.SpeedtestResult, valid bool) {
	if c == nil {
		return nil, false
	}
	c.RLock()
	defer c.RUnlock()

	if c.cachedResult == nil {
		return nil, false
	}

	return c.cachedResult, c.expiresAt().After(time.Now())
}

// Save the given result to the cache.
// Attempt to persist to disk if enabled, but do not fail if it fails.
// This method is safe to call even if the Cache instance is nil.
func (c *Cache) Save(result *speedtest.SpeedtestResult) {
	if c == nil {
		return
	}
	c.Lock()
	defer c.Unlock()

	c.cachedResult = result
	if c.storage == nil {
		return
	}

	err := c.storage.Write(result)
	if err != nil {
		slog.Error("Failed to persist result in cache", slog.Any("error", err))
	}
}

// Return when the cache will expire
func (c *Cache) ExpiresAt() time.Time {
	if c == nil {
		return time.Time{}
	}
	c.RLock()
	defer c.RUnlock()

	if c.cachedResult == nil {
		return time.Time{}
	}

	return c.expiresAt()
}

// Return when the cache will expire, subtracting a grace period.
// Should be called when already verified that c is not nil and c.cachedResult is not nil.
// Assumes the caller holds at least a read lock.
func (c *Cache) expiresAt() time.Time {
	timestamp := c.cachedResult.TimestampAsTime()
	gracePeriod := time.Duration(c.cachedResult.Duration())*time.Millisecond + additionalGraceDuration
	if gracePeriod < minimumGraceDuration {
		gracePeriod = minimumGraceDuration
	}
	return timestamp.Add(c.cacheTime).Add(-1 * gracePeriod)
}
