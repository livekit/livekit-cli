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

package public

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
)

func TestParseRole(t *testing.T) {
	for in, want := range map[string]oapi.LivekitPublicapiProjectsV1Role{
		"read":       oapi.LivekitPublicapiProjectsV1RoleROLEREAD,
		"Viewer":     oapi.LivekitPublicapiProjectsV1RoleROLEREAD,
		"1":          oapi.LivekitPublicapiProjectsV1RoleROLEREAD,
		"write":      oapi.LivekitPublicapiProjectsV1RoleROLEWRITE,
		"member":     oapi.LivekitPublicapiProjectsV1RoleROLEWRITE,
		" 2 ":        oapi.LivekitPublicapiProjectsV1RoleROLEWRITE,
		"ADMIN":      oapi.LivekitPublicapiProjectsV1RoleROLEADMIN,
		"3":          oapi.LivekitPublicapiProjectsV1RoleROLEADMIN,
		"ROLE_WRITE": oapi.LivekitPublicapiProjectsV1RoleROLEWRITE,
		"role_admin": oapi.LivekitPublicapiProjectsV1RoleROLEADMIN,
	} {
		got, err := ParseRole(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	// No write sets a pending invitee's role, and the API refuses one.
	for _, in := range []string{"invited", "0", "ROLE_UNSPECIFIED", "4", "owner", ""} {
		_, err := ParseRole(in)
		assert.EqualError(t, err, `invalid role "`+in+`" (expected one of: read, write, admin)`, in)
	}
}

func TestRoleName(t *testing.T) {
	role := func(r oapi.LivekitPublicapiProjectsV1Role) *oapi.LivekitPublicapiProjectsV1Role { return &r }
	assert.Equal(t, "", RoleName(nil))
	assert.Equal(t, "read", RoleName(role(oapi.LivekitPublicapiProjectsV1RoleROLEREAD)))
	assert.Equal(t, "write", RoleName(role(oapi.LivekitPublicapiProjectsV1RoleROLEWRITE)))
	assert.Equal(t, "admin", RoleName(role(oapi.LivekitPublicapiProjectsV1RoleROLEADMIN)))
	assert.Equal(t, "unspecified", RoleName(role(oapi.LivekitPublicapiProjectsV1RoleROLEUNSPECIFIED)))
}
