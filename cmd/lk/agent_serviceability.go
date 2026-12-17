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
	"net/url"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

func init() {
	AgentCommands[0].Commands = append(AgentCommands[0].Commands, &cli.Command{
		Name: "serviceability", Metadata: userAuthOnly,
		Usage:       "Measure repeated text requests against a local-k8s worker",
		Description: "Requires --yes and --local-k8s. Each request runs in a new test scope and one-hour idle thread. The handler and its tools run normally. Requests are serial. No room is created, no production scoring is submitted and no scaling policy is changed.",
		Flags: append(targetFlags(true),
			&cli.StringFlag{Name: "message", Required: true, Usage: "Text sent once per isolated test thread"},
			&cli.IntFlag{Name: "count", Value: 2, Usage: "Number of requests (2 to 4)"},
			&cli.DurationFlag{Name: "interval", Value: 2 * time.Second, Usage: "Delay between requests (2s to 15s)"},
			&cli.DurationFlag{Name: "timeout", Value: 15 * time.Second, Usage: "Per-message deadline including authorization (2s to 30s)"},
		), Action: projectRead(serviceabilityOptions, runServiceability),
	})
}

type serviceabilityRequest struct {
	agentTarget
	message           string
	count             int
	interval, timeout time.Duration
}

func serviceabilityOptions(cmd *cli.Command) (serviceabilityRequest, error) {
	target, err := targetOptions(cmd)
	if err != nil {
		return serviceabilityRequest{}, err
	}
	o := serviceabilityRequest{agentTarget: target, message: strings.TrimSpace(cmd.String("message")), count: cmd.Int("count"), interval: cmd.Duration("interval"), timeout: cmd.Duration("timeout")}
	api, err := url.Parse(publicAPIURL)
	if err != nil || !o.local || api.Scheme != "https" || api.Host != "api.livekit.localhost:8443" || api.User != nil {
		return o, errors.New("serviceability requires --local-k8s and the local-k8s HTTPS API on api.livekit.localhost:8443")
	}
	if !cmd.Bool("yes") {
		return o, errors.New("pass --yes to run real messages against the local agent in new test threads")
	}
	if o.endpoint == "" {
		o.endpoint = "chat"
	}
	if o.name == "" || len(o.message) == 0 || len(o.message) > 2048 {
		return o, errors.New("supply a named agent and a message of 1–2048 bytes")
	}
	if o.count < 2 || o.count > 4 || o.interval < 2*time.Second || o.interval > 15*time.Second || o.timeout < 2*time.Second || o.timeout > 30*time.Second {
		return o, errors.New("use 2–4 checks, a 2s–15s interval and a 2s–30s timeout")
	}
	return o, nil
}

type serviceRegion struct {
	Region   string `json:"region"`
	Status   string `json:"status"`
	Version  string `json:"version,omitempty"`
	Replicas *int32 `json:"replicas,omitempty"`
	CPU      string `json:"cpu,omitempty"`
	Memory   string `json:"memory,omitempty"`
	Scraped  string `json:"scrapedAt,omitempty"`
}
type serviceObservation struct {
	At             time.Time       `json:"checkedAt"`
	Relay          string          `json:"routeObservation"`
	AgentID        string          `json:"agentId,omitempty"`
	CurrentVersion string          `json:"currentVersion,omitempty"`
	Regions        []serviceRegion `json:"regions"`
	Note           string          `json:"note,omitempty"`
}
type serviceSample struct {
	Scope     string `json:"scope"`
	Thread    string `json:"threadId,omitempty"`
	Task      string `json:"taskId,omitempty"`
	MessageID string `json:"messageId,omitempty"`
	Status    string `json:"status"`
	FirstText *int64 `json:"firstTextMs,omitempty"`
	Duration  *int64 `json:"durationMs,omitempty"`
}
type serviceReport struct {
	Project     string             `json:"projectId"`
	Agent       string             `json:"agentName"`
	Deployment  string             `json:"deployment"`
	Endpoint    string             `json:"endpoint"`
	Before      serviceObservation `json:"before"`
	After       serviceObservation `json:"after"`
	Samples     []serviceSample    `json:"samples"`
	Completed   int                `json:"completed"`
	Pending     int                `json:"pendingInput"`
	Unconfirmed int                `json:"unconfirmed"`
	Comparison  string             `json:"comparison"`
	Limits      []string           `json:"limitations"`
}

