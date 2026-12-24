// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package kubeerrors

import (
	"errors"
	"io"
	"strings"
	"syscall"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func IsConnectionLoss(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) {
		return true
	}

	// kubectl proxy sends upstream transport errors as plain-text HTTP 500 responses.
	// client-go preserves that text in the status cause, but the original Go error is lost.
	cause, ok := apierrors.StatusCause(err, metav1.CauseTypeUnexpectedServerResponse)

	return ok && apierrors.IsInternalError(err) && (cause.Message == "EOF" ||
		cause.Message == "unexpected EOF" || strings.HasSuffix(cause.Message, "connection reset by peer"))
}
