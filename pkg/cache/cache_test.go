package cache

import (
	"os"
	"testing"
	"time"

	"github.com/heathcliff26/speedtest-exporter/pkg/speedtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewCache(t *testing.T) {
	tMatrix := []struct {
		Name             string
		Persist          bool
		Path             string
		HasStorage       bool
		ShouldHaveResult bool
	}{
		{
			Name:             "EmptyPath",
			Persist:          true,
			Path:             "",
			HasStorage:       false,
			ShouldHaveResult: false,
		},
		{
			Name:             "NoPersist",
			Persist:          false,
			Path:             "testdata/result.json",
			HasStorage:       false,
			ShouldHaveResult: false,
		},
		{
			Name:             "PathDoesNotExist",
			Persist:          true,
			Path:             "/nonexistent/path/result.json",
			HasStorage:       false,
			ShouldHaveResult: false,
		},
		{
			Name:             "InvalidJSON",
			Persist:          true,
			Path:             "testdata/not-json.txt",
			HasStorage:       true,
			ShouldHaveResult: false,
		},
		{
			Name:             "InitializeFromFile",
			Persist:          true,
			Path:             "testdata/result.json",
			HasStorage:       true,
			ShouldHaveResult: true,
		},
		{
			Name:             "InitializeFromEmptyFile",
			Persist:          true,
			Path:             "testdata/empty-file",
			HasStorage:       true,
			ShouldHaveResult: false,
		},
	}

	for _, tCase := range tMatrix {
		t.Run(tCase.Name, func(t *testing.T) {
			assert := assert.New(t)
			require := require.New(t)

			var cache *Cache
			require.NotPanics(func() {
				cache = NewCache(tCase.Persist, tCase.Path, time.Minute)
			}, "Should create new cache without panic")

			if tCase.HasStorage {
				require.NotNil(cache.storage, "Should have storage")
				assert.Equal(tCase.Path, cache.storage.(*fileStorage).path, "Path should be set correctly")
			} else {
				assert.Nil(cache.storage, "Should not have storage")
			}
			assert.Equal(time.Minute, cache.cacheTime, "Cache time should be set correctly")
			if tCase.ShouldHaveResult {
				assert.NotNil(cache.cachedResult, "Cached result should be initialized")
			} else {
				assert.Nil(cache.cachedResult, "Cached result should be empty")
			}
		})
	}
}

func TestCacheNil(t *testing.T) {
	c := (*Cache)(nil)

	t.Run("Read", func(t *testing.T) {
		assert := assert.New(t)
		assert.NotPanics(func() {
			_, _ = c.Read()
		}, "Read should not panic on nil Cache")

		result, valid := c.Read()
		assert.Nil(result, "Cache should not return a result")
		assert.False(valid, "Cache should not be valid")
	})
	t.Run("Save", func(t *testing.T) {
		assert := assert.New(t)
		assert.NotPanics(func() {
			c.Save(speedtest.NewFailedSpeedtestResult())
		}, "Save should not panic on nil Cache")
	})
	t.Run("ExpiresAt", func(t *testing.T) {
		assert := assert.New(t)
		assert.NotPanics(func() {
			_ = c.ExpiresAt()
		}, "ExpiresAt should not panic on nil Cache")
		assert.Zero(c.ExpiresAt(), "Cache should return zero time")
	})
}

