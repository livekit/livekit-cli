// Copyright 2024 LiveKit, Inc.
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
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/util"
	"github.com/livekit/protocol/livekit"
	"github.com/livekit/protocol/logger"
	lksdk "github.com/livekit/server-sdk-go/v2"
)

var (
	PhoneNumberCommands = []*cli.Command{
		{
			Name:   "number",
			Usage:  "Manage phone numbers",
			Hidden: false,
			Commands: []*cli.Command{
				{
					Name:   "search",
					Usage:  "Search available phone numbers in inventory",
					Action: searchPhoneNumbers,
					Flags: []cli.Flag{
						&cli.StringFlag{
							Name:  "country-code",
							Usage: "Filter by country code (e.g., \"US\", \"CA\")",
						},
						&cli.StringFlag{
							Name:  "area-code",
							Usage: "Filter by area code (e.g., \"415\")",
						},
						&cli.IntFlag{
							Name:  "limit",
							Usage: "Maximum number of results (default: 50)",
							Value: 50,
						},
						jsonFlag,
					},
				},
				{
					Name:        "purchase",
					Usage:       "Purchase phone numbers from inventory",
					Description: "Asks before it purchases. Where lk can't ask (a script, CI, a coding agent), pass --yes.",
					Action:      purchasePhoneNumbers,
					Flags: []cli.Flag{
						&cli.StringSliceFlag{
							Name:     "numbers",
							Usage:    "Phone numbers to purchase (e.g., \"+1234567890\", \"+1234567891\")",
							Required: true,
						},
						&cli.StringFlag{
							Name:  "sip-dispatch-rule-id",
							Usage: "SIP dispatch rule ID to apply to all purchased numbers. The rule must list its trunks or phone numbers; a rule that lists none already applies to every number",
						},
						jsonFlag,
					},
				},
				{
					Name:   "list",
					Usage:  "List phone numbers for a project",
					Action: listPhoneNumbers,
					Flags: []cli.Flag{
						&cli.IntFlag{
							Name:  "limit",
							Usage: "Maximum number of results per page (default: 50)",
							Value: 50,
						},
						&cli.IntFlag{
							Name:  "offset",
							Usage: "Offset for pagination (default: 0)",
							Value: 0,
						},
						// user-auth only: the Public API pages by cursor.
						&cli.StringFlag{
							Name:  "cursor",
							Usage: "Page `CURSOR` that a previous page printed (signed-in users only; not with an API key)",
						},
						&cli.StringSliceFlag{
							Name:  "status",
							Usage: "Filter by status(es) (active, pending, released, offline; default: active and offline). Multiple values can be specified.",
						},
						&cli.StringFlag{
							Name:  "sip-dispatch-rule-id",
							Usage: "Filter by SIP dispatch rule ID",
						},
						jsonFlag,
					},
				},
				{
					Name:   "get",
					Usage:  "Get a phone number from a project",
					Action: getPhoneNumber,
					Flags: []cli.Flag{
						&cli.StringFlag{
							Name:  "id",
							Usage: "Use phone number ID for direct lookup",
						},
						&cli.StringFlag{
							Name:  "number",
							Usage: "Use phone number string for lookup",
						},
						jsonFlag,
					},
					ArgsUsage: "Either --id or --number must be provided",
				},
				{
					Name:   "update",
					Usage:  "Update a phone number in a project",
					Action: updatePhoneNumber,
					Flags: []cli.Flag{
						&cli.StringFlag{
							Name:  "id",
							Usage: "Use phone number ID for direct lookup",
						},
						&cli.StringFlag{
							Name:  "number",
							Usage: "Use phone number string for lookup",
						},
						&cli.StringFlag{
							Name:  "sip-dispatch-rule-id",
							Usage: "SIP dispatch rule ID to assign to the phone number. The rule must list its trunks or phone numbers; a rule that lists none already applies to every number",
						},
						&cli.StringFlag{
							Name:  "name",
							Usage: "Sets a new `NAME` for the phone number",
						},
						jsonFlag,
					},
					ArgsUsage: "Either --id or --number must be provided",
				},
				{
					Name:        "release",
					Usage:       "Release phone numbers",
					Description: "Asks before it releases. Where lk can't ask (a script, CI, a coding agent), pass --yes.",
					Action:      releasePhoneNumbers,
					Flags: []cli.Flag{
						&cli.StringSliceFlag{
							Name:  "ids",
							Usage: "Use phone number IDs for direct lookup",
						},
						&cli.StringSliceFlag{
							Name:  "numbers",
							Usage: "Use phone number strings for lookup",
						},
					},
					ArgsUsage: "Either --ids or --numbers must be provided",
				},
			},
		},
	}
)

