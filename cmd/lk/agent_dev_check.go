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
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/agentfs"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
)

// localProjectName recognizes only the two TLS routes published by
// local-k8s. Do not equate arbitrary hosts that happen to share a label.
func localProjectName(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "wss" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return ""
	}
	host := strings.ToLower(u.Host)
	name, _, _ := strings.Cut(host, ".")
	if !endpointName.MatchString(name) {
		return ""
	}
	switch host {
	case name + ".local.livekit.cloud", name + ".local.livekit.cloud:443", name + ".livekit.localhost:8443":
		return name
	}
	return ""
}

func matchesWorkerProject(keyURL, projectURL string) bool {
	if sameProjectURL(keyURL, projectURL) {
		return true
	}
	name := localProjectName(projectURL)
	return localAgentAPI() && name != "" && localProjectName(keyURL) == name
}

var pythonEndpoint = regexp.MustCompile(`(?m)^\s*@(?:[a-zA-Z_]\w*\.)*(?:a2a_session|http\.[a-zA-Z_]\w*)\s*\(`)

// The ordinary macOS port-forward is TCP only. Endpoint workers register
// over WebTransport, so changing ws to https cannot make them reachable.
// This recognizes the starter's decorators. Imported routes may be missed.
func prepareLocalWorker(creds *agentCredentials, dir, entry string) error {
	sub := localProjectName(creds.url)
	if sub == "" || runtime.GOOS != "darwin" {
		return nil
	}
	source, err := os.ReadFile(filepath.Join(dir, entry))
	if err != nil {
		return err
	}
	if pythonEndpoint.Match(source) {
		return errors.New("this entrypoint declares an HTTP or A2A route. Worker registration requires WebTransport (QUIC over UDP). The macOS local-k8s forward on 8443 is TCP only. Run the worker in a local-k8s pod using https://" + sub + ".local.livekit.cloud, or use lk agent debugger locally")
	}
	creds.url = "wss://" + sub + ".livekit.localhost:8443"
	if creds.workerToken != nil {
		creds.workerToken.url = creds.url
	}
	return nil
}

func checkDevAgent(ctx context.Context, cmd *cli.Command, dir, entry string, pt agentfs.ProjectType, deployment string) error {
	if !userAuthEnabled(cmd) {
		if cmd.Bool("use-existing-project-key") || namedProject(cmd) || !explicitCredentials(cmd).complete() {
			return errors.New("for an API-key preflight supply LIVEKIT_URL, LIVEKIT_API_KEY and LIVEKIT_API_SECRET together without a project selector")
		}
		envCredentialsUsed = true
		version := agentfs.ResolveInstalledSDKVersion(dir, entry, pt)
		if version == "" {
			return errors.New("cannot identify the installed SDK. Install project dependencies first")
		}
		out.Resultf("Worker credentials present · deployment %s · %s · SDK %s\n", render.StripControls(cmpDeployment(deployment)), entry, render.StripControls(version))
		out.Result("Preflight only. The server verifies credentials during registration.")
		return nil
	}
	pc, err := loadSessionProject(ctx, cmd)
	if err != nil {
		return err
	}
	version := agentfs.ResolveInstalledSDKVersion(dir, entry, pt)
	out.Resultf("Project %s · deployment %s · %s · SDK %s\n", pc.ProjectId, render.StripControls(cmpDeployment(deployment)), entry, render.StripControls(cmpOr(version, "unknown")))
	out.Result("Preflight only. No worker registration or credential creation.")
	var blockers []error
	if version == "" {
		blockers = append(blockers, errors.New("cannot identify the installed SDK. Install project dependencies first"))
	}
	if cmd.Bool("use-existing-project-key") {
		if _, err := existingProjectCredentials(cmd, dir, pc); err != nil {
			blockers = append(blockers, err)
		} else {
			out.Result("Found an existing key with the selected project's URL. Its validity is checked at registration.")
		}
	} else if pt.IsPython() && version == "2.0.0b2" {
		blockers = append(blockers, previewTokenError(version, "does not advertise worker token support"))
	} else {
		out.Result("Worker token support requires a successful SDK handshake.")
	}
	if localAgentAPI() && pt.IsPython() {
		creds := agentCredentials{url: pc.URL}
		if err := prepareLocalWorker(&creds, dir, entry); err != nil {
			blockers = append(blockers, err)
		}
	}
	if len(blockers) > 0 {
		return fmt.Errorf("preflight blocked: %w", errors.Join(blockers...))
	}
	return nil
}
