package cache

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNewFileStorage(t *testing.T) {
	tMatrix := []struct {
		Name    string
		Path    string
		Storage *fileStorage
	}{
		{
			Name: "EmptyPath",
			Path: "",
		},
		{
			Name: "PathDoesNotExist",
			Path: "/nonexistent/path/result.json",
		},
		{
			Name: "EmptyFile",
			Path: "testdata/empty-file",
			Storage: &fileStorage{
				path: "testdata/empty-file",
			},
		},
	}

	for _, tCase := range tMatrix {
		t.Run(tCase.Name, func(t *testing.T) {
			assert := assert.New(t)

			f := NewFileStorage(tCase.Path)
			if tCase.Storage == nil {
				assert.Nil(f, "Should not return storage")
			} else {
				assert.Equal(tCase.Storage, f, "Should return correct storage")
			}

		})
	}
}

func TestFileStorageRead(t *testing.T) {
	assert := assert.New(t)

	f := &fileStorage{
		path: "/nonexistent/path/result.json",
	}

	res, err := f.Read()
	assert.Nil(res, "Should not return a result")
	assert.ErrorContains(err, "could not read cache file", "Should fail to read file")
}