// Only the named deployment's regional rows are evidence of its load. The
// project-wide version marked current applies to the production deployment.
func observeService(ctx context.Context, c *public.Client, project string, o serviceabilityRequest, initial bool) (serviceObservation, error) {
	s := serviceObservation{At: time.Now().UTC(), Relay: "unknown", Regions: []serviceRegion{}}
	caps, err := o.resolve(ctx, c, project)
	if err != nil {
		return s, err
	}
	if initial && (!util.Deref(caps.CanCallEndpoints) || !util.Deref(caps.CanReadThreads) || !util.Deref(caps.CanManageDatabases)) {
		return s, errors.New("the probe requires endpoint call, AgentDB read and manage permissions")
	}
	if _, err := o.route(caps); err != nil {
		return s, err
	}
	s.Relay = cmpOr(util.Deref(caps.RouteObservation), "unknown")
	agents, err := c.ListAgents(ctx, project)
	if err != nil {
		s.Note = "Hosted inventory unavailable"
		return s, nil
	}
	for _, a := range agents {
		if a.AgentName != o.name {
			continue
		}
		if s.AgentID != "" {
			s.AgentID = ""
			s.Note = "Multiple hosted agents share this name. Load attribution unavailable"
			return s, nil
		}
		s.AgentID = a.AgentID
	}
	if s.AgentID == "" {
		s.Note = "No hosted agent matched this name"
		return s, nil
	}
	a, err := c.GetAgent(ctx, project, s.AgentID)
	if err != nil || a.AgentName != o.name || a.Cloud == nil {
		s.Note = "Hosted deployment details unavailable"
		return s, nil
	}
	if o.deployment == productionDeployment {
		versions, err := c.ListAgentVersions(ctx, project, s.AgentID)
		if err == nil {
			for _, v := range versions {
				if v.Current {
					s.CurrentVersion = v.Version
					break
				}
			}
		}
	}
	for _, d := range a.Cloud.AgentDeployments {
		if cmpDeployment(d.Deployment) != o.deployment {
			continue
		}
		row := serviceRegion{Region: d.Region, Status: d.Status, Version: d.Version}
		if d.LastScrapedAt != nil {
			row.Scraped = d.LastScrapedAt.AsTime().UTC().Format(time.RFC3339Nano)
			row.CPU = d.CurCpu
			row.Memory = d.CurMem
			row.Replicas = &d.Replicas
		}
		s.Regions = append(s.Regions, row)
	}
	if len(s.Regions) == 0 {
		s.Note = "No regional scrape for this deployment"
	}
	return s, nil
}

func measureAgentText(ctx context.Context, c *public.Client, project string, o serviceabilityRequest) serviceSample {
	s := serviceSample{Status: "thread_unavailable"}
	var err error
	s.Scope, s.Thread, err = newProbeThread(ctx, c, project, map[string]string{"purpose": "a2a-serviceability-test"})
	if err != nil {
		return s
	}
	req := chatRequest{agentTarget: o.agentTarget, text: o.message, thread: s.Thread}
	ctx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	start := time.Now()
	reply, err := agentMessage(ctx, c, project, req, func(part string) {
		if part != "" && s.FirstText == nil {
			ms := time.Since(start).Milliseconds()
			s.FirstText = &ms
		}
	})
	ms := time.Since(start).Milliseconds()
	s.Duration = &ms
	s.Task, s.MessageID = reply.TaskID, reply.MessageID
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
		s.Status = "timeout"
	case err != nil:
		s.Status = "request_failed"
	case reply.TaskID == "" || reply.ThreadID != s.Thread:
		s.Status = "unverified_reply"
	case reply.Status == "input_required":
		s.Status = "input_required"
	case reply.Status == "completed" && s.FirstText != nil:
		s.Status = "completed"
	default:
		s.Status = "missing_text"
	}
	return s
}