// createPhoneNumberClient returns the phone number API: server-sdk-go's
// client with an API key, or the Public API as a signed-in user.
func createPhoneNumberClient(ctx context.Context, cmd *cli.Command) (phoneNumberAPI, error) {
	if userAuthEnabled(cmd) {
		client, projectID, err := telephonyProject(ctx, cmd)
		if err != nil {
			return nil, err
		}
		return &publicPhoneNumbers{client: client, projectID: projectID}, nil
	}
	return createPhoneNumberSDKClient(ctx, cmd)
}

// createPhoneNumberSDKClient returns server-sdk-go's phone number client.
func createPhoneNumberSDKClient(ctx context.Context, cmd *cli.Command) (*lksdk.PhoneNumberClient, error) {
	_, err := requireProjectForSDK(ctx, cmd)
	if err != nil {
		return nil, err
	}

	logger.Debugw("phone number client", "service-url", project.URL)
	return lksdk.NewPhoneNumberClient(project.URL, project.APIKey, project.APISecret, withDefaultClientOpts(project)...), nil
}

func searchPhoneNumbers(ctx context.Context, cmd *cli.Command) error {
	client, err := createPhoneNumberClient(ctx, cmd)
	if err != nil {
		return err
	}

	req := &livekit.SearchPhoneNumbersRequest{}
	if val := cmd.String("country-code"); val != "" {
		req.CountryCode = val
	}
	if val := cmd.String("area-code"); val != "" {
		req.AreaCode = &val
	}
	limit, err := int32Flag(cmd, "limit")
	if err != nil {
		return err
	}
	if limit != 0 {
		req.Limit = &limit
	}

	// Define the column headers
	headers := []string{
		"E164", "Country", "Area Code", "Type", "Locality", "Region", "Capabilities",
	}

	// Define the row formatter
	rowFormatter := func(item *livekit.PhoneNumber) []string {
		return []string{
			item.E164Format,
			item.CountryCode,
			item.AreaCode,
			strings.TrimPrefix(item.NumberType.String(), "PHONE_NUMBER_TYPE_"),
			item.Locality,
			item.Region,
			strings.Join(item.Capabilities, ","),
		}
	}

	return listAndPrint(ctx, cmd, client.SearchPhoneNumbers, req, headers, rowFormatter)
}

func purchasePhoneNumbers(ctx context.Context, cmd *cli.Command) error {
	phoneNumbers := cmd.StringSlice("numbers")
	if len(phoneNumbers) == 0 {
		return fmt.Errorf("at least one phone number must be provided")
	}

	// A purchase spends money, so it is agreed to: in a terminal by
	// answering, and otherwise with --yes. A run that can't ask stops here,
	// before any request.
	refusal := fmt.Sprintf("this purchases %s (%s), which the project is billed for",
		phoneNumbersCount(len(phoneNumbers)), strings.Join(phoneNumbers, ", "))
	if err := requireYesIfCantAsk(cmd, refusal); err != nil {
		return err
	}

	client, err := createPhoneNumberClient(ctx, cmd)
	if err != nil {
		return err
	}

	if err := confirmAction(ctx, cmd.Bool("yes"),
		fmt.Sprintf("Purchase %s?", strings.Join(phoneNumbers, ", ")),
		"The project is billed for a purchased number until it is released.",
		refusal); err != nil {
		return err
	}

	dispatchRuleID := cmd.String("sip-dispatch-rule-id")

	req := &livekit.PurchasePhoneNumberRequest{
		PhoneNumbers: phoneNumbers,
	}
	if dispatchRuleID != "" {
		req.SipDispatchRuleId = &dispatchRuleID
	}

	resp, err := client.PurchasePhoneNumber(ctx, req)
	if err != nil {
		return err
	}

	if cmd.Bool("json") {
		util.PrintJSON(resp)
		return nil
	}

	out.Resultf("Successfully purchased %s:\n", phoneNumbersCount(len(resp.PhoneNumbers)))
	for _, phoneNumber := range resp.PhoneNumbers {
		ruleInfo := ""
		if len(phoneNumber.SipDispatchRuleIds) > 0 {
			ruleInfo = fmt.Sprintf(" (SIP Dispatch Rules: %s)", strings.Join(phoneNumber.SipDispatchRuleIds, ", "))
		}
		out.Resultf("  %s (%s) - %s%s\n", phoneNumber.E164Format, phoneNumber.Id, strings.TrimPrefix(phoneNumber.Status.String(), "PHONE_NUMBER_STATUS_"), ruleInfo)
	}

	return nil
}

