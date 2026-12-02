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
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v2/pkg/public"
	"github.com/livekit/protocol/livekit"
	lksdk "github.com/livekit/server-sdk-go/v2"
)

// The sip and number commands call the SIP API through server-sdk-go with an
// API key. As a signed-in user, they call the Public API's TelephonyService
// instead, which checks the user's role on the project itself. Each command
// takes one of the interfaces below, so its flags, request files and output
// are the same in both modes: the SDK client implements it with an API key,
// and publicSIP or publicPhoneNumbers as a signed-in user.

// sipAPI is what the sip commands call.
type sipAPI interface {
	CreateSIPInboundTrunk(ctx context.Context, req *livekit.CreateSIPInboundTrunkRequest) (*livekit.SIPInboundTrunkInfo, error)
	UpdateSIPInboundTrunk(ctx context.Context, req *livekit.UpdateSIPInboundTrunkRequest) (*livekit.SIPInboundTrunkInfo, error)
	ListSIPInboundTrunk(ctx context.Context, req *livekit.ListSIPInboundTrunkRequest) (*livekit.ListSIPInboundTrunkResponse, error)
	GetSIPInboundTrunksByIDs(ctx context.Context, ids []string) ([]*livekit.SIPInboundTrunkInfo, error)
	CreateSIPOutboundTrunk(ctx context.Context, req *livekit.CreateSIPOutboundTrunkRequest) (*livekit.SIPOutboundTrunkInfo, error)
	UpdateSIPOutboundTrunk(ctx context.Context, req *livekit.UpdateSIPOutboundTrunkRequest) (*livekit.SIPOutboundTrunkInfo, error)
	ListSIPOutboundTrunk(ctx context.Context, req *livekit.ListSIPOutboundTrunkRequest) (*livekit.ListSIPOutboundTrunkResponse, error)
	GetSIPOutboundTrunksByIDs(ctx context.Context, ids []string) ([]*livekit.SIPOutboundTrunkInfo, error)
	DeleteSIPTrunk(ctx context.Context, req *livekit.DeleteSIPTrunkRequest) (*livekit.SIPTrunkInfo, error)
	CreateSIPDispatchRule(ctx context.Context, req *livekit.CreateSIPDispatchRuleRequest) (*livekit.SIPDispatchRuleInfo, error)
	UpdateSIPDispatchRule(ctx context.Context, req *livekit.UpdateSIPDispatchRuleRequest) (*livekit.SIPDispatchRuleInfo, error)
	ListSIPDispatchRule(ctx context.Context, req *livekit.ListSIPDispatchRuleRequest) (*livekit.ListSIPDispatchRuleResponse, error)
	GetSIPDispatchRulesByIDs(ctx context.Context, ids []string) ([]*livekit.SIPDispatchRuleInfo, error)
	DeleteSIPDispatchRule(ctx context.Context, req *livekit.DeleteSIPDispatchRuleRequest) (*livekit.SIPDispatchRuleInfo, error)
	CreateSIPParticipant(ctx context.Context, req *livekit.CreateSIPParticipantRequest) (*livekit.SIPParticipantInfo, error)
	TransferSIPParticipant(ctx context.Context, req *livekit.TransferSIPParticipantRequest) (*livekit.TransferSIPParticipantResponse, error)
}

// phoneNumberAPI is what the number commands call, but list, whose paging
// differs in each mode.
type phoneNumberAPI interface {
	SearchPhoneNumbers(ctx context.Context, req *livekit.SearchPhoneNumbersRequest) (*livekit.SearchPhoneNumbersResponse, error)
	PurchasePhoneNumber(ctx context.Context, req *livekit.PurchasePhoneNumberRequest) (*livekit.PurchasePhoneNumberResponse, error)
	GetPhoneNumber(ctx context.Context, req *livekit.GetPhoneNumberRequest) (*livekit.GetPhoneNumberResponse, error)
	UpdatePhoneNumber(ctx context.Context, req *livekit.UpdatePhoneNumberRequest) (*livekit.UpdatePhoneNumberResponse, error)
	ReleasePhoneNumbers(ctx context.Context, req *livekit.ReleasePhoneNumbersRequest) (*livekit.ReleasePhoneNumbersResponse, error)
}

var (
	_ sipAPI         = (*lksdk.SIPClient)(nil)
	_ sipAPI         = (*publicSIP)(nil)
	_ phoneNumberAPI = (*lksdk.PhoneNumberClient)(nil)
	_ phoneNumberAPI = (*publicPhoneNumbers)(nil)
)

