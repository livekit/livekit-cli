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
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/atotto/clipboard"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

func init() {
	AgentCommands[0].Commands = append(AgentCommands[0].Commands,
		&cli.Command{
			Name:        "capabilities",
			Usage:       "Check your project permissions and resolve a deployment route",
			Description: "A route is an address. To test its chat handler, send a message with lk agent chat.",
			Metadata:    userAuthOnly,
			Flags:       targetFlags(false), Action: projectRead(targetOptions, showCapabilities),
		},
		&cli.Command{
			Name:     "endpoint",
			Usage:    "Print a deployment's endpoint URL without credentials",
			Flags:    append(targetFlags(false), &cli.BoolFlag{Name: "copy", Usage: "Copy the URL to the clipboard"}),
			Metadata: userAuthOnly, Action: projectRead(targetOptions, showEndpoint),
		})
}

func targetFlags(required bool) []cli.Flag {
	return []cli.Flag{
		jsonFlag,
		&cli.StringFlag{Name: "agent-name", Required: required, Usage: "Registered agent name"},
		&cli.StringFlag{Name: "deployment", Usage: "Deployment name", Value: productionDeployment},
		&cli.StringFlag{Name: "endpoint", Usage: "Optional endpoint name, e.g. chat"},
		&cli.BoolFlag{Name: "local-k8s", Usage: "Use the selected project's local-k8s TLS route on loopback"},
	}
}

type agentTarget struct {
	name, deployment, endpoint string
	local, copyURL             bool
}

var endpointName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_-]*$")

func targetOptions(cmd *cli.Command) (agentTarget, error) {
	t := agentTarget{
		name: cmd.String("agent-name"), deployment: cmd.String("deployment"), endpoint: cmd.String("endpoint"),
		local: cmd.Bool("local-k8s"), copyURL: cmd.Bool("copy"),
	}
	if cmd.Name != "chat" && cmd.NArg() != 0 {
		return t, errors.New("use --agent-name to select a registered agent")
	}
	if t.name == "" && cmd.Name == "chat" {
		return t, errors.New("provide --agent-name")
	}
	if t.endpoint != "" && !endpointName.MatchString(t.endpoint) {
		return t, fmt.Errorf("invalid endpoint name %q", t.endpoint)
	}
	return t, nil
}

func localAgentAPI() bool {
	u, err := url.Parse(publicAPIURL)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "localhost" || strings.HasSuffix(h, ".localhost") || net.ParseIP(h).IsLoopback()
}

// Resolve the deployment path on the server. In local-k8s the browser
// reaches the project's service through a dedicated local TLS forward.
func (t agentTarget) resolve(ctx context.Context, c *public.Client, project string) (*oapi.LivekitPublicapiAgentsV1AgentCapabilitiesGetResponse, error) {
	if t.local && !localAgentAPI() {
		return nil, errors.New("--local-k8s requires a local --public-api-url")
	}
	caps, err := c.GetAgentCapabilities(ctx, project, t.name, t.deployment)
	if err != nil {
		return nil, cloudOnlyAPIError(err)
	}
	if util.Deref(caps.AgentName) != t.name || util.Deref(caps.Deployment) != cmpDeployment(t.deployment) {
		return nil, errors.New("the API returned a different agent or deployment")
	}
	if t.local {
		p, err := c.GetProject(ctx, project)
		if err != nil {
			return nil, cloudOnlyAPIError(err)
		}
		sub := util.Deref(p.Subdomain)
		if !endpointName.MatchString(sub) {
			return nil, errors.New("missing or invalid project subdomain")
		}
		path := util.Deref(caps.Deployment)
		if path == productionDeployment {
			path = "_"
		}
		agent := t.name
		if agent == "" {
			agent = "_"
		}
		base := "https://" + sub + ".livekit.localhost:8443/agents/" + url.PathEscape(agent) + "/" + url.PathEscape(path)
		caps.EndpointBaseUrl = &base
	}
	return caps, nil
}

func cmpDeployment(deployment string) string {
	if deployment == "" {
		return productionDeployment
	}
	return deployment
}

func (t agentTarget) route(caps *oapi.LivekitPublicapiAgentsV1AgentCapabilitiesGetResponse) (string, error) {
	base := util.Deref(caps.EndpointBaseUrl)
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("no usable HTTPS route for this deployment")
	}
	if t.endpoint != "" {
		u = u.JoinPath(t.endpoint)
	}
	return u.String(), nil
}

func showCapabilities(ctx context.Context, c *public.Client, project string, t agentTarget, asJSON bool) error {
	caps, err := t.resolve(ctx, c, project)
	if err != nil {
		return err
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), caps)
	}
	out.Resultf("Project %s · checked %s\n", project, util.Deref(caps.CheckedAt).Format(time.RFC3339))
	agent := render.StripControls(t.name)
	if agent == "" {
		agent = "(unnamed)"
	}
	out.Resultf("Target %s · %s\n", agent, cleanText(caps.Deployment))
	if route, err := t.route(caps); err == nil {
		out.Resultf("Route %s\n", route)
	}
	switch util.Deref(caps.RouteObservation) {
	case "observed":
		out.Result("Scheduler found a relay. Send a message to check the handler.")
	case "not_observed":
		out.Result("No relay observed. Check the deployment and worker registration.")
	default:
		out.Result("Relay status unknown.")
	}
	if util.Deref(caps.ProjectEndpointsEnabled) {
		out.Result("This project opted into HTTP endpoints.")
	} else {
		out.Result("No explicit endpoint opt-in reported. Check project eligibility if registration fails.")
	}
	table := util.CreateTable().Headers("Permission", "Allowed")
	for _, row := range []struct {
		name    string
		allowed *bool
	}{
		{"Run agents", caps.CanRunAgents}, {"Call endpoints", caps.CanCallEndpoints},
		{"Read threads", caps.CanReadThreads}, {"Read databases", caps.CanReadDatabases}, {"Manage databases", caps.CanManageDatabases},
	} {
		status := "no"
		if util.Deref(row.allowed) {
			status = "yes"
		}
		table.Row(row.name, status)
	}
	out.Result(table)
	return nil
}

func showEndpoint(ctx context.Context, c *public.Client, project string, t agentTarget, asJSON bool) error {
	caps, err := t.resolve(ctx, c, project)
	if err != nil {
		return err
	}
	route, err := t.route(caps)
	if err != nil {
		return err
	}
	if t.copyURL {
		if err := clipboard.WriteAll(route); err != nil {
			return fmt.Errorf("copy endpoint URL: %w", err)
		}
		out.Status("Copied endpoint URL")
	}
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), map[string]string{"agentName": t.name, "deployment": util.Deref(caps.Deployment), "url": route})
	}
	out.Result(route)
	return nil
}
