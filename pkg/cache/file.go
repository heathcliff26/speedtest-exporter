package cache

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/heathcliff26/speedtest-exporter/pkg/speedtest"
)

type fileStorage struct {
	path string
}

func NewFileStorage(path string) Storage {
	// #nosec G302: Cache does not contain sensitive data, can be world readable
	// #nosec G304: Only called with hardcoded paths outside of testing.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		slog.Error("Failed to open cache file", slog.String("file", path), slog.Any("error", err))
		return nil
	}
	defer f.Close()

	return &fileStorage{
		path: path,
	}
}

func (f *fileStorage) Read() (*speedtest.SpeedtestResult, error) {
	data, err := os.ReadFile(f.path)
	if err != nil {
		return nil, fmt.Errorf("could not read cache file '%s: %w'", f.path, err)
	}

	if len(data) == 0 {
		slog.Debug("Cache file is empty", slog.String("path", f.path))
		return nil, nil
	}

	cachedResult := &speedtest.SpeedtestResult{}
	err = cachedResult.UnmarshalJSON(data)
	if err != nil {
		return nil, fmt.Errorf("could not unmarshal cache data from file '%s': %w", f.path, err)
	}
	return cachedResult, nil
}

func (f *fileStorage) Write(result *speedtest.SpeedtestResult) error {
	data, err := result.MarshalJSON()
	if err != nil {
		return fmt.Errorf("could not marshal result to JSON: %w", err)
	}
	// #nosec G306: Cache does not contain sensitive data, can be world readable
	err = os.WriteFile(f.path, data, 0644)
	if err != nil {
		return fmt.Errorf("could not write cache to file '%s': %w", f.path, err)
	}
	return nil
}