// telephonyProject resolves the signed-in user's project (--project, the
// default project, or a picker) and a Public API client for it.
func telephonyProject(ctx context.Context, cmd *cli.Command) (*public.Client, string, error) {
	client, conf, user, err := newCloudAPIClient(cmd)
	if err != nil {
		return nil, "", err
	}
	projectID, err := resolveProjectRef(ctx, cmd, conf, user, "")
	if err != nil {
		return nil, "", err
	}
	return client, projectID, nil
}

// refuseUnderUserAuth is the Before of a hidden legacy SIP command, which the
// Public API has no RPC for: as a signed-in user it points to the command that
// replaces it.
func refuseUnderUserAuth(use string) cli.BeforeFunc {
	return func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
		if userAuthEnabled(cmd) {
			return nil, fmt.Errorf("%s isn't available to a signed-in user; use %s, or pass --legacy-auth to run it with an API key", cmd.Name, use)
		}
		return nil, nil
	}
}

// publicSIP is sipAPI on the Public API, for one project.
type publicSIP struct {
	client    *public.Client
	projectID string
}

func (p *publicSIP) CreateSIPInboundTrunk(ctx context.Context, req *livekit.CreateSIPInboundTrunkRequest) (*livekit.SIPInboundTrunkInfo, error) {
	info, err := p.client.CreateSIPInboundTrunk(ctx, p.projectID, req.GetTrunk())
	return info, cloudAPIError(err)
}

func (p *publicSIP) UpdateSIPInboundTrunk(ctx context.Context, req *livekit.UpdateSIPInboundTrunkRequest) (*livekit.SIPInboundTrunkInfo, error) {
	info, err := p.client.UpdateSIPInboundTrunk(ctx, p.projectID, req)
	return info, cloudAPIError(err)
}

// ListSIPInboundTrunk lists the trunks with trunk_ids, when it is set, by
// getting each (see listByIDs); otherwise the trunks that match numbers.
func (p *publicSIP) ListSIPInboundTrunk(ctx context.Context, req *livekit.ListSIPInboundTrunkRequest) (*livekit.ListSIPInboundTrunkResponse, error) {
	if ids := req.GetTrunkIds(); len(ids) > 0 {
		items, err := listByIDs(ctx, p.projectID, ids, len(req.GetNumbers()) > 0, p.client.GetSIPInboundTrunk)
		return &livekit.ListSIPInboundTrunkResponse{Items: items}, err
	}
	items, err := p.client.ListSIPInboundTrunks(ctx, p.projectID, req.GetNumbers())
	if err != nil {
		return nil, cloudAPIError(err)
	}
	return &livekit.ListSIPInboundTrunkResponse{Items: items}, nil
}

func (p *publicSIP) GetSIPInboundTrunksByIDs(ctx context.Context, ids []string) ([]*livekit.SIPInboundTrunkInfo, error) {
	return getEach(ctx, p.projectID, ids, p.client.GetSIPInboundTrunk)
}

func (p *publicSIP) CreateSIPOutboundTrunk(ctx context.Context, req *livekit.CreateSIPOutboundTrunkRequest) (*livekit.SIPOutboundTrunkInfo, error) {
	info, err := p.client.CreateSIPOutboundTrunk(ctx, p.projectID, req.GetTrunk())
	return info, cloudAPIError(err)
}

func (p *publicSIP) UpdateSIPOutboundTrunk(ctx context.Context, req *livekit.UpdateSIPOutboundTrunkRequest) (*livekit.SIPOutboundTrunkInfo, error) {
	info, err := p.client.UpdateSIPOutboundTrunk(ctx, p.projectID, req)
	return info, cloudAPIError(err)
}

// ListSIPOutboundTrunk lists as ListSIPInboundTrunk does.
func (p *publicSIP) ListSIPOutboundTrunk(ctx context.Context, req *livekit.ListSIPOutboundTrunkRequest) (*livekit.ListSIPOutboundTrunkResponse, error) {
	if ids := req.GetTrunkIds(); len(ids) > 0 {
		items, err := listByIDs(ctx, p.projectID, ids, len(req.GetNumbers()) > 0, p.client.GetSIPOutboundTrunk)
		return &livekit.ListSIPOutboundTrunkResponse{Items: items}, err
	}
	items, err := p.client.ListSIPOutboundTrunks(ctx, p.projectID, req.GetNumbers())
	if err != nil {
		return nil, cloudAPIError(err)
	}
	return &livekit.ListSIPOutboundTrunkResponse{Items: items}, nil
}

func (p *publicSIP) GetSIPOutboundTrunksByIDs(ctx context.Context, ids []string) ([]*livekit.SIPOutboundTrunkInfo, error) {
	return getEach(ctx, p.projectID, ids, p.client.GetSIPOutboundTrunk)
}

