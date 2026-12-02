// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package proxy

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"time"
)

const (
	defaultWriteIdleTimeout = 60 * time.Second
	streamCopyBufferSize    = 32 << 10
	// File cache hits bound each 32 KiB sendfile(2) chunk by idleTimeout; live streams renew
	// idleTimeout per received upstream chunk (up to 32 KiB).
	sendfileChunkSize = streamCopyBufferSize
)

func resolveWriteIdleTimeout(idleTimeout time.Duration) time.Duration {
	if idleTimeout <= 0 {
		return defaultWriteIdleTimeout
	}

	return idleTimeout
}

func extendWriteDeadline(rc *http.ResponseController, idleTimeout time.Duration) error {
	if err := rc.SetWriteDeadline(time.Now().Add(idleTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}

	return nil
}

func flushResponse(rc *http.ResponseController, idleTimeout time.Duration) error {
	if err := extendWriteDeadline(rc, idleTimeout); err != nil {
		return err
	}

	if err := rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}

	return nil
}

func setResponseWriteDeadline(w http.ResponseWriter, idleTimeout time.Duration) error {
	return extendWriteDeadline(http.NewResponseController(w), resolveWriteIdleTimeout(idleTimeout))
}

func writeHTTPError(w http.ResponseWriter, msg string, code int, idleTimeout time.Duration) {
	if err := setResponseWriteDeadline(w, idleTimeout); err != nil {
		return
	}

	http.Error(w, msg, code)
}

func writeHTTPNotFound(w http.ResponseWriter, r *http.Request, idleTimeout time.Duration) {
	if err := setResponseWriteDeadline(w, idleTimeout); err != nil {
		return
	}

	http.NotFound(w, r)
}

func writeHeadOK(w http.ResponseWriter, idleTimeout time.Duration) error {
	timeout := resolveWriteIdleTimeout(idleTimeout)
	rc := http.NewResponseController(w)

	if err := extendWriteDeadline(rc, timeout); err != nil {
		return err
	}

	w.WriteHeader(http.StatusOK)

	return flushResponse(rc, timeout)
}

func primeFirstChunk(src io.Reader) ([]byte, bool, error) {
	buf := make([]byte, streamCopyBufferSize)
	emptyReads := 0

	for {
		n, err := src.Read(buf)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, false, err
		}

		if n > 0 {
			return buf[:n], errors.Is(err, io.EOF), nil
		}

		if errors.Is(err, io.EOF) {
			return nil, true, nil
		}

		emptyReads++
		if emptyReads >= maxEmptyReads {
			return nil, false, io.ErrNoProgress
		}
	}
}

func writeStreamWithIdleTimeout(
	w http.ResponseWriter,
	firstChunk []byte,
	firstEOF bool,
	src io.Reader,
	idleTimeout time.Duration,
) error {
	timeout := resolveWriteIdleTimeout(idleTimeout)
	rc := http.NewResponseController(w)

	if len(firstChunk) > 0 {
		if err := extendWriteDeadline(rc, timeout); err != nil {
			return err
		}

		written, err := w.Write(firstChunk)
		if err != nil {
			return err
		}

		if written != len(firstChunk) {
			return io.ErrShortWrite
		}

		if err := flushResponse(rc, timeout); err != nil {
			return err
		}
	}

	if firstEOF {
		return extendWriteDeadline(rc, timeout)
	}

	return copyWithWriteIdleTimeout(w, src, timeout)
}

func writeBytesWithIdleTimeout(w http.ResponseWriter, body []byte, idleTimeout time.Duration) error {
	return copyWithWriteIdleTimeout(w, bytes.NewReader(body), idleTimeout)
}

func copyWithWriteIdleTimeout(w http.ResponseWriter, src io.Reader, idleTimeout time.Duration) error {
	timeout := resolveWriteIdleTimeout(idleTimeout)
	rc := http.NewResponseController(w)

	if err := extendWriteDeadline(rc, timeout); err != nil {
		return err
	}

	if _, isFile := src.(*os.File); isFile {
		for {
			if err := extendWriteDeadline(rc, timeout); err != nil {
				return err
			}

			_, err := io.CopyN(w, src, sendfileChunkSize)
			if errors.Is(err, io.EOF) {
				return extendWriteDeadline(rc, timeout)
			}

			if err != nil {
				return err
			}
		}
	}

	buf := make([]byte, streamCopyBufferSize)

	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			if err := extendWriteDeadline(rc, timeout); err != nil {
				return err
			}

			written, writeErr := w.Write(buf[:n])
			if writeErr != nil {
				return writeErr
			}

			if written != n {
				return io.ErrShortWrite
			}
		}

		if errors.Is(readErr, io.EOF) {
			return extendWriteDeadline(rc, timeout)
		}

		if readErr != nil {
			return readErr
		}
	}
}
