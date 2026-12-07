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
	"fmt"
	"strings"

	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
)

// ParseRole resolves the --role flag to the role the API takes. It accepts
// read, write or admin in any case, with or without the ROLE_ prefix that
// --json prints, or 1, 2 or 3. "viewer" is an alias for read, "member" for
// write.
func ParseRole(s string) (oapi.LivekitPublicapiProjectsV1Role, error) {
	switch strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "role_") {
	case "read", "viewer", "1":
		return oapi.LivekitPublicapiProjectsV1RoleROLEREAD, nil
	case "write", "member", "2":
		return oapi.LivekitPublicapiProjectsV1RoleROLEWRITE, nil
	case "admin", "3":
		return oapi.LivekitPublicapiProjectsV1RoleROLEADMIN, nil
	default:
		return "", fmt.Errorf("invalid role %q (expected one of: read, write, admin)", s)
	}
}

// RoleName renders a role for a table in the words of the --role flag: the
// API name without its ROLE_ prefix, in lowercase. Empty for nil.
func RoleName(v *oapi.LivekitPublicapiProjectsV1Role) string {
	if v == nil {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(string(*v), "ROLE_"))
}