func compareService(a, b serviceObservation) string {
	summary := "Relay " + a.Relay + " → " + b.Relay
	if a.AgentID == "" || a.AgentID != b.AgentID {
		return summary + " · no stable hosted agent match"
	}
	for _, first := range a.Regions {
		for _, last := range b.Regions {
			if first.Region != last.Region || first.Replicas == nil || last.Replicas == nil {
				continue
			}
			change := "no newer scrape"
			if t, err := time.Parse(time.RFC3339Nano, last.Scraped); err == nil {
				if prev, err := time.Parse(time.RFC3339Nano, first.Scraped); err == nil && t.After(prev) {
					change = fmt.Sprintf("replica change %+d", *last.Replicas-*first.Replicas)
				}
			}
			summary += " · " + first.Region + " " + change
			if first.Version != last.Version {
				summary += " (version changed)"
			}
		}
	}
	return summary
}

func showObservation(label string, s serviceObservation) {
	out.Resultf("%s · %s · relay %s · %s\n", label, s.At.Format("15:04:05Z"), render.StripControls(s.Relay), render.StripControls(cmpOr(s.AgentID, "no hosted ID")))
	if s.Note != "" {
		out.Result(s.Note)
	}
	for _, row := range s.Regions {
		n := "—"
		if row.Replicas != nil {
			n = fmt.Sprint(*row.Replicas)
		}
		line := fmt.Sprintf("%s · %s · version %s · replicas %s · CPU %s · memory %s · scraped %s", row.Region, row.Status, cmpOr(row.Version, cmpOr(s.CurrentVersion, "—")), n, cmpOr(row.CPU, "—"), cmpOr(row.Memory, "—"), cmpOr(row.Scraped, "—"))
		out.Result(render.StripControls(line))
	}
}
func runServiceability(ctx context.Context, c *public.Client, project string, o serviceabilityRequest, asJSON bool) error {
	r := serviceReport{Project: project, Agent: o.name, Deployment: o.deployment, Endpoint: o.endpoint, Limits: []string{
		"Timings include authorization. Regional CPU and memory cover all traffic.",
		"No room was created by this probe. Concurrent RTC jobs and request attribution are unavailable.",
		"HTTP in-flight counters, idle policy, cold starts and dropped work cannot be verified here.",
	}}
	var err error
	r.Before, err = observeService(ctx, c, project, o, true)
	if err != nil {
		return err
	}
	if !asJSON {
		out.Resultf("Local A2A · %s · %s · %s · %d requests · %s apart · %s deadline\n", project, render.StripControls(o.name), render.StripControls(o.deployment), o.count, o.interval, o.timeout)
		showObservation("Before", r.Before)
	}
	for i := 0; i < o.count; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(o.interval):
			}
		}
		s := measureAgentText(ctx, c, project, o)
		r.Samples = append(r.Samples, s)
		switch s.Status {
		case "completed":
			r.Completed++
		case "input_required":
			r.Pending++
		default:
			r.Unconfirmed++
		}
		if !asJSON {
			timing := func(ms *int64) string {
				if ms == nil {
					return "—"
				}
				return fmt.Sprintf("%dms", *ms)
			}
			out.Resultf("%d · %s · %s · %s · first text %s · total %s\n", i+1, cmpOr(s.Thread, "—"), cmpOr(s.Task, "—"), s.Status, timing(s.FirstText), timing(s.Duration))
		}
		if s.Status == "thread_unavailable" {
			break
		}
	}
	r.After, err = observeService(ctx, c, project, o, false)
	if err != nil {
		r.After.Note = "Final observation unavailable"
	}
	r.Comparison = compareService(r.Before, r.After)
	if asJSON {
		if e := util.PrintJSONTo(out.ResultWriter(), r); e != nil {
			return e
		}
	} else {
		showObservation("After", r.After)
		out.Result(render.StripControls(r.Comparison))
		out.Resultf("%d completed · %d awaiting input · %d unconfirmed\n", r.Completed, r.Pending, r.Unconfirmed)
		for _, limit := range r.Limits {
			out.Result(limit)
		}
	}
	if err != nil {
		return err
	}
	if r.Unconfirmed > 0 {
		return errors.New("some requests lack a confirmed result. Inspect the new test threads before retrying")
	}
	return nil
}
