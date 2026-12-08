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
	"context"

	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
)

// ListWorkspaces returns one page of the workspaces the authenticated user can
// access. limit caps the page size (0 = server default); cursor requests a
// specific page. The returned nextCursor is non-empty when more pages remain.
func (c *Client) ListWorkspaces(ctx context.Context, limit int32, cursor string) (workspaces []oapi.LivekitPublicapiWorkspacesV1Workspace, nextCursor string, err error) {
	params := &oapi.WorkspaceServiceListWorkspacesParams{}
	if limit > 0 {
		params.PagePageSize = ptr(limit)
	}
	if cursor != "" {
		params.PageCursor = ptr(cursor)
	}
	resp, err := c.gen.WorkspaceServiceListWorkspacesWithResponse(ctx, params)
	if err != nil {
		return nil, "", err
	}
	if resp.JSON200 == nil {
		return nil, "", responseError(resp.StatusCode(), resp.Body)
	}
	return items(resp.JSON200.Items), pageCursor(resp.JSON200.PageInfo), nil
}

// ListAllWorkspaces returns every workspace the authenticated user can access,
// reading each page.
func (c *Client) ListAllWorkspaces(ctx context.Context) ([]oapi.LivekitPublicapiWorkspacesV1Workspace, error) {
	return allPages(func(cursor *string) ([]oapi.LivekitPublicapiWorkspacesV1Workspace, *oapi.LivekitPublicapiCommonV1PageInfo, error) {
		resp, err := c.gen.WorkspaceServiceListWorkspacesWithResponse(ctx, &oapi.WorkspaceServiceListWorkspacesParams{PageCursor: cursor})
		if err != nil {
			return nil, nil, err
		}
		if resp.JSON200 == nil {
			return nil, nil, responseError(resp.StatusCode(), resp.Body)
		}
		return items(resp.JSON200.Items), resp.JSON200.PageInfo, nil
	})
}

// GetWorkspace returns a single workspace by id.
func (c *Client) GetWorkspace(ctx context.Context, workspaceID string) (*oapi.LivekitPublicapiWorkspacesV1Workspace, error) {
	resp, err := c.gen.WorkspaceServiceGetWorkspaceWithResponse(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Workspace, "workspace")
}

// CreateWorkspace creates a workspace. organizationID is optional.
func (c *Client) CreateWorkspace(ctx context.Context, name, organizationID string) (*oapi.LivekitPublicapiWorkspacesV1Workspace, error) {
	body := oapi.WorkspaceServiceCreateWorkspaceJSONRequestBody{Name: ptr(name)}
	if organizationID != "" {
		body.OrganizationId = ptr(organizationID)
	}
	resp, err := c.gen.WorkspaceServiceCreateWorkspaceWithResponse(ctx, body)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Workspace, "workspace")
}

// UpdateWorkspace renames a workspace.
func (c *Client) UpdateWorkspace(ctx context.Context, workspaceID, name string) (*oapi.LivekitPublicapiWorkspacesV1Workspace, error) {
	resp, err := c.gen.WorkspaceServiceUpdateWorkspaceWithResponse(ctx, workspaceID, oapi.WorkspaceServiceUpdateWorkspaceJSONRequestBody{
		Name: ptr(name),
	})
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Workspace, "workspace")
}

// DeleteWorkspace deletes a workspace by id.
func (c *Client) DeleteWorkspace(ctx context.Context, workspaceID string) error {
	resp, err := c.gen.WorkspaceServiceDeleteWorkspaceWithResponse(ctx, workspaceID)
	if err != nil {
		return err
	}
	return okOrError(resp.StatusCode(), resp.Body)
}