// phoneNumberListModeFlags: the API-key list pages by --offset, and the
// Public API by --cursor.
var phoneNumberListModeFlags = authModeFlags{
	legacyOnly:   []string{"offset"},
	userAuthOnly: []string{"cursor"},
}

func listPhoneNumbers(ctx context.Context, cmd *cli.Command) error {
	if err := phoneNumberListModeFlags.validate(cmd); err != nil {
		return err
	}
	if userAuthEnabled(cmd) {
		return cloudListPhoneNumbers(ctx, cmd)
	}
	client, err := createPhoneNumberSDKClient(ctx, cmd)
	if err != nil {
		return err
	}

	req := &livekit.ListPhoneNumbersRequest{}
	limit, err := int32Flag(cmd, "limit")
	if err != nil {
		return err
	}
	offset, err := int32Flag(cmd, "offset")
	if err != nil {
		return err
	}

	// Encode offset and limit into a page token for pagination
	// Even if offset is 0, we encode it to include the limit in the token
	pageToken, err := livekit.EncodeTokenPagination(offset, limit)
	if err != nil {
		return fmt.Errorf("failed to encode pagination token: %w", err)
	}
	req.PageToken = pageToken

	statuses, err := phoneNumberStatuses(cmd.StringSlice("status"))
	if err != nil {
		return err
	}
	req.Statuses = statuses
	if val := cmd.String("sip-dispatch-rule-id"); val != "" {
		req.SipDispatchRuleId = &val
	}

	return listAndPrint(ctx, cmd, func(ctx context.Context, req *livekit.ListPhoneNumbersRequest) (*livekit.ListPhoneNumbersResponse, error) {
		resp, err := client.ListPhoneNumbers(ctx, req)
		if err != nil || cmd.Bool("json") {
			return resp, err
		}

		out.Resultf("Total phone numbers: %d", resp.TotalCount)
		if resp.OfflineCount > 0 {
			out.Resultf(" (%d offline)", resp.OfflineCount)
		}
		out.Resultf("\n")

		// Show pagination info
		if offset > 0 {
			out.Resultf("Showing results from offset %d\n", offset)
		}
		if resp.NextPageToken != nil {
			nextOffset, _, err := livekit.DecodeTokenPagination(resp.NextPageToken)
			if err == nil {
				out.Resultf("More results available. Use --offset %d to see the next page.\n", nextOffset)
			}
		}
		return resp, nil
	}, req, phoneNumberListHeaders, phoneNumberListRow)
}

// cloudListPhoneNumbers prints one page of the project's phone numbers from
// the Public API, newest first, with the command for the next page. --limit
// is the page size, as with an API key.
func cloudListPhoneNumbers(ctx context.Context, cmd *cli.Command) error {
	statuses, err := phoneNumberStatuses(cmd.StringSlice("status"))
	if err != nil {
		return err
	}
	limit, err := int32Flag(cmd, "limit")
	if err != nil {
		return err
	}
	client, projectID, err := telephonyProject(ctx, cmd)
	if err != nil {
		return err
	}
	numbers, next, err := client.ListPhoneNumbers(ctx, projectID, public.PhoneNumberListOptions{
		Statuses:          statuses,
		SipDispatchRuleID: cmd.String("sip-dispatch-rule-id"),
		PageSize:          limit,
		Cursor:            cmd.String("cursor"),
	})
	if err != nil {
		return cloudAPIError(err)
	}
	return util.RenderPage(out, cmd.Bool("json"), numbers, next, "No phone numbers found.", phoneNumberListHeaders, phoneNumberListRow)
}

