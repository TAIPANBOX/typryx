package wardryxproxy

import (
	"errors"
	"io"
)

// The scanner is not built yet: this commit carries the tests that define it,
// so they can be seen failing in CI before the implementation lands.

var (
	errTooLarge  = errors.New("too large")
	errMalformed = errors.New("malformed")
)

type scanResult struct {
	Body    []byte
	SawArgs bool
	Args    []byte
	Over    bool
}

func scanDecide(r io.Reader, limit int64, outLimit, argsCap int) (scanResult, error) {
	return scanResult{}, errMalformed
}

const (
	maxScanDepth       = 10000
	maxMatchedKeyBytes = 64
)