// ListWorkspaceProjects returns one page of the projects within a workspace.
func (c *Client) ListWorkspaceProjects(ctx context.Context, workspaceID string, limit int32, cursor string) (projects []oapi.LivekitPublicapiProjectsV1Project, nextCursor string, err error) {
	params := &oapi.WorkspaceServiceListProjectsParams{}
	if limit > 0 {
		params.PagePageSize = ptr(limit)
	}
	if cursor != "" {
		params.PageCursor = ptr(cursor)
	}
	resp, err := c.gen.WorkspaceServiceListProjectsWithResponse(ctx, workspaceID, params)
	if err != nil {
		return nil, "", err
	}
	if resp.JSON200 == nil {
		return nil, "", responseError(resp.StatusCode(), resp.Body)
	}
	return items(resp.JSON200.Items), pageCursor(resp.JSON200.PageInfo), nil
}

// GetWorkspaceProject returns a project within a workspace.
func (c *Client) GetWorkspaceProject(ctx context.Context, workspaceID, projectID string) (*oapi.LivekitPublicapiProjectsV1Project, error) {
	resp, err := c.gen.WorkspaceServiceGetProjectWithResponse(ctx, workspaceID, projectID)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Project, "project")
}

// CreateWorkspaceProject creates a project with the given settings within a
// workspace.
func (c *Client) CreateWorkspaceProject(ctx context.Context, workspaceID string, settings ProjectSettings) (*oapi.LivekitPublicapiProjectsV1Project, error) {
	resp, err := c.gen.WorkspaceServiceCreateProjectWithResponse(ctx, workspaceID, settings.createRequest())
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Project, "project")
}

// UpdateWorkspaceProject updates a project within a workspace. The Public API
// has no workspace-scoped update, so it checks that the project is in the
// workspace and then updates it by id.
func (c *Client) UpdateWorkspaceProject(ctx context.Context, workspaceID, projectID string, settings ProjectSettings) (*oapi.LivekitPublicapiProjectsV1Project, error) {
	if _, err := c.GetWorkspaceProject(ctx, workspaceID, projectID); err != nil {
		return nil, err
	}
	return c.UpdateProject(ctx, projectID, settings)
}

// DeleteWorkspaceProject deletes a project within a workspace.
func (c *Client) DeleteWorkspaceProject(ctx context.Context, workspaceID, projectID string) error {
	resp, err := c.gen.WorkspaceServiceDeleteProjectWithResponse(ctx, workspaceID, projectID)
	if err != nil {
		return err
	}
	return okOrError(resp.StatusCode(), resp.Body)
}

// ListWorkspaceMembers returns every member of a workspace, reading each page.
func (c *Client) ListWorkspaceMembers(ctx context.Context, workspaceID string) ([]oapi.LivekitPublicapiWorkspacesV1WorkspaceMember, error) {
	return allPages(func(cursor *string) ([]oapi.LivekitPublicapiWorkspacesV1WorkspaceMember, *oapi.LivekitPublicapiCommonV1PageInfo, error) {
		resp, err := c.gen.WorkspaceServiceListMembersWithResponse(ctx, workspaceID, &oapi.WorkspaceServiceListMembersParams{PageCursor: cursor})
		if err != nil {
			return nil, nil, err
		}
		if resp.JSON200 == nil {
			return nil, nil, responseError(resp.StatusCode(), resp.Body)
		}
		return items(resp.JSON200.Items), resp.JSON200.PageInfo, nil
	})
}

// GetWorkspaceMember returns a single workspace member by user id.
func (c *Client) GetWorkspaceMember(ctx context.Context, workspaceID, userID string) (*oapi.LivekitPublicapiWorkspacesV1WorkspaceMember, error) {
	resp, err := c.gen.WorkspaceServiceGetMemberWithResponse(ctx, workspaceID, userID)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Member, "member")
}

// UpdateWorkspaceMember changes a workspace member's role.
func (c *Client) UpdateWorkspaceMember(ctx context.Context, workspaceID, userID string, role oapi.LivekitPublicapiProjectsV1Role) (*oapi.LivekitPublicapiWorkspacesV1WorkspaceMember, error) {
	resp, err := c.gen.WorkspaceServiceUpdateMemberWithResponse(ctx, workspaceID, userID, oapi.WorkspaceServiceUpdateMemberJSONRequestBody{
		Role: &role,
	})
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Member, "member")
}

