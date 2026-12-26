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

package render

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

// PIICategoryPrefix is the prefix of each value of the PII redaction category
// enum. lk prints and takes a category without it.
const PIICategoryPrefix = "PII_REDACTION_CATEGORY_"

// ProjectItem is a project as lk prints it: the project as the API sends it,
// and the alias that lk gives it, which the API doesn't know. With --json the
// alias is one more field of the project.
type ProjectItem struct {
	oapi.LivekitPublicapiProjectsV1Project
	Alias string `json:"alias,omitempty"`
}

// MarshalJSON is the project as --json prints it: as the API sends it, with
// the alias, but without the keys and feature flags that are internal to
// LiveKit Cloud (analyticsAccessKey, preferences.featureFlags and
// preferences.tokenEndpointKey), and with the number of webhooks in place of
// the webhooks themselves, which lk doesn't manage here.
func (i ProjectItem) MarshalJSON() ([]byte, error) {
	p := i.LivekitPublicapiProjectsV1Project
	p.AnalyticsAccessKey = nil
	// The item shares its preferences with the caller, so change a copy.
	if p.Preferences != nil {
		prefs := *p.Preferences
		prefs.FeatureFlags = nil
		prefs.TokenEndpointKey = nil
		p.Preferences = &prefs
	}
	// The outer webhooks field hides the project's own, which is deeper.
	return json.Marshal(struct {
		oapi.LivekitPublicapiProjectsV1Project
		Webhooks int    `json:"webhooks"`
		Alias    string `json:"alias,omitempty"`
	}{p, len(util.Deref(p.Webhooks)), i.Alias})
}

// ProjectItems pairs each project with its alias. aliases is as long as
// projects.
func ProjectItems(projects []oapi.LivekitPublicapiProjectsV1Project, aliases []string) []ProjectItem {
	items := make([]ProjectItem, len(projects))
	for i, p := range projects {
		items[i] = ProjectItem{LivekitPublicapiProjectsV1Project: p, Alias: aliases[i]}
	}
	return items
}

var projectHeaders = []string{"Alias", "Name", "Project ID", "Subdomain", "Workspace", "Region", "Created"}

// ProjectTable is the table of a list of projects. The project whose ID is
// defaultID, if any, is marked with a star.
func ProjectTable(items []ProjectItem, defaultID string) fmt.Stringer {
	t := util.CreateTable().Headers(projectHeaders...)
	for _, p := range items {
		alias := "  " + p.Alias
		if defaultID != "" && util.Deref(p.Id) == defaultID {
			alias = "* " + p.Alias
		}
		t.Row(
			alias,
			oneLine(util.Deref(p.Name)),
			util.Deref(p.Id),
			dashText(p.Subdomain),
			dashText(p.WorkspaceId),
			dashText(p.UserDataRegion),
			util.FormatTime(p.CreatedAt),
		)
	}
	return t
}

// Project prints one project: as JSON (see ProjectItem.MarshalJSON), or one
// field or setting to a line. The settings are the ones that lk project
// update changes.
func Project(p *util.Printer, asJSON bool, item ProjectItem) error {
	if asJSON {
		return util.PrintJSONTo(p.ResultWriter(), item)
	}
	prefs := util.Deref(item.Preferences)
	line := func(label, value string) {
		p.Resultf("%-30s%s\n", label+":", value)
	}
	line("ID", util.DashString(item.Id))
	line("Name", dashText(item.Name))
	line("Alias", util.Dash(item.Alias))
	line("Subdomain", dashText(item.Subdomain))
	line("URL", dashText(item.Url))
	line("Workspace", dashText(item.WorkspaceId))
	line("Private", yesOrNo(item.IsPrivate))
	line("Created", util.FormatTime(item.CreatedAt))
	line("Data region", dashText(item.UserDataRegion))
	line("Pinned regions", dashList(util.Deref(item.PinnedRegions)))
	line("Codecs", dashList(util.Deref(item.EnabledCodecs)))
	line("Webhooks", fmt.Sprint(len(util.Deref(item.Webhooks))))
	line("Discoverable by domain", yesOrNo(prefs.DiscoverableByDomain))
	line("Joinable by domain", yesOrNo(prefs.JoinableByDomain))
	line("Analytics", yesOrNo(item.EnableAnalytics))
	line("Auto-create rooms", yesOrNo(item.EnableAutoCreate))
	line("Remote unmute", yesOrNo(item.EnableRemoteUnmute))
	line("Require explicit dispatch", yesOrNo(item.RequireExplicitDispatch))
	line("SFU can pause video", yesOrNo(prefs.SfuAllowPause))
	line("Egress auto retry", yesOrNo(prefs.EnableEgressAutoRetry))
	line("Egress backup storage", yesOrNo(prefs.EnableEgressBackupStorage))
	line("Token endpoint", tokenEndpoint(prefs.DisableTokenEndpoint))
	line("Hosted agents", yesOrNo(item.EnableHostedAgents))
	line("Inference region restriction", yesOrNo(item.EnableInferenceRegionRestriction))
	line("User data recording", yesOrNo(item.EnableUserDataRecording))
	line("User data training", yesOrNo(item.EnableUserDataTraining))
	line("User data lifetime", dataLifetime(item.UserDataLifetimeDays))
	line("PII redaction", piiRedaction(item.EnablePiiRedaction, util.Deref(item.PiiRedactionCategories)))
	return nil
}

// dashList joins a list for one line, or is a dash when the list is empty.
func dashList(items []string) string {
	return util.Dash(oneLine(strings.Join(items, ", ")))
}

// tokenEndpoint renders whether the sandbox token endpoint is on. The API
// sends the setting the other way round, as the endpoint being turned off.
func tokenEndpoint(disabled *bool) string {
	if util.Deref(disabled) {
		return "no"
	}
	return "yes"
}

// dataLifetime renders how long a project keeps its session data, or a dash
// when the API sends no number of days.
func dataLifetime(days *int32) string {
	switch d := util.Deref(days); {
	case d <= 0:
		return "-"
	case d == 1:
		return "1 day"
	default:
		return fmt.Sprintf("%d days", d)
	}
}

// piiRedaction renders whether PII redaction is on, and with it the
// categories, named as lk project update --pii-redaction-categories takes
// them. With redaction on and no categories, the project redacts its default
// ones.
func piiRedaction(enabled *bool, categories []oapi.CloudProtocolPIIRedactionCategory) string {
	if !util.Deref(enabled) {
		return "no"
	}
	if len(categories) == 0 {
		return "yes"
	}
	names := make([]string, len(categories))
	for i, c := range categories {
		names[i] = strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(string(c), PIICategoryPrefix)), "_", "-")
	}
	return "yes (" + oneLine(strings.Join(names, ", ")) + ")"
}
