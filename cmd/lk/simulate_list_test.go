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

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
)

func TestParseSimulationRunStatus(t *testing.T) {
	for _, tc := range []struct {
		name string
		want oapi.LivekitSimulationRunStatus
	}{
		{"running", oapi.LivekitSimulationRunStatusSTATUSRUNNING},
		{" Completed ", oapi.LivekitSimulationRunStatusSTATUSCOMPLETED},
		{"pending_upload", oapi.LivekitSimulationRunStatusSTATUSPENDINGUPLOAD},
		{"STATUS_RUNNING", oapi.LivekitSimulationRunStatusSTATUSRUNNING},
		{"status_failed", oapi.LivekitSimulationRunStatusSTATUSFAILED},
		{"\tStatus_Cancelled\n", oapi.LivekitSimulationRunStatusSTATUSCANCELLED},
	} {
		got, err := parseSimulationRunStatus(tc.name)
		require.NoError(t, err, tc.name)
		assert.Equal(t, tc.want, got, tc.name)
	}

	for _, name := range []string{"", " ", "done", "runing", "STATUS_RUNING", "unspecified", "STATUS_", "STATUS_STATUS_RUNNING", "running,failed"} {
		_, err := parseSimulationRunStatus(name)
		assert.ErrorContains(t, err, "expected one of: pending_upload, generating, running, summarizing, completed, failed, cancelled", name)
	}
}
