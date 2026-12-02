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

package app

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type deadlineRecordingResponseWriter struct {
	header      http.Header
	body        bytes.Buffer
	statusCode  int
	deadline    time.Time
	deadlineErr error
	deadlineSet bool
}

func (w *deadlineRecordingResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}

	return w.header
}

func (w *deadlineRecordingResponseWriter) WriteHeader(code int) {
	w.statusCode = code
}

func (w *deadlineRecordingResponseWriter) Write(p []byte) (int, error) {
	return w.body.Write(p)
}

func (w *deadlineRecordingResponseWriter) SetWriteDeadline(t time.Time) error {
	w.deadlineSet = true
	w.deadline = t

	return w.deadlineErr
}

func TestBuildServer_ConfiguresTimeoutsAndHandlerDeadlines(t *testing.T) {
	prevMux := http.DefaultServeMux
	mux := http.NewServeMux()
	http.DefaultServeMux = mux

	t.Cleanup(func() { http.DefaultServeMux = prevMux })

	srv := BuildServer()

	require.Zero(t, srv.WriteTimeout, "hard wall-clock WriteTimeout kills active package streams")
	require.Equal(t, 10*time.Second, srv.ReadHeaderTimeout)
	require.Equal(t, 30*time.Second, srv.ReadTimeout)
	require.Equal(t, 60*time.Second, srv.IdleTimeout)

	for _, path := range []string{"/healthz", "/metrics"} {
		t.Run(path, func(t *testing.T) {
			before := time.Now()
			rec := &deadlineRecordingResponseWriter{}
			req := httptest.NewRequest(http.MethodGet, path, nil)

			mux.ServeHTTP(rec, req)

			require.True(t, rec.deadlineSet)
			require.WithinDuration(t, before.Add(60*time.Second), rec.deadline, 5*time.Second)
			require.NotEmpty(t, rec.body.Bytes())
		})
	}
}

func TestWithWriteDeadline_AbortsOnNonUnsupportedError(t *testing.T) {
	called := false
	h := withWriteDeadline(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		_, _ = w.Write([]byte("ok"))
	}), time.Second)

	rec := &deadlineRecordingResponseWriter{deadlineErr: errors.New("conn closed")}
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)

	h.ServeHTTP(rec, req)

	require.True(t, rec.deadlineSet)
	require.False(t, called)
	require.Empty(t, rec.body.Bytes())
}
