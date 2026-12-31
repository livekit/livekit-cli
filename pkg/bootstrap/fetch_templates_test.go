// Copyright 2026 LiveKit, Inc.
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

package bootstrap

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type templateTransport func(*http.Request) (*http.Response, error)

func (f templateTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFetchTemplatesContextAndStatus(t *testing.T) {
	original := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = original })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	http.DefaultClient = &http.Client{Transport: templateTransport(func(req *http.Request) (*http.Response, error) {
		if req.Context() != ctx {
			t.Error("request lost caller context")
		}
		return nil, req.Context().Err()
	})}
	if _, err := FetchTemplates(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want cancellation", err)
	}
	for _, status := range []int{http.StatusOK, http.StatusNotFound, http.StatusInternalServerError} {
		http.DefaultClient = &http.Client{Transport: templateTransport(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(strings.NewReader("[]")), Header: make(http.Header)}, nil
		})}
		_, err := FetchTemplates(context.Background())
		if (err != nil) != (status != http.StatusOK) {
			t.Errorf("status %d: unexpected error %v", status, err)
		}
	}
}