// phoneNumberStatuses parses --status values, such as active.
func phoneNumberStatuses(names []string) ([]livekit.PhoneNumberStatus, error) {
	var statuses []livekit.PhoneNumberStatus
	for _, status := range names {
		statusValue, ok := livekit.PhoneNumberStatus_value["PHONE_NUMBER_STATUS_"+strings.ToUpper(status)]
		if !ok {
			return nil, fmt.Errorf("invalid status: %s", status)
		}
		statuses = append(statuses, livekit.PhoneNumberStatus(statusValue))
	}
	return statuses, nil
}

var phoneNumberListHeaders = []string{
	"ID", "E164", "Country", "Area Code", "Type", "Locality", "Region", "Capabilities", "Status", "Inbound", "Outbound", "SIP Dispatch Rules",
}

func phoneNumberListRow(item *livekit.PhoneNumber) []string {
	dispatchRulesStr := ""
	if len(item.SipDispatchRuleIds) > 0 {
		dispatchRulesStr = strings.Join(item.SipDispatchRuleIds, ", ")
	} else {
		dispatchRulesStr = "-"
	}
	statusIn := ""
	if st := item.InboundStatus; st != livekit.PhoneNumberInboundStatus_PHONE_NUMBER_IN_STATUS_UNSPECIFIED {
		statusIn = strings.TrimPrefix(st.String(), "PHONE_NUMBER_IN_STATUS_")
	}
	statusOut := ""
	if st := item.OutboundStatus; st != livekit.PhoneNumberOutboundStatus_PHONE_NUMBER_OUT_STATUS_UNSPECIFIED {
		statusOut = strings.TrimPrefix(st.String(), "PHONE_NUMBER_OUT_STATUS_")
	}
	return []string{
		item.Id,
		item.E164Format,
		item.CountryCode,
		item.AreaCode,
		strings.TrimPrefix(item.NumberType.String(), "PHONE_NUMBER_TYPE_"),
		item.Locality,
		item.Region,
		strings.Join(item.Capabilities, ","),
		strings.TrimPrefix(item.Status.String(), "PHONE_NUMBER_STATUS_"),
		statusIn,
		statusOut,
		dispatchRulesStr,
	}
}

func getPhoneNumber(ctx context.Context, cmd *cli.Command) error {
	client, err := createPhoneNumberClient(ctx, cmd)
	if err != nil {
		return err
	}

	id := cmd.String("id")
	phoneNumber := cmd.String("number")

	if id == "" && phoneNumber == "" {
		return fmt.Errorf("either --id or --number must be provided")
	}
	if id != "" && phoneNumber != "" {
		return fmt.Errorf("only one of --id or --number can be provided")
	}

	req := &livekit.GetPhoneNumberRequest{}
	if id != "" {
		req.Id = &id
	} else {
		req.PhoneNumber = &phoneNumber
	}

	resp, err := client.GetPhoneNumber(ctx, req)
	if err != nil {
		return err
	}

	if cmd.Bool("json") {
		util.PrintJSON(resp)
		return nil
	}

	item := resp.PhoneNumber
	dispatchRulesStr := ""
	if len(item.SipDispatchRuleIds) > 0 {
		dispatchRulesStr = strings.Join(item.SipDispatchRuleIds, ", ")
	} else {
		dispatchRulesStr = "-"
	}

	out.Resultf("Phone Number Details:\n")
	out.Resultf("  ID: %s\n", item.Id)
	out.Resultf("  E164 Format: %s\n", item.E164Format)
	out.Resultf("  Name: %s\n", item.Name)
	out.Resultf("  Country: %s\n", item.CountryCode)
	out.Resultf("  Area Code: %s\n", item.AreaCode)
	out.Resultf("  Type: %s\n", strings.TrimPrefix(item.NumberType.String(), "PHONE_NUMBER_TYPE_"))
	out.Resultf("  Locality: %s\n", item.Locality)
	out.Resultf("  Region: %s\n", item.Region)
	out.Resultf("  Capabilities: %s\n", strings.Join(item.Capabilities, ","))
	out.Resultf("  Status: %s\n", strings.TrimPrefix(item.Status.String(), "PHONE_NUMBER_STATUS_"))
	out.Resultf("  SIP Dispatch Rules: %s\n", dispatchRulesStr)
	if item.ReleasedAt != nil {
		out.Resultf("  Released At: %s\n", item.ReleasedAt.AsTime().Format("2006-01-02 15:04:05"))
	}

	return nil
}