// DeleteWorkspaceMember removes a member from a workspace and its projects,
// deletes the API keys they own there, and returns how many it deleted.
// confirmedNumKeys must be that count, as for RemoveProjectMember.
func (c *Client) DeleteWorkspaceMember(ctx context.Context, workspaceID, userID string, confirmedNumKeys uint32) (uint32, error) {
	resp, err := c.gen.WorkspaceServiceDeleteMemberWithResponse(ctx, workspaceID, userID, &oapi.WorkspaceServiceDeleteMemberParams{
		ConfirmedNumKeys: confirmedNumKeysParam(confirmedNumKeys),
	})
	if err != nil {
		return 0, err
	}
	if resp.JSON200 == nil {
		return 0, responseError(resp.StatusCode(), resp.Body)
	}
	return numKeys(resp.JSON200.NumKeys), nil
}

// ListWorkspaceInvites returns every pending invite for a workspace, reading
// each page.
func (c *Client) ListWorkspaceInvites(ctx context.Context, workspaceID string) ([]oapi.LivekitPublicapiWorkspacesV1WorkspaceInvite, error) {
	return allPages(func(cursor *string) ([]oapi.LivekitPublicapiWorkspacesV1WorkspaceInvite, *oapi.LivekitPublicapiCommonV1PageInfo, error) {
		resp, err := c.gen.WorkspaceServiceListInvitesWithResponse(ctx, workspaceID, &oapi.WorkspaceServiceListInvitesParams{PageCursor: cursor})
		if err != nil {
			return nil, nil, err
		}
		if resp.JSON200 == nil {
			return nil, nil, responseError(resp.StatusCode(), resp.Body)
		}
		return items(resp.JSON200.Items), resp.JSON200.PageInfo, nil
	})
}

// GetWorkspaceInvite returns a single workspace invite by its token.
func (c *Client) GetWorkspaceInvite(ctx context.Context, inviteToken string) (*oapi.LivekitPublicapiWorkspacesV1WorkspaceInvite, error) {
	resp, err := c.gen.WorkspaceServiceGetInviteWithResponse(ctx, inviteToken)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return requirePayload(resp.JSON200.Invite, "invite")
}

// CreateWorkspaceInvite invites an email address to a workspace at the given
// role. The response carries the generated invite token.
func (c *Client) CreateWorkspaceInvite(ctx context.Context, workspaceID, email string, role oapi.LivekitPublicapiProjectsV1Role) (*oapi.LivekitPublicapiWorkspacesV1CreateInviteResponse, error) {
	resp, err := c.gen.WorkspaceServiceCreateInviteWithResponse(ctx, workspaceID, oapi.WorkspaceServiceCreateInviteJSONRequestBody{
		Email: ptr(email),
		Role:  &role,
	})
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return resp.JSON200, nil
}

// DeleteWorkspaceInvite revokes a pending workspace invite (keyed by email).
func (c *Client) DeleteWorkspaceInvite(ctx context.Context, workspaceID, email string) error {
	resp, err := c.gen.WorkspaceServiceDeleteInviteWithResponse(ctx, workspaceID, email)
	if err != nil {
		return err
	}
	return okOrError(resp.StatusCode(), resp.Body)
}

// AnswerWorkspaceInvite accepts or declines a workspace invite by token. On
// accept the response carries the resulting membership (nil otherwise).
func (c *Client) AnswerWorkspaceInvite(ctx context.Context, inviteToken string, accept bool) (*oapi.LivekitPublicapiWorkspacesV1WorkspaceMember, error) {
	resp, err := c.gen.WorkspaceServiceAnswerInviteWithResponse(ctx, inviteToken, oapi.WorkspaceServiceAnswerInviteJSONRequestBody{
		Accept: ptr(accept),
	})
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return resp.JSON200.Member, nil
}