// DeleteSIPTrunk deletes a trunk of either kind by its ID, as the SIP API
// does: `lk sip inbound delete` and `lk sip outbound delete` share it. The
// Public API names the kind, so an ID that isn't an inbound trunk is tried as
// an outbound one. An ID that is neither is NotFound "trunk not found", not
// the outbound try's "outbound trunk not found", which would misname the kind
// for `lk sip inbound delete`.
func (p *publicSIP) DeleteSIPTrunk(ctx context.Context, req *livekit.DeleteSIPTrunkRequest) (*livekit.SIPTrunkInfo, error) {
	id := req.GetSipTrunkId()
	err := p.client.DeleteSIPInboundTrunk(ctx, p.projectID, id)
	if public.IsNotFound(err) {
		err = p.client.DeleteSIPOutboundTrunk(ctx, p.projectID, id)
		if public.IsNotFound(err) {
			err = &public.APIError{Status: http.StatusNotFound, Message: "trunk not found"}
		}
	}
	if err != nil {
		return nil, cloudAPIError(err)
	}
	return &livekit.SIPTrunkInfo{SipTrunkId: id}, nil
}

// CreateSIPDispatchRule takes the rule from dispatch_rule, or from the
// request's deprecated top-level fields, as the SIP API does, so an older
// request file still works.
func (p *publicSIP) CreateSIPDispatchRule(ctx context.Context, req *livekit.CreateSIPDispatchRuleRequest) (*livekit.SIPDispatchRuleInfo, error) {
	info, err := p.client.CreateSIPDispatchRule(ctx, p.projectID, req.DispatchRuleInfo())
	return info, cloudAPIError(err)
}

func (p *publicSIP) UpdateSIPDispatchRule(ctx context.Context, req *livekit.UpdateSIPDispatchRuleRequest) (*livekit.SIPDispatchRuleInfo, error) {
	info, err := p.client.UpdateSIPDispatchRule(ctx, p.projectID, req)
	return info, cloudAPIError(err)
}

// ListSIPDispatchRule lists the rules with dispatch_rule_ids, when it is
// set, by getting each (see listByIDs); otherwise the rules for trunk_ids.
func (p *publicSIP) ListSIPDispatchRule(ctx context.Context, req *livekit.ListSIPDispatchRuleRequest) (*livekit.ListSIPDispatchRuleResponse, error) {
	if ids := req.GetDispatchRuleIds(); len(ids) > 0 {
		items, err := listByIDs(ctx, p.projectID, ids, len(req.GetTrunkIds()) > 0, p.client.GetSIPDispatchRule)
		return &livekit.ListSIPDispatchRuleResponse{Items: items}, err
	}
	items, err := p.client.ListSIPDispatchRules(ctx, p.projectID, req.GetTrunkIds())
	if err != nil {
		return nil, cloudAPIError(err)
	}
	return &livekit.ListSIPDispatchRuleResponse{Items: items}, nil
}

func (p *publicSIP) GetSIPDispatchRulesByIDs(ctx context.Context, ids []string) ([]*livekit.SIPDispatchRuleInfo, error) {
	return getEach(ctx, p.projectID, ids, p.client.GetSIPDispatchRule)
}

// getEach gets each of ids with the Public API's Get. Unlike server-sdk-go's
// GetSIP...ByIDs, which read through the SIP API's list and leave a nil slot
// for an ID it doesn't have, a missing ID is the API's NotFound.
func getEach[T any](ctx context.Context, projectID string, ids []string, get func(ctx context.Context, projectID, id string) (*T, error)) ([]*T, error) {
	out := make([]*T, len(ids))
	for i, id := range ids {
		item, err := get(ctx, projectID, id)
		if err != nil {
			return nil, cloudAPIError(err)
		}
		out[i] = item
	}
	return out, nil
}

// listByIDs is a SIP API list by IDs: the Public API's list has no ID
// filter, so it gets each ID (see getEach). The SIP API applies the list's
// other filter too, which a get can't, so a list with both is refused.
func listByIDs[T any](ctx context.Context, projectID string, ids []string, filtered bool, get func(ctx context.Context, projectID, id string) (*T, error)) ([]*T, error) {
	if filtered {
		return nil, errors.New("as a signed-in user, a SIP list takes IDs or a filter, not both")
	}
	return getEach(ctx, projectID, ids, get)
}

func (p *publicSIP) DeleteSIPDispatchRule(ctx context.Context, req *livekit.DeleteSIPDispatchRuleRequest) (*livekit.SIPDispatchRuleInfo, error) {
	if err := p.client.DeleteSIPDispatchRule(ctx, p.projectID, req.GetSipDispatchRuleId()); err != nil {
		return nil, cloudAPIError(err)
	}
	return &livekit.SIPDispatchRuleInfo{SipDispatchRuleId: req.GetSipDispatchRuleId()}, nil
}