func updatePhoneNumber(ctx context.Context, cmd *cli.Command) error {
	client, err := createPhoneNumberClient(ctx, cmd)
	if err != nil {
		return err
	}

	id := cmd.String("id")
	phoneNumber := cmd.String("number")

	if id == "" && phoneNumber == "" {
		return fmt.Errorf("either --id or --number must be provided")
	}
	if id != "" && phoneNumber != "" {
		return fmt.Errorf("only one of --id or --number can be provided")
	}

	dispatchRuleID := cmd.String("sip-dispatch-rule-id")

	req := &livekit.UpdatePhoneNumberRequest{}
	if id != "" {
		req.Id = &id
	} else {
		req.PhoneNumber = &phoneNumber
	}
	if dispatchRuleID != "" {
		req.SipDispatchRuleId = &dispatchRuleID
	}
	if cmd.IsSet("name") {
		name := cmd.String("name")
		req.Name = &name
	}

	resp, err := client.UpdatePhoneNumber(ctx, req)
	if err != nil {
		return err
	}

	if cmd.Bool("json") {
		util.PrintJSON(resp)
		return nil
	}

	item := resp.PhoneNumber
	dispatchRulesStr := ""
	if len(item.SipDispatchRuleIds) > 0 {
		dispatchRulesStr = strings.Join(item.SipDispatchRuleIds, ", ")
	} else {
		dispatchRulesStr = "-"
	}

	out.Resultf("Successfully updated phone number:\n")
	out.Resultf("  ID: %s\n", item.Id)
	out.Resultf("  E164 Format: %s\n", item.E164Format)
	out.Resultf("  Name: %s\n", item.Name)
	out.Resultf("  Status: %s\n", strings.TrimPrefix(item.Status.String(), "PHONE_NUMBER_STATUS_"))
	out.Resultf("  SIP Dispatch Rules: %s\n", dispatchRulesStr)

	return nil
}

func releasePhoneNumbers(ctx context.Context, cmd *cli.Command) error {
	ids := cmd.StringSlice("ids")
	phoneNumbers := cmd.StringSlice("numbers")

	if len(ids) == 0 && len(phoneNumbers) == 0 {
		return fmt.Errorf("either --ids or --numbers must be provided")
	}
	if len(ids) > 0 && len(phoneNumbers) > 0 {
		return fmt.Errorf("only one of --ids or --numbers can be provided")
	}

	// A released number goes back to inventory, where anyone can purchase
	// it, so a release is agreed to, as a purchase is: a run that can't ask
	// stops here, before any request.
	named := strings.Join(append(slices.Clone(ids), phoneNumbers...), ", ")
	refusal := fmt.Sprintf("this releases %s (%s), which may not be available to purchase again",
		phoneNumbersCount(len(ids)+len(phoneNumbers)), named)
	if err := requireYesIfCantAsk(cmd, refusal); err != nil {
		return err
	}

	client, err := createPhoneNumberClient(ctx, cmd)
	if err != nil {
		return err
	}

	if err := confirmAction(ctx, cmd.Bool("yes"),
		fmt.Sprintf("Release %s?", named),
		"Calls to a released number stop reaching the project, and the number may not be available to purchase again.",
		refusal); err != nil {
		return err
	}

	req := &livekit.ReleasePhoneNumbersRequest{}
	if len(ids) > 0 {
		req.Ids = ids
	} else {
		req.PhoneNumbers = phoneNumbers
	}

	_, err = client.ReleasePhoneNumbers(ctx, req)
	if err != nil {
		return err
	}

	if len(ids) > 0 {
		return renderDone(cmd,
			fmt.Sprintf("Successfully released %s by ID: %s", phoneNumbersCount(len(ids)), strings.Join(ids, ", ")),
			"released", "ids", ids)
	}
	return renderDone(cmd,
		fmt.Sprintf("Successfully released %s: %s", phoneNumbersCount(len(phoneNumbers)), strings.Join(phoneNumbers, ", ")),
		"released", "numbers", phoneNumbers)
}

// phoneNumbersCount is n with the noun, such as "1 phone number".
func phoneNumbersCount(n int) string {
	if n == 1 {
		return "1 phone number"
	}
	return fmt.Sprintf("%d phone numbers", n)
}
