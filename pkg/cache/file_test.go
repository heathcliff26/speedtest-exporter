package cache

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Note: All other functions are already covered by cache unit-tests

func TestFileStorageRead(t *testing.T) {
	assert := assert.New(t)

	f := &fileStorage{
		path: "/nonexistent/path/result.json",
	}

	res, err := f.Read()
	assert.Nil(res, "Should not return a result")
	assert.ErrorContains(err, "could not read cache file", "Should fail to read file")
}