// CreateSIPParticipant's error unwraps to the far end's SIP status, when it
// sent one, so createSIPParticipant prints it in both modes.
func (p *publicSIP) CreateSIPParticipant(ctx context.Context, req *livekit.CreateSIPParticipantRequest) (*livekit.SIPParticipantInfo, error) {
	info, err := p.client.CreateSIPParticipant(ctx, p.projectID, req)
	return info, cloudAPIError(err)
}

func (p *publicSIP) TransferSIPParticipant(ctx context.Context, req *livekit.TransferSIPParticipantRequest) (*livekit.TransferSIPParticipantResponse, error) {
	res, err := p.client.TransferSIPParticipant(ctx, p.projectID, req)
	return res, cloudAPIError(err)
}

// publicPhoneNumbers is phoneNumberAPI on the Public API, for one project. The
// Public API buys and releases one number for each call, so a request for
// several makes one call for each, in order, and stops at the first failure.
type publicPhoneNumbers struct {
	client    *public.Client
	projectID string
}

func (p *publicPhoneNumbers) SearchPhoneNumbers(ctx context.Context, req *livekit.SearchPhoneNumbersRequest) (*livekit.SearchPhoneNumbersResponse, error) {
	items, err := p.client.SearchPhoneNumbers(ctx, p.projectID, req.GetCountryCode(), req.GetAreaCode(), req.GetLimit())
	if err != nil {
		return nil, cloudAPIError(err)
	}
	return &livekit.SearchPhoneNumbersResponse{Items: items}, nil
}

func (p *publicPhoneNumbers) PurchasePhoneNumber(ctx context.Context, req *livekit.PurchasePhoneNumberRequest) (*livekit.PurchasePhoneNumberResponse, error) {
	res := &livekit.PurchasePhoneNumberResponse{}
	for _, e164 := range req.GetPhoneNumbers() {
		number, err := p.client.PurchasePhoneNumber(ctx, p.projectID, e164, req.GetSipDispatchRuleId())
		if err != nil {
			return nil, partialError("purchased", numbersOf(res.PhoneNumbers), e164, cloudAPIError(err))
		}
		res.PhoneNumbers = append(res.PhoneNumbers, number)
	}
	return res, nil
}

func (p *publicPhoneNumbers) GetPhoneNumber(ctx context.Context, req *livekit.GetPhoneNumberRequest) (*livekit.GetPhoneNumberResponse, error) {
	number, err := p.client.GetPhoneNumber(ctx, p.projectID, cmp.Or(req.GetId(), req.GetPhoneNumber()))
	if err != nil {
		return nil, cloudAPIError(err)
	}
	return &livekit.GetPhoneNumberResponse{PhoneNumber: number}, nil
}

func (p *publicPhoneNumbers) UpdatePhoneNumber(ctx context.Context, req *livekit.UpdatePhoneNumberRequest) (*livekit.UpdatePhoneNumberResponse, error) {
	number, err := p.client.UpdatePhoneNumber(ctx, p.projectID, cmp.Or(req.GetId(), req.GetPhoneNumber()), req.Name, req.SipDispatchRuleId)
	if err != nil {
		return nil, cloudAPIError(err)
	}
	return &livekit.UpdatePhoneNumberResponse{PhoneNumber: number}, nil
}

func (p *publicPhoneNumbers) ReleasePhoneNumbers(ctx context.Context, req *livekit.ReleasePhoneNumbersRequest) (*livekit.ReleasePhoneNumbersResponse, error) {
	refs := append(append([]string(nil), req.GetIds()...), req.GetPhoneNumbers()...)
	var released []string
	for _, ref := range refs {
		if err := p.client.ReleasePhoneNumber(ctx, p.projectID, ref); err != nil {
			return nil, partialError("released", released, ref, cloudAPIError(err))
		}
		released = append(released, ref)
	}
	return &livekit.ReleasePhoneNumbersResponse{}, nil
}

// partialError is err for a call on failed, which names the numbers that
// the earlier calls already did (purchased or released), if any.
func partialError(did string, done []string, failed string, err error) error {
	if len(done) == 0 {
		return fmt.Errorf("%s: %w", failed, err)
	}
	return fmt.Errorf("%s %s, then %s failed: %w", did, strings.Join(done, ", "), failed, err)
}

func numbersOf(numbers []*livekit.PhoneNumber) []string {
	out := make([]string, len(numbers))
	for i, n := range numbers {
		out[i] = n.GetE164Format()
	}
	return out
}