func TestRead(t *testing.T) {
	t.Run("EmptyCache", func(t *testing.T) {
		assert := assert.New(t)

		c := &Cache{
			cacheTime: time.Minute,
		}

		result, valid := c.Read()
		assert.Nil(result, "Should not return a result")
		assert.False(valid, "Cache should not be valid")
	})
	t.Run("ValidResult", func(t *testing.T) {
		assert := assert.New(t)

		expectedResult := speedtest.NewFailedSpeedtestResult()
		c := &Cache{
			cacheTime:    time.Minute,
			cachedResult: expectedResult,
		}

		result, valid := c.Read()
		assert.Equal(expectedResult, result, "Should return cached result")
		assert.True(valid, "Cache should be valid")
	})
	t.Run("ExpiredCache", func(t *testing.T) {
		assert := assert.New(t)

		expectedResult := speedtest.MockSpeedtestResult(time.Now().Add(-10 * time.Minute).UnixMilli())
		c := &Cache{
			cacheTime:    time.Minute,
			cachedResult: expectedResult,
		}

		result, valid := c.Read()
		assert.Equal(expectedResult, result, "Should return cached result")
		assert.False(valid, "Cache should not be valid")
	})
}

func TestSave(t *testing.T) {
	t.Run("DoNotPersist", func(t *testing.T) {
		assert := assert.New(t)

		c := &Cache{
			cacheTime: time.Minute,
		}

		expectedResult := speedtest.NewFailedSpeedtestResult()

		assert.NotPanics(func() {
			c.Save(expectedResult)
		}, "Should not call storage if it is nil")

		assert.Equal(expectedResult, c.cachedResult, "Should cache the result")
	})
	t.Run("PersistToDisk", func(t *testing.T) {
		assert := assert.New(t)
		require := require.New(t)

		path := t.TempDir() + "/cache_test_save.json"
		s := NewFileStorage(path)
		c := &Cache{
			cacheTime: time.Minute,
			storage:   s,
		}

		expectedResult := speedtest.NewFailedSpeedtestResult()
		c.Save(expectedResult)

		assert.Equal(expectedResult, c.cachedResult, "Should cache the result")

		data, err := os.ReadFile(path)
		require.NoError(err, "Cache file should be created when persist is true")

		diskResult := &speedtest.SpeedtestResult{}
		err = diskResult.UnmarshalJSON(data)
		require.NoError(err, "Should unmarshal cached result from disk")
		assert.Equal(expectedResult, diskResult, "Cached result on disk should match expected result")
	})
	t.Run("WriteError", func(t *testing.T) {
		assert := assert.New(t)

		s := &fileStorage{
			path: "/path/does/not/exist/cache.json",
		}
		c := &Cache{
			cacheTime: time.Minute,
			storage:   s,
		}

		result := speedtest.NewFailedSpeedtestResult()
		assert.NotPanics(func() {
			c.Save(result)
		}, "Save should not panic on write error")

		assert.Equal(result, c.cachedResult, "Should still cache the result in memory")
	})
}

func TestExpiresAt(t *testing.T) {
	t.Run("ResultNil", func(t *testing.T) {
		c := &Cache{
			cacheTime:    time.Minute,
			cachedResult: nil,
		}
		assert.Zero(t, c.ExpiresAt(), "Should return zero value if no result is set")
	})
	t.Run("MinimumGraceDuration", func(t *testing.T) {
		expectedResult := speedtest.NewFailedSpeedtestResult()
		c := &Cache{
			cacheTime:    time.Minute,
			cachedResult: expectedResult,
		}
		expectedExpiry := expectedResult.TimestampAsTime().Add(c.cacheTime).Add(-1 * minimumGraceDuration)

		assert.Equal(t, expectedExpiry, c.ExpiresAt(), "ExpiresAt should return expiry time minus minimum grace duration")
	})
	t.Run("DynamicGraceDuration", func(t *testing.T) {
		expectedResult := speedtest.MockSpeedtestResult(time.Now().UnixMilli())
		c := &Cache{
			cacheTime:    time.Minute,
			cachedResult: expectedResult,
		}
		expectedExpiry := expectedResult.TimestampAsTime().Add(c.cacheTime).Add(-1 * (time.Duration(expectedResult.Duration())*time.Millisecond + additionalGraceDuration))

		assert.Equal(t, expectedExpiry, c.ExpiresAt(), "ExpiresAt should return expiry time minus speedtest duration plus additional grace duration")
	})
}
