// Copyright 2025 LiveKit, Inc.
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
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/agentfs"
)

// splitForwardedArgs recovers the argument split around a "--" separator.
// urfave/cli strips the separator and appends everything after it to the
// parsed positional args, so the forwarded tail is recovered from the raw
// process argv and trimmed off the positionals.
func splitForwardedArgs(rawArgs, positional []string) (entryArgs, forwarded []string) {
	for i, a := range rawArgs {
		if a != "--" {
			continue
		}
		forwarded = rawArgs[i+1:]
		if len(forwarded) > len(positional) {
			// The "--" was consumed as a flag's value, not a separator.
			return positional, nil
		}
		return positional[:len(positional)-len(forwarded)], forwarded
	}
	return positional, nil
}

// forwardedArgs returns the args the user passed after a "--" separator,
// forwarded to the runtime interpreter (node/python) ahead of the
// entrypoint, e.g. `lk agent console agent.ts -- --env-file=.env`.
func forwardedArgs(cmd *cli.Command) []string {
	_, fwd := splitForwardedArgs(os.Args, cmd.Args().Slice())
	return fwd
}

func detectProject(cmd *cli.Command) (string, agentfs.ProjectType, string, error) {
	entryArgs, _ := splitForwardedArgs(os.Args, cmd.Args().Slice())
	var explicit string
	if len(entryArgs) > 0 {
		explicit = entryArgs[0]
	}

	detectFrom := "."
	if explicit != "" {
		absPath, err := filepath.Abs(explicit)
		if err != nil {
			return "", "", "", err
		}
		if _, err := os.Stat(absPath); err != nil {
			return "", "", "", fmt.Errorf("entrypoint file not found: %s", explicit)
		}
		detectFrom = filepath.Dir(absPath)
	}

	projectDir, projectType, err := agentfs.DetectProjectRoot(detectFrom)
	if err != nil {
		return "", "", "", noAgentError()
	}

	if !projectType.IsPython() && !projectType.IsNode() {
		return "", "", "", fmt.Errorf("only Python and Node agents are supported (detected: %s)", projectType)
	}

	if explicit != "" {
		absPath, _ := filepath.Abs(explicit)
		rel, err := filepath.Rel(projectDir, absPath)
		if err != nil {
			return "", "", "", fmt.Errorf("entrypoint %s is outside project root %s", explicit, projectDir)
		}
		return projectDir, projectType, rel, nil
	}

	entrypoint, err := findEntrypoint(projectDir, "", projectType)
	if err != nil {
		return "", "", "", err
	}
	return projectDir, projectType, entrypoint, nil
}

// consoleCrashSignals are output markers meaning the console job died even
// though the worker process may stay alive: the Python SDK keeps the worker
// running after the job task crashes (logging `"reason": "job crashed"`), and
// agents-js logs FATAL `console mode failed:` before exiting. Without these,
// a pre-connect crash leaves the user waiting out the full connect timeout.
var consoleCrashSignals = []string{
	`"job crashed"`,
	"console mode failed:",
}

// Older launchers reject the flag before connecting. Keep their diagnostics
// intact and don't suggest an upgrade for a misspelled endpoint or a crash.
func consoleExitDetail(ap *AgentProcess, endpoint string) string {
	detail := agentExitDetail(ap)
	if endpoint != "" && (strings.Contains(detail, "unexpected argument '--endpoint'") ||
		strings.Contains(detail, "unrecognized arguments: --endpoint") ||
		strings.Contains(detail, "unknown option '--endpoint'")) {
		detail += "\n\nUpgrade to Agents SDK 2.0.0 or newer, or omit --endpoint."
	}
	return detail
}

var consoleEndpointFlag = &cli.StringFlag{
	Hidden: true, // Keep hidden until the Agents 2.0 launch.
	Name:   "endpoint",
	Usage:  "Run the named Agents 2.0 A2A endpoint in text mode, e.g. --endpoint chat.",
}

// validateConsoleEndpoint checks only what lk decides. Whether the SDK has
// named endpoints is the launcher's answer: see consoleExitDetail.
func validateConsoleEndpoint(cmd *cli.Command) error {
	if !cmd.IsSet("endpoint") {
		return nil
	}
	if strings.TrimSpace(cmd.String("endpoint")) == "" {
		return fmt.Errorf("--endpoint requires a name")
	}
	if cmd.Bool("audio") {
		return fmt.Errorf("--endpoint is text-only and cannot be used with --audio")
	}
	if cmd.Bool("record") {
		return fmt.Errorf("--endpoint is text-only and cannot be used with --record")
	}
	return nil
}

// buildConsoleArgs builds the agent subprocess argv for console mode, shared by
// `lk agent console` and the `lk agent debugger` daemon.
func buildConsoleArgs(addr string, record bool, endpoint string) []string {
	args := []string{"console", "--connect-addr", addr}
	if endpoint != "" {
		args = append(args, "--endpoint", endpoint)
	}
	if record {
		args = append(args, "--record")
	}
	return args
}

// normalizeLogLevel adapts the log level to the agent runtime's convention:
// agents-js accepts only lowercase levels, Python expects uppercase.
func normalizeLogLevel(projectType agentfs.ProjectType, level string) string {
	if projectType.IsNode() {
		return strings.ToLower(level)
	}
	return strings.ToUpper(level)
}
