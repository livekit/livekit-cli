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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"charm.land/huh/v2"
	"github.com/mattn/go-isatty"
	"github.com/twitchtv/twirp"
	"github.com/urfave/cli/v3"
	"gopkg.in/yaml.v3"

	"github.com/klauspost/compress/zstd"
	"github.com/livekit/livekit-cli/v3/pkg/agentfs"
	"github.com/livekit/livekit-cli/v3/pkg/config"
	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
	"github.com/livekit/livekit-cli/v3/pkg/util"
	protoagent "github.com/livekit/protocol/agent"
	"github.com/livekit/protocol/livekit"
	"github.com/livekit/protocol/utils"
	lksdk "github.com/livekit/server-sdk-go/v2"
	"github.com/livekit/server-sdk-go/v2/pkg/cloudagents"
	"google.golang.org/protobuf/proto"
)

func init() {
	AgentCommands[0].Commands = append(AgentCommands[0].Commands, simulateCommand)
}

var (
	simulateProjectConfig *config.ProjectConfig
)

const (
	agentRegisterTimeout   = 20 * time.Second
	simulationPollInterval = 1 * time.Second
	simulationAPITimeout   = 10 * time.Second
)

var simulateCommand = &cli.Command{
	Name:    "simulate",
	Aliases: []string{"simulation"},
	Usage:   "Run judged simulations of an agent on LiveKit Cloud",
	// Hide the implicit `help` subcommand so shell completion falls back to
	// native filename completion for the entrypoint arg (see startCommand).
	HideHelpCommand: true,
	Action: func(ctx context.Context, cmd *cli.Command) error {
		return cli.ShowSubcommandHelp(cmd)
	},
	Commands: []*cli.Command{
		simulateTextCommand, simulateAudioCommand, simulateListCommand, simulateViewCommand, simulateExportCommand,
		simulateGetCommand, simulateCancelCommand, simulateScenarioCommand,
	},
	Flags: []cli.Flag{
		&cli.IntFlag{
			Name:    "num-simulations",
			Aliases: []string{"n"},
			Usage:   "Number `N` of scenarios to generate from the agent's source. Has no effect when a scenario file is in use.",
		},
		&cli.IntFlag{
			Name:  "concurrency",
			Usage: "Maximum number `N` of simulations to run in parallel within a run. Defaults to 15 when unset. An explicit value can't exceed 20; a higher value is rejected. Separately, a project-wide limit of 30 running simulations applies across all runs.",
		},
		&cli.IntFlag{
			Name:    "samples",
			Aliases: []string{"k"},
			Usage:   "Run every scenario `K` times in one run, and report pass@k (passed at least once) and pass^k (passed every time). Requires --scenarios when K is more than 1. LiveKit Cloud accepts 1 or 3. Each sample counts as a separate simulation, and the number of scenarios multiplied by K can't exceed the limit of 250 simulations per run.",
		},
		&cli.FloatFlag{
			Name:  "pass-rate",
			Value: defaultPassRate,
			Usage: "Share of samples that must pass for a scenario to pass, as a `RATE` greater than 0 and at most 1. Rounds to whole samples with a minimum of one; for example, 0.75 of 3 samples needs 2 passes. Requires --samples of more than 1.",
		},
		&cli.StringFlag{
			Name:  "scenarios",
			Usage: "Path to a scenario `FILE`. If you omit it, the CLI generates scenarios from the agent's source. The file and every scenario in it need an id, and the CLI offers to add any that are missing.",
		},
		&cli.BoolFlag{
			Name:    "yes",
			Aliases: []string{"y"},
			Usage:   "Skip the confirmation prompts for the source upload and for adding missing IDs to the scenario file. Required for non-interactive runs that generate scenarios from source or run a file with missing IDs.",
		},
		&cli.StringFlag{
			Name:  "agent-name",
			Usage: "Run against an already-running agent instead of spawning one locally. Pass the registered `NAME`, or an empty string (\"\") to target the project's default agent that auto-joins every room. Without --scenarios, run it from the agent's directory: scenarios are generated from the source there.",
		},
		&cli.StringFlag{
			Name:  "deployment",
			Usage: "`NAME` of the agent deployment to run against, such as a non-production deployment. Defaults to production. Requires --agent-name.",
		},
		&cli.StringFlag{
			Name:  "persona-model",
			Usage: "`NAME` of the model that plays the simulated caller. Defaults to general. See https://docs.livekit.io/testing/simulations/#persona-model.",
		},
	},
}

// loadSimulateProject resolves the project for the subcommands that talk to
// the agent simulation service directly. It is attached per subcommand, not
// on `simulate`, so the signed-in-only `get` never hits it, and `list` and
// `cancel` use it only in API-key mode.
//
// As a signed-in user, it loads a session project: newSimulationClient swaps the
// SDK's placeholder-signed token on each simulation call for one the Public
// API creates (ProjectService.CreateToken, with the agent.simulationAdmin
// grant). The agent that text and audio start locally can't use a session
// token to register as a worker, so it gets a real API key from
// simulationAgentCredentials.
func loadSimulateProject(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	pc, err := loadProjectForSDK(ctx, cmd)
	if err != nil {
		return nil, err
	}
	simulateProjectConfig = pc
	if !cmd.IsSet("server-url") {
		if api := cloudAPIURL(pc.URL); api != "" {
			serverURL = api
		}
	}
	return nil, nil
}

// newSimulationClient returns a simulation service client for pc. For a
// session project it carries the token bridge (see loadSimulateProject).
func newSimulationClient(pc *config.ProjectConfig) *lksdk.AgentSimulationClient {
	var opts []twirp.ClientOption
	if src := sessionTokenSource(pc); src != nil {
		opts = src.ClientOptions()
	}
	return lksdk.NewAgentSimulationClient(serverURL, pc.APIKey, pc.APISecret, opts...)
}

var simulateTextCommand = &cli.Command{
	Name:            "text",
	Usage:           "Run scenarios in text mode",
	Description:     "Options on lk agent simulate apply here too, e.g. --scenarios and --agent-name.",
	Metadata:        map[string]any{docsInheritsOptions: true},
	ArgsUsage:       "[entrypoint]",
	HideHelpCommand: true,
	Before:          loadSimulateProject,
	Action: func(ctx context.Context, cmd *cli.Command) error {
		return runSimulate(ctx, cmd, livekit.SimulationMode_SIMULATION_MODE_TEXT)
	},
	Flags: []cli.Flag{
		simulateRunJSONFlag,
		&cli.StringFlag{
			Name:  "endpoint",
			Usage: "Named A2A text `ENDPOINT` of the agent to message over HTTP instead of joining a room (e.g. chat).",
		},
	},
}

// simulateRunJSONFlag is --json of the commands that run a simulation.
var simulateRunJSONFlag = jsonFlagWithUsage("Print the finished run and its per-job chat contexts to stdout as JSON, as lk agent simulate export does, with the report of the run on stderr. The command still fails when scenarios fail.")

// simulateAudioCommand inherits every flag on `simulate`: flags there are
// persistent (cli.FlagBase.Local defaults to false), so they parse on either
// side of the subcommand name.
var simulateAudioCommand = &cli.Command{
	Name:            "audio",
	Usage:           "Run scenarios through the full STT-LLM-TTS pipeline",
	Description:     "Options on lk agent simulate apply here too, e.g. --scenarios and --agent-name.",
	Metadata:        map[string]any{docsInheritsOptions: true},
	ArgsUsage:       "[entrypoint]",
	HideHelpCommand: true,
	Before:          loadSimulateProject,
	Action: func(ctx context.Context, cmd *cli.Command) error {
		return runSimulate(ctx, cmd, livekit.SimulationMode_SIMULATION_MODE_AUDIO)
	},
	Flags: []cli.Flag{
		simulateRunJSONFlag,
		&cli.BoolFlag{
			Name:  "background-noise",
			Usage: "Mix ambient noise into the simulated user's audio",
		},
		&cli.BoolFlag{
			Name:  "low-quality-microphone",
			Usage: "Publish the simulated user's audio as a low-quality microphone would capture it",
		},
		&cli.BoolFlag{
			Name:  "packet-loss",
			Usage: "Drop packets from the simulated user's audio track",
		},
		&cli.StringFlag{
			Name:  "to",
			Usage: "Call this `NUMBER` (or SIP user) and simulate against whoever answers, instead of dispatching an agent. Requires --from and --scenarios.",
		},
		&cli.StringFlag{
			Name:  "trunk",
			Usage: "Outbound SIP trunk `ID` to place --to calls through. Without it, calls go out from a LiveKit phone number.",
		},
		&cli.StringFlag{
			Name:  "from",
			Usage: "Caller `NUMBER` for --to calls: a LiveKit phone number the project owns, or a number on --trunk",
		},
	},
}

// Run flags on `simulate` are persistent, so these subcommands parse them too;
// they take a run ID instead and ignore the rest.
var simulateViewCommand = &cli.Command{
	Name:            "view",
	Usage:           "Open a previous run instead of starting a new one. No agent is started and nothing is dispatched",
	ArgsUsage:       "RUN_ID",
	HideHelpCommand: true,
	Before:          loadSimulateProject,
	Action:          runSimulateView,
}

var simulateExportCommand = &cli.Command{
	Name:            "export",
	Usage:           "Print a finished run and its per-job chat contexts to stdout as JSON. The run must have finished: completed, failed, or cancelled",
	ArgsUsage:       "RUN_ID",
	HideHelpCommand: true,
	Before:          loadSimulateProject,
	Action: func(ctx context.Context, cmd *cli.Command) error {
		runID, err := simulateRunIDArg(cmd)
		if err != nil {
			return err
		}
		return exportSimulationRunJSON(ctx, simulateProjectConfig, runID)
	},
}

// simulateGetCommand is Public-API-only: it runs only as a signed-in user. `list` (simulate_list.go) and `cancel`
// are dual-mode.
var (
	simulateGetCommand = &cli.Command{
		Name:      "get",
		Usage:     "Get a simulation run by ID",
		UsageText: "lk agent simulate get RUN_ID --project PROJECT",
		ArgsUsage: "RUN_ID",
		Metadata:  userAuthOnly,
		Action:    cloudGetSimulationRun,
		Flags:     []cli.Flag{jsonFlag},
	}

	simulateCancelCommand = &cli.Command{
		Name:            "cancel",
		Usage:           "Cancel a run that's still in progress",
		ArgsUsage:       "RUN_ID",
		HideHelpCommand: true,
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			if userAuthEnabled(cmd) {
				return nil, nil
			}
			return loadSimulateProject(ctx, cmd)
		},
		Action: cancelSimulationRunCommand,
		Flags:  []cli.Flag{jsonFlag},
	}
)

// alreadyEndedError says that the run runID has nothing to cancel, when
// status (STATUS_COMPLETED, STATUS_FAILED or STATUS_CANCELLED) is one that a
// run ends in. It is nil for a run that is still going.
func alreadyEndedError(runID, status string) error {
	var how string
	switch status {
	case livekit.SimulationRun_STATUS_COMPLETED.String():
		how = "has already completed"
	case livekit.SimulationRun_STATUS_FAILED.String():
		how = "has already failed"
	case livekit.SimulationRun_STATUS_CANCELLED.String():
		how = "was already cancelled"
	default:
		return nil
	}
	return fmt.Errorf("simulation run %s %s: nothing was cancelled", runID, how)
}

func simulationProjectID(ctx context.Context, cmd *cli.Command) (*public.Client, string, error) {
	client, conf, user, err := requireCloudClient(cmd)
	if err != nil {
		return nil, "", err
	}
	projectID, err := resolveProjectRef(ctx, cmd, conf, user, "")
	if err != nil {
		return nil, "", err
	}
	return client, projectID, nil
}

func cloudGetSimulationRun(ctx context.Context, cmd *cli.Command) error {
	client, projectID, err := simulationProjectID(ctx, cmd)
	if err != nil {
		return err
	}
	runID, err := argN(cmd, 0, "run ID")
	if err != nil {
		return err
	}
	run, err := client.GetSimulationRun(ctx, projectID, runID)
	if err != nil {
		return cloudAPIError(err)
	}
	return render.SimulationRun(out, cmd.Bool("json"), *run)
}

func cancelSimulationRunCommand(ctx context.Context, cmd *cli.Command) error {
	runID, err := argN(cmd, 0, "run ID")
	if err != nil {
		return err
	}
	if userAuthEnabled(cmd) {
		client, projectID, err := simulationProjectID(ctx, cmd)
		if err != nil {
			return err
		}
		// The API accepts the cancel of a run that has ended, and changes
		// nothing. lk reads the run first, so that it doesn't report as
		// cancelled a run that completed.
		run, err := client.GetSimulationRun(ctx, projectID, runID)
		if err != nil {
			return cloudAPIError(err)
		}
		if err := alreadyEndedError(runID, string(util.Deref(run.Status))); err != nil {
			return err
		}
		if err := client.CancelSimulationRun(ctx, projectID, runID); err != nil {
			return cloudAPIError(err)
		}
	} else {
		pc := simulateProjectConfig
		client := newSimulationClient(pc)
		cancelCtx, cancel := context.WithTimeout(ctx, simulationAPITimeout)
		defer cancel()
		run, err := getSimulationRun(cancelCtx, client, runID, pc.ProjectId)
		if err != nil {
			return fmt.Errorf("unable to read simulation run: %w", err)
		}
		if err := alreadyEndedError(runID, run.GetStatus().String()); err != nil {
			return err
		}
		if _, err := client.CancelSimulationRun(cancelCtx, &livekit.SimulationRun_Cancel_Request{
			ProjectId:       pc.ProjectId,
			SimulationRunId: runID,
		}); err != nil {
			return fmt.Errorf("unable to cancel simulation run: %w", err)
		}
	}
	return util.RenderAction(out, cmd.Bool("json"), "id", runID, "cancelled", fmt.Sprintf("Cancelled simulation run %s", util.Accented(runID)))
}

func simulateRunIDArg(cmd *cli.Command) (string, error) {
	runID := cmd.Args().First()
	if runID == "" {
		return "", fmt.Errorf("%s requires a run ID", cmd.Name)
	}
	return runID, nil
}

// runSimulateView opens a pre-existing run: nothing is spawned, so no agent
// project, entrypoint or scenarios are needed.
func runSimulateView(ctx context.Context, cmd *cli.Command) error {
	runID, err := simulateRunIDArg(cmd)
	if err != nil {
		return err
	}
	pc := simulateProjectConfig
	simCfg := &simulateConfig{
		ctx:            ctx,
		client:         newSimulationClient(pc),
		pc:             pc,
		mode:           modeView,
		simulationMode: livekit.SimulationMode_SIMULATION_MODE_TEXT,
		viewModeRunID:  runID,
	}
	if !isInteractive() {
		return runSimulateCI(ctx, simCfg)
	}
	return runSimulateTUI(simCfg)
}

// writeGeneratedScenariosTemp writes a generated run's scenarios to a temp
// scenarios.yaml; "" when the run carries none.
func writeGeneratedScenariosTemp(run *livekit.SimulationRun) (string, error) {
	group := run.GetScenarioGroup()
	if group == nil || len(group.GetScenarios()) == 0 {
		return "", nil
	}
	out, err := scenarioGroupToYAML(group)
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp("", "scenarios-*.yaml")
	if err != nil {
		return "", err
	}
	_, werr := f.Write(out)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return "", werr
	}
	return f.Name(), nil
}

var simulateScenarioCommand = &cli.Command{
	Name:            "scenario",
	Usage:           "Work with simulation scenarios",
	HideHelpCommand: true,
	Action: func(ctx context.Context, cmd *cli.Command) error {
		return cli.ShowSubcommandHelp(cmd)
	},
	Commands: []*cli.Command{
		{
			Name:      "generate",
			Usage:     "Generate a scenario from a recorded session and print it as a scenarios file",
			UsageText: "lk agent simulate scenario generate --from-session SESSION_ID > scenarios.yaml",
			Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
				if userAuthEnabled(cmd) {
					return nil, nil
				}
				return loadSimulateProject(ctx, cmd)
			},
			Action: generateScenarioCommand,
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:     "from-session",
					Usage:    "Session `ID` (RM_...) to derive the scenario from",
					Required: true,
				},
				jsonFlagWithUsage("Output the scenario as JSON, as the API returns it. It has no IDs, so it isn't a scenarios file: use the YAML output for --scenarios."),
			},
		},
	},
}

func generateScenarioCommand(ctx context.Context, cmd *cli.Command) error {
	sessionID := strings.TrimSpace(cmd.String("from-session"))
	if sessionID == "" {
		return errors.New("--from-session requires a session ID, such as RM_xxxxxxxxxxxx")
	}
	var (
		scenario *livekit.Scenario
		generate func(ctx context.Context) error
	)
	if userAuthEnabled(cmd) {
		client, projectID, err := simulationProjectID(ctx, cmd)
		if err != nil {
			return err
		}
		generate = func(ctx context.Context) error {
			s, err := client.GenerateScenarioFromSession(ctx, projectID, sessionID)
			if public.IsNotFound(err) && !public.IsProjectNotFound(err) {
				return scenarioSessionNotFoundError("project "+projectID, sessionID)
			}
			if err != nil {
				return cloudAPIError(err)
			}
			scenario = &livekit.Scenario{
				Id:                util.Deref(s.Id),
				Label:             util.Deref(s.Label),
				Instructions:      util.Deref(s.Instructions),
				AgentExpectations: util.Deref(s.AgentExpectations),
				Tags:              util.Deref(s.Tags),
				Userdata:          util.Deref(s.Userdata),
			}
			return nil
		}
	} else {
		pc := simulateProjectConfig
		client := newSimulationClient(pc)
		generate = func(ctx context.Context) error {
			resp, err := client.CreateScenarioFromSession(ctx, &livekit.Scenario_CreateFromSession_Request{
				ProjectId: pc.ProjectId,
				RoomId:    sessionID,
			})
			var twerr twirp.Error
			if errors.As(err, &twerr) && twerr.Code() == twirp.NotFound {
				return scenarioSessionNotFoundError("this project", sessionID)
			}
			if err != nil {
				return fmt.Errorf("unable to generate scenario: %w", err)
			}
			if resp.GetScenario() == nil {
				return errors.New("unexpected response from server: missing scenario")
			}
			scenario = resp.GetScenario()
			return nil
		}
	}
	if err := out.Await("Generating a scenario from session ["+util.Accented(sessionID)+"]", ctx, generate); err != nil {
		return err
	}
	if cmd.Bool("json") {
		return util.PrintJSONTo(out.ResultWriter(), scenario)
	}
	doc, err := scenarioGroupToYAML(&livekit.ScenarioGroup{Scenarios: []*livekit.Scenario{scenario}})
	if err != nil {
		return err
	}
	_, err = out.ResultWriter().Write(doc)
	return err
}

// scenarioSessionNotFoundError explains a not-found answer about the session
// to generating a scenario. The API answers a session without a recorded chat
// history and an unknown session the same way, so the error names both. It
// leaves out the API's own text: the Public API's names a simulation run, and
// the API-key path's is a chain of internal services.
func scenarioSessionNotFoundError(project, sessionID string) error {
	return fmt.Errorf("no chat history for session %s in %s: it may not exist, not be recorded, or still be processing", sessionID, project)
}

// scenarioGroupToYAML renders a ScenarioGroup as a scenarios.yaml document, the
// inverse of loadScenarioGroup.
func scenarioGroupToYAML(group *livekit.ScenarioGroup) ([]byte, error) {
	f := scenariosFile{ID: group.GetId(), Name: group.GetName()}
	if f.ID == "" {
		f.ID = utils.NewGuid(utils.ScenarioGroupPrefix)
	}
	for _, s := range group.GetScenarios() {
		ys := yamlScenario{
			ID:                s.GetId(),
			Label:             s.GetLabel(),
			Instructions:      s.GetInstructions(),
			AgentExpectations: s.GetAgentExpectations(),
			Tags:              s.GetTags(),
		}
		if ys.ID == "" {
			ys.ID = utils.NewGuid(utils.ScenarioPrefix)
		}
		if s.GetUserdata() != "" {
			var ud map[string]any
			if err := json.Unmarshal([]byte(s.GetUserdata()), &ud); err != nil {
				return nil, fmt.Errorf("failed to decode userdata for scenario %q: %w", s.GetLabel(), err)
			}
			ys.Userdata = ud
		}
		f.Scenarios = append(f.Scenarios, ys)
	}
	return yaml.Marshal(f)
}

// scenariosFile mirrors a scenarios.yaml; `userdata` is a nested mapping here
// and JSON-encoded into the proto's string field.
type scenariosFile struct {
	ID        string         `yaml:"id"`
	Name      string         `yaml:"name,omitempty"`
	Scenarios []yamlScenario `yaml:"scenarios"`
}

type yamlScenario struct {
	ID                string            `yaml:"id"`
	Label             string            `yaml:"label"`
	Instructions      string            `yaml:"instructions"`
	AgentExpectations string            `yaml:"agent_expectations"`
	Tags              map[string]string `yaml:"tags,omitempty"`
	Userdata          map[string]any    `yaml:"userdata,omitempty"`
}

type simulateConfig struct {
	ctx context.Context
	// jsonOutput is --json: the run prints its report on stderr, and the
	// finished run on stdout, as lk agent simulate export prints it.
	jsonOutput     bool
	client         *lksdk.AgentSimulationClient
	pc             *config.ProjectConfig
	numSimulations int32
	concurrency    int32
	samples        int32
	passRate       float64
	mode           simulateMode
	simulationMode livekit.SimulationMode
	agentName      string
	projectDir     string
	projectType    agentfs.ProjectType
	entrypoint     string
	scenarioGroup  *livekit.ScenarioGroup
	scenariosPath  string           // path to the --scenarios file (empty when generating from source)
	viewModeRunID  string           // non-empty when `view` opens a pre-existing run
	liveAgent      bool             // --agent-name or --to: run against an already-running agent, don't spawn one
	agentCreds     agentCredentials // what the locally started agent registers with; unset for liveAgent
	warnings       []string         // config-level warnings surfaced at setup (e.g. ignored flags)

	// impairments on the simulated user's audio, set only in SIMULATION_MODE_AUDIO
	backgroundNoise      bool
	lowQualityMicrophone bool
	packetLoss           bool

	// --to: dial this number over SIP in place of dispatching agentName
	sipCallTo  string
	sipTrunkID string
	sipNumber  string

	// named deployment of agentName to dispatch to; empty is production
	deployment string

	// named A2A text endpoint of agentName to message over HTTP; empty joins a room
	endpoint string

	// the persona's model; empty is the default
	personaModel string
}

type simulateMode int

const (
	modeScenarios simulateMode = iota
	modeGenerateFromSource
	modeView
)

const numSimulationsIgnoredWarning = "--num-simulations has no effect when --scenarios is provided (it only controls scenario generation); did you mean --concurrency?"

// simulateConfigWarnings flags configurations that silently do nothing, so the
// user learns before the run burns quota.
func simulateConfigWarnings(mode simulateMode, numSimulations int32) []string {
	if mode == modeScenarios && numSimulations > 0 {
		return []string{numSimulationsIgnoredWarning}
	}
	return nil
}

func loadScenarioGroup(path string) (*livekit.ScenarioGroup, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read scenarios file: %w", err)
	}
	var f scenariosFile
	if err := yaml.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("failed to parse scenarios file: %w", err)
	}

	if f.ID == "" {
		return nil, fmt.Errorf("scenarios file has no id")
	}
	group := &livekit.ScenarioGroup{Id: f.ID, Name: f.Name}
	seen := map[string]bool{}
	for _, s := range f.Scenarios {
		if s.ID == "" {
			return nil, fmt.Errorf("scenario %q has no id", s.Label)
		}
		if seen[s.ID] {
			return nil, fmt.Errorf("duplicate scenario id %q", s.ID)
		}
		seen[s.ID] = true
		var userdata string
		if len(s.Userdata) > 0 {
			b, err := json.Marshal(s.Userdata)
			if err != nil {
				return nil, fmt.Errorf("failed to encode userdata for scenario %q: %w", s.Label, err)
			}
			userdata = string(b)
		}
		group.Scenarios = append(group.Scenarios, &livekit.Scenario{
			Id:                s.ID,
			Label:             s.Label,
			Instructions:      s.Instructions,
			AgentExpectations: s.AgentExpectations,
			Tags:              s.Tags,
			Userdata:          userdata,
		})
	}
	return group, nil
}

func generateAgentName() string {
	const chars = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 8)
	for i := range b {
		b[i] = chars[rand.Intn(len(chars))]
	}
	return "simulation-" + string(b)
}

type PackageJSON struct {
	Scripts map[string]string `json:"scripts"`
}

// buildTaskExists reports whether package.json defines a "build" script. Such a
// task usually means the entrypoint path is nontrivial (todo: check dist/main.js).
func buildTaskExists(projectDir string) (bool, error) {
	data, err := os.ReadFile(filepath.Join(projectDir, "package.json"))
	if err != nil {
		return false, err
	}

	var pkg PackageJSON
	if err := json.Unmarshal(data, &pkg); err != nil {
		return false, err
	}

	_, ok := pkg.Scripts["build"]
	return ok, nil
}

func runSimulate(ctx context.Context, cmd *cli.Command, simulationMode livekit.SimulationMode) error {
	pc := simulateProjectConfig

	numSimulations, err := int32Flag(cmd, "num-simulations")
	if err != nil {
		return err
	}
	concurrency, err := int32Flag(cmd, "concurrency")
	if err != nil {
		return err
	}
	samples, err := int32Flag(cmd, "samples")
	if err != nil {
		return err
	}
	passRate := cmd.Float("pass-rate")
	liveAgentName := cmd.String("agent-name")
	deployment := cmd.String("deployment")
	if deployment != "" && !cmd.IsSet("agent-name") {
		return fmt.Errorf("--deployment requires --agent-name")
	}
	var endpoint string
	var endpointSet bool
	if simulationMode == livekit.SimulationMode_SIMULATION_MODE_TEXT {
		endpoint = cmd.String("endpoint")
		endpointSet = cmd.IsSet("endpoint")
	}
	if err := validateEndpointFlag(endpointSet, endpoint, cmd.IsSet("agent-name"), liveAgentName); err != nil {
		return err
	}
	var callTo, trunkID, callFrom string
	if simulationMode == livekit.SimulationMode_SIMULATION_MODE_AUDIO {
		callTo = cmd.String("to")
		trunkID = cmd.String("trunk")
		callFrom = cmd.String("from")
	}
	if trunkID != "" && callTo == "" {
		return fmt.Errorf("--trunk requires --to")
	}
	if callFrom != "" && callTo == "" {
		return fmt.Errorf("--from requires --to")
	}
	// every call needs a caller: the number simulations are placed from
	if callTo != "" && callFrom == "" {
		return fmt.Errorf("--to requires --from")
	}

	// never auto-discovered: an explicit --scenarios file is the source of
	// truth, otherwise scenarios are generated from the agent's source
	scenariosPath := cmd.String("scenarios")
	if samples > 1 && scenariosPath == "" {
		return fmt.Errorf("--samples requires --scenarios (generated scenarios are not sampled more than once)")
	}
	if cmd.IsSet("pass-rate") && samples < 2 {
		return fmt.Errorf("--pass-rate requires --samples (a single sample must always pass)")
	}
	if passRate <= 0 || passRate > 1 {
		return fmt.Errorf("--pass-rate must be greater than 0 and at most 1 (got %g)", passRate)
	}

	var (
		agentName   string
		projectDir  string
		projectType agentfs.ProjectType
		entrypoint  string
		liveAgent   bool
	)

	// localSource finds the agent project in the working directory and its
	// entrypoint: what a local run starts, and what scenarios are generated
	// from.
	localSource := func() error {
		projectDir, projectType, err = agentfs.DetectProjectRoot(".")
		if err != nil {
			return err
		}

		entrypointArg := cmd.Args().First()

		// check if a script called "build" exists in the package.json, if so, refuse to discover the
		// entrypoint: build tasks usually mean the entrypoint path is nontrivial (e.g. dist/main.js)
		if projectType.IsNode() && entrypointArg == "" {
			buildTaskDoesExist, err := buildTaskExists(projectDir)
			if err != nil {
				return err
			} else if buildTaskDoesExist {
				return fmt.Errorf("you currently have a build task in your package.json, but no entrypoint was explicitly given; so you must add an entrypoint to the simulate cli")
			}
		}

		entrypoint, err = findEntrypoint(projectDir, entrypointArg, projectType)
		return err
	}

	// --agent-name (even empty) means: run against an already-running agent,
	// don't spawn one. https://docs.livekit.io/agents/server/agent-dispatch/#automatic
	var generatedForLiveAgent bool
	if callTo != "" {
		// nothing is spawned, so there's no source to generate scenarios from.
		if scenariosPath == "" {
			return fmt.Errorf("--to requires --scenarios (no source to generate scenarios from when calling a number)")
		}
		liveAgent = true
	} else if cmd.IsSet("agent-name") {
		liveAgent = true
		agentName = liveAgentName
		// Nothing is spawned, but scenarios can still be generated from the
		// agent's source when the command runs from its directory.
		if scenariosPath == "" {
			if err := localSource(); err != nil {
				return fmt.Errorf("--agent-name without --scenarios generates scenarios from the agent's source in this directory, and that failed: %w. "+
					"Run it from the agent's directory, or pass --scenarios", err)
			}
			generatedForLiveAgent = true
		}
	} else {
		agentName = generateAgentName()
		if err := localSource(); err != nil {
			return err
		}
	}

	var scenarioGroup *livekit.ScenarioGroup
	if scenariosPath != "" {
		if err := ensureScenarioIDs(cmd, scenariosPath); err != nil {
			return err
		}
		scenarioGroup, err = loadScenarioGroup(scenariosPath)
		if err != nil {
			return err
		}
	}

	mode := modeGenerateFromSource
	if scenarioGroup != nil && len(scenarioGroup.Scenarios) > 0 {
		mode = modeScenarios
	}

	if mode == modeGenerateFromSource {
		// A scenario file with no scenarios in it, for an agent that isn't
		// started from source here: there is nothing to generate from.
		if projectDir == "" {
			return fmt.Errorf("%s has no scenarios to run", scenariosPath)
		}
		if err := confirmSourceUpload(cmd, projectDir); err != nil {
			return err
		}
	}

	// Resolved before the TUI starts: getting a key may ask for one. After the
	// scenarios load and the upload is confirmed, so a bad file or a declined
	// upload doesn't leave a new key behind.
	var agentCreds agentCredentials
	if !liveAgent {
		if agentCreds, err = simulationAgentCredentials(ctx, cmd, pc, projectDir); err != nil {
			return err
		}
	}

	simClient := newSimulationClient(pc)

	simCfg := &simulateConfig{
		ctx:            ctx,
		client:         simClient,
		pc:             pc,
		numSimulations: numSimulations,
		concurrency:    concurrency,
		samples:        samples,
		passRate:       passRate,
		mode:           mode,
		simulationMode: simulationMode,
		agentName:      agentName,
		deployment:     deployment,
		endpoint:       endpoint,
		personaModel:   cmd.String("persona-model"),
		projectDir:     projectDir,
		projectType:    projectType,
		entrypoint:     entrypoint,
		scenarioGroup:  scenarioGroup,
		scenariosPath:  scenariosPath,
		liveAgent:      liveAgent,
		agentCreds:     agentCreds,
		warnings:       simulateConfigWarnings(mode, numSimulations),
	}
	if generatedForLiveAgent {
		simCfg.warnings = append(simCfg.warnings, fmt.Sprintf(
			"scenarios are generated from the source in %s, and run against the agent that is already running, which may run other code", projectDir))
	}

	if simulationMode == livekit.SimulationMode_SIMULATION_MODE_AUDIO {
		simCfg.backgroundNoise = cmd.Bool("background-noise")
		simCfg.lowQualityMicrophone = cmd.Bool("low-quality-microphone")
		simCfg.packetLoss = cmd.Bool("packet-loss")
		simCfg.sipCallTo = callTo
		simCfg.sipTrunkID = trunkID
		simCfg.sipNumber = callFrom
	}

	// The TUI takes the terminal, so a run that prints JSON has none.
	simCfg.jsonOutput = cmd.Bool("json")
	if simCfg.jsonOutput || !isInteractive() {
		return runSimulateCI(ctx, simCfg)
	}
	return runSimulateTUI(simCfg)
}

func isInteractive() bool {
	if os.Getenv("CI") != "" {
		return false
	}
	return isatty.IsTerminal(os.Stdin.Fd()) && isatty.IsTerminal(os.Stdout.Fd())
}

// confirmSourceUpload makes the user agree before their agent's source is
// uploaded to LiveKit Cloud.
func confirmSourceUpload(cmd *cli.Command, projectDir string) error {
	if cmd.Bool("yes") {
		return nil
	}
	if !isInteractive() {
		return fmt.Errorf(
			"generating scenarios from source uploads your agent's code (%s) to LiveKit Cloud; re-run with --yes to confirm",
			projectDir,
		)
	}
	confirmed := false
	err := huh.NewForm(huh.NewGroup(huh.NewConfirm().
		Title("Upload source to LiveKit Cloud?").
		Description(fmt.Sprintf(
			"No --scenarios file was provided, so test scenarios will be generated\n"+
				"from your agent's code. This uploads %s to LiveKit Cloud.",
			util.Accented(projectDir),
		)).
		Affirmative("Upload").
		Negative("Cancel").
		Value(&confirmed))).
		WithTheme(util.FormTheme()).
		Run()
	if err != nil {
		return err
	}
	if !confirmed {
		return fmt.Errorf("aborted: source upload was not confirmed")
	}
	return nil
}

// --- Shared lifecycle functions used by both TUI and CI modes ---

// agentLauncher owns the agent subprocess lifecycle around the TUI. Stop kills
// the worker even when the TUI quits mid-start; a leaked worker keeps its port
// bound and breaks the next run.
type agentLauncher struct {
	done chan struct{}
	proc *AgentProcess
	err  error
}

func launchSimulationAgent(c *simulateConfig) *agentLauncher {
	l := &agentLauncher{done: make(chan struct{})}
	go func() {
		l.proc, l.err = startSimulationAgent(c, nil)
		close(l.done)
	}()
	return l
}

func (l *agentLauncher) Wait() (*AgentProcess, error) {
	<-l.done
	return l.proc, l.err
}

// Stop kills the agent once the start attempt finishes (bounded wait) and
// returns it for post-exit reporting.
func (l *agentLauncher) Stop() *AgentProcess {
	select {
	case <-l.done:
	case <-time.After(10 * time.Second):
		return nil
	}
	if l.proc != nil {
		l.proc.Kill()
	}
	return l.proc
}

// ForceStop kills the agent immediately, without the SIGINT grace.
func (l *agentLauncher) ForceStop() {
	<-l.done
	if l.proc != nil {
		l.proc.ForceKill()
	}
}

func startSimulationAgent(c *simulateConfig, forwardOutput io.Writer) (*AgentProcess, error) {
	// The credentials go in the environment only: other users on the machine
	// can read a process's arguments, and the Python and Node SDKs' start
	// read LIVEKIT_URL, LIVEKIT_API_KEY and LIVEKIT_API_SECRET from it.
	args := []string{
		"start",
		"--log-level", normalizeLogLevel(c.projectType, "DEBUG"),
		// disable the worker load limit so the run can saturate the agent
		"--simulation",
	}

	// --log-format is a Python-only flag; the Node CLI doesn't accept it.
	if c.projectType.IsPython() {
		args = append(args, "--log-format", "colored")
	}

	return startAgent(AgentStartConfig{
		Dir:         c.projectDir,
		Entrypoint:  c.entrypoint,
		ProjectType: c.projectType,
		CLIArgs:     args,
		Env: []string{
			// register under the dispatch name regardless of any agent_name
			// hardcoded in the user's code
			"LIVEKIT_AGENT_NAME_OVERRIDE=" + c.agentName,
			"LIVEKIT_URL=" + c.agentCreds.url,
			"LIVEKIT_API_KEY=" + c.agentCreds.apiKey,
			"LIVEKIT_API_SECRET=" + c.agentCreds.apiSecret,
			// the agent under test is spawned locally, so the SDK reads it as
			// neither hosted nor dev and falls back to the local v1-mini turn
			// detector and VAD interruption. Deployed, the same agent gets cloud
			// EOT and adaptive interruption; simulating the weaker pair measures
			// turn-taking the user will never ship. This env var is what the SDK
			// gates both defaults on.
			"LIVEKIT_DEV_MODE=1",
		},
		ReadySignal:   "registered worker",
		ForwardOutput: forwardOutput,
	})
}

// ciFromEnv reports the pipeline that started this run, so the dashboard can
// link a run back to it. GitHub Actions is the only provider recognized; nil
// means the run did not come from one.
func ciFromEnv() *livekit.SimulationRun_CI {
	if os.Getenv("GITHUB_ACTIONS") == "" {
		return nil
	}
	// On a pull_request event GITHUB_REF_NAME is "<number>/merge", which names
	// neither a branch nor a tag; the head ref is the branch under test.
	ref := os.Getenv("GITHUB_REF_NAME")
	if head := os.Getenv("GITHUB_HEAD_REF"); head != "" {
		ref = head
	}
	var pullRequest string
	if gitRef := os.Getenv("GITHUB_REF"); strings.HasPrefix(gitRef, "refs/pull/") {
		pullRequest, _, _ = strings.Cut(strings.TrimPrefix(gitRef, "refs/pull/"), "/")
	}
	return &livekit.SimulationRun_CI{
		Provider:    "github_actions",
		CommitSha:   os.Getenv("GITHUB_SHA"),
		Ref:         ref,
		PullRequest: pullRequest,
		RunUrl: fmt.Sprintf("%s/%s/actions/runs/%s",
			os.Getenv("GITHUB_SERVER_URL"), os.Getenv("GITHUB_REPOSITORY"), os.Getenv("GITHUB_RUN_ID")),
		Actor: os.Getenv("GITHUB_ACTOR"),
	}
}

func validateEndpointFlag(endpointSet bool, endpoint string, agentNameSet bool, agentName string) error {
	if !endpointSet && endpoint == "" {
		return nil
	}
	if endpoint == "" {
		return fmt.Errorf("--endpoint requires a non-empty name")
	}
	if agentNameSet && agentName == "" {
		return fmt.Errorf("--endpoint requires a non-empty --agent-name")
	}
	if err := protoagent.ValidateEndpointName(endpoint); err != nil {
		return fmt.Errorf("--endpoint: %w (got %q)", err, endpoint)
	}
	return nil
}

func buildCreateSimulationRunRequest(c *simulateConfig) *livekit.SimulationRun_Create_Request {
	req := &livekit.SimulationRun_Create_Request{
		AgentName:            c.agentName,
		Deployment:           c.deployment,
		Endpoint:             c.endpoint,
		NumSimulations:       c.numSimulations,
		Mode:                 c.simulationMode,
		BackgroundNoise:      c.backgroundNoise,
		LowQualityMicrophone: c.lowQualityMicrophone,
		PacketLoss:           c.packetLoss,
		SipCallTo:            c.sipCallTo,
		SipTrunkId:           c.sipTrunkID,
		SipNumber:            c.sipNumber,
		Ci:                   ciFromEnv(),
		PersonaModel:         c.personaModel,
	}
	if c.concurrency > 0 {
		req.Concurrency = &c.concurrency
	}
	if c.mode == modeScenarios {
		req.ScenarioGroup = c.scenarioGroup
		if c.samples > 1 {
			req.Sampling = &livekit.SimulationRun_SamplingOptions{Samples: c.samples, PassRate: c.passRate}
		}
	}
	return req
}

func createSimulationRun(ctx context.Context, c *simulateConfig) (string, *livekit.PresignedPostRequest, error) {
	req := buildCreateSimulationRunRequest(c)

	resp, err := c.client.CreateSimulationRun(ctx, req)
	if err != nil {
		return "", nil, fmt.Errorf("failed to create simulation: %w", err)
	}
	return resp.SimulationRunId, resp.PresignedPostRequest, nil
}

func uploadSource(ctx context.Context, client *lksdk.AgentSimulationClient, runID string, presigned *livekit.PresignedPostRequest, projectDir, entrypoint string) error {
	if presigned == nil {
		return fmt.Errorf("server did not return upload URL")
	}
	var buf bytes.Buffer
	if err := cloudagents.CreateSourceTarball(os.DirFS(projectDir), nil, &buf); err != nil {
		return fmt.Errorf("failed to create source archive: %w", err)
	}
	if err := cloudagents.MultipartUpload(presigned.Url, presigned.Values, &buf); err != nil {
		return fmt.Errorf("failed to upload source: %w", err)
	}
	if _, err := client.ConfirmSimulationSourceUpload(ctx, &livekit.SimulationRun_ConfirmSourceUpload_Request{
		SimulationRunId: runID,
		CodeEntrypoint:  entrypoint,
	}); err != nil {
		return fmt.Errorf("failed to confirm upload: %w", err)
	}
	return nil
}

// getSimulationRun carries the project ID because the server accepts either an
// API key or a session token, and the session path cannot resolve the run
// without it.
func getSimulationRun(ctx context.Context, client *lksdk.AgentSimulationClient, runID, projectID string) (*livekit.SimulationRun, error) {
	resp, err := client.GetSimulationRun(ctx, &livekit.SimulationRun_Get_Request{
		SimulationRunId: runID,
		ProjectId:       projectID,
	})
	if err != nil {
		return nil, err
	}
	return resp.Run, nil
}

func isTerminalRunStatus(status livekit.SimulationRun_Status) bool {
	return status == livekit.SimulationRun_STATUS_COMPLETED ||
		status == livekit.SimulationRun_STATUS_FAILED ||
		status == livekit.SimulationRun_STATUS_CANCELLED
}

// isTerminalJobStatus reports whether a job will never change again.
func isTerminalJobStatus(status livekit.SimulationRun_Job_Status) bool {
	return status == livekit.SimulationRun_Job_STATUS_COMPLETED ||
		status == livekit.SimulationRun_Job_STATUS_FAILED
}

// cloudAPIURL returns the cloud API that serves the environment a LiveKit Cloud
// project lives in, or "" when the project URL is not a recognized cloud host.
// Simulation RPCs are only accepted by the API of the project's own
// environment, so a staging project must not be sent to the production API.
func cloudAPIURL(wsURL string) string {
	switch host, _ := cloudProject(wsURL); host {
	case "cloud.livekit.io":
		return cloudAPIServerURL
	case "cloud.staging.livekit.io":
		return stagingCloudAPIServerURL
	}
	return ""
}

// dashboardBaseURL returns the cloud dashboard URL for the project whose
// credentials the simulation runs under, so a staging project links to the
// staging dashboard without any flag. When the project URL is not a recognized
// cloud host, it falls back to deriving the dashboard from --server-url; the
// production cloud API and dashboard hosts differ only by "-api":
//
//	https://cloud-api.livekit.io -> https://cloud.livekit.io
func dashboardBaseURL() string {
	if simulateProjectConfig != nil {
		if host, _ := cloudProject(simulateProjectConfig.URL); host != "" {
			return "https://" + host
		}
	}
	if base := strings.Replace(serverURL, "cloud-api", "cloud", 1); base != serverURL {
		return base
	}
	return dashboardURL
}

// simulateCommandHint returns a `simulate` command targeting an existing run,
// carrying over the resolved project and --server-url when the run lives
// somewhere other than the project's own cloud API (e.g. a local stack), so the
// printed command targets the same project and environment regardless of which
// project is default when it is run, and in the same auth mode. The project name is empty when credentials came
// from flags or the environment rather than a configured project, and no
// --project would resolve those.
// The binary name comes from argv[0] so a renamed or path-qualified lk is
// reproduced verbatim.
func simulateCommandHint(subcommand, runID string) string {
	binary := "lk"
	if len(os.Args) > 0 && os.Args[0] != "" {
		binary = os.Args[0]
	}
	hint := binary + " agent simulate " + subcommand + " " + runID
	if simulateProjectConfig != nil && simulateProjectConfig.Name != "" {
		hint += " --project " + simulateProjectConfig.Name
	}
	projectAPI := ""
	if simulateProjectConfig != nil {
		projectAPI = cloudAPIURL(simulateProjectConfig.URL)
	}
	if projectAPI == "" {
		projectAPI = cloudAPIServerURL
	}
	// A mode chosen by flag isn't in effect when the printed command runs.
	if authFlagUsed != "" {
		hint += " " + authFlagUsed
	}
	if serverURL != projectAPI {
		hint += " --server-url " + serverURL
	}
	return hint
}

func viewCommandHint(runID string) string {
	return simulateCommandHint("view", runID)
}

func exportCommandHint(runID string) string {
	return simulateCommandHint("export", runID) + " > " + runID + ".json"
}

// In view mode the re-open hint would echo the command the user just ran, so
// only the export hint is worth printing.
func writeSimulationRunHints(w io.Writer, runID string, viewing bool) {
	if !viewing {
		fmt.Fprintf(w, "To re-open this simulation, run: %s\n", viewCommandHint(runID))
	}
	fmt.Fprintf(w, "To export replay JSON, run: %s\n", exportCommandHint(runID))
}

func simulationDashboardURL(projectID, runID string) string {
	if projectID == "" || runID == "" {
		return ""
	}
	return fmt.Sprintf("%s/projects/%s/simulations/runs/%s", dashboardBaseURL(), projectID, runID)
}

func simulationJobDashboardURL(projectID, runID, jobID string) string {
	base := simulationDashboardURL(projectID, runID)
	if base == "" || jobID == "" {
		return ""
	}
	return fmt.Sprintf("%s?job=%s", base, jobID)
}

// simulationItemDashboardURL points at a single chat item within a job, the
// target of a <ref> citation in the run summary.
func simulationItemDashboardURL(projectID, runID, jobID, itemID string) string {
	base := simulationJobDashboardURL(projectID, runID, jobID)
	if base == "" || itemID == "" {
		return base
	}
	return fmt.Sprintf("%s&item=%s", base, itemID)
}

func cancelSimulationRun(client *lksdk.AgentSimulationClient, projectID, runID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client.CancelSimulationRun(ctx, &livekit.SimulationRun_Cancel_Request{
		ProjectId:       projectID,
		SimulationRunId: runID,
	}); err != nil {
		out.Warnf("Warning: failed to cancel run: %v", err)
	} else {
		out.Status("Run cancelled")
	}
}

// sortedJobs orders a run's jobs so every sample of a scenario sits together,
// scenarios in scenarios.yaml order, then by job ID: the backend's ordering
// shuffles rows as statuses change.
func sortedJobs(run *livekit.SimulationRun) []*livekit.SimulationRun_Job {
	order := make(map[string]int, len(run.GetScenarioGroup().GetScenarios()))
	for i, sc := range run.GetScenarioGroup().GetScenarios() {
		order[sc.GetId()] = i
	}
	jobs := make([]*livekit.SimulationRun_Job, len(run.Jobs))
	copy(jobs, run.Jobs)
	sort.Slice(jobs, func(i, j int) bool {
		a, b := jobs[i], jobs[j]
		if a.GetScenarioId() != b.GetScenarioId() {
			return order[a.GetScenarioId()] < order[b.GetScenarioId()]
		}
		if a.GetSample() != b.GetSample() {
			return a.GetSample() < b.GetSample()
		}
		return a.GetId() < b.GetId()
	})
	return jobs
}

// defaultPassRate lets a scenario flake once in three before it fails. At
// three samples every rate in [0.5, 0.833] rounds to the same two samples.
const defaultPassRate = 0.75

// runSamples is the run's samples per scenario, 1 when it did not repeat.
func runSamples(run *livekit.SimulationRun) int32 {
	if k := run.GetSampling().GetSamples(); k > 1 {
		return k
	}
	return 1
}

// requiredSamples is how many of a scenario's samples must pass for the
// scenario to pass. Always at least one: a rate low enough to round to zero
// would pass a scenario that never succeeded.
func requiredSamples(run *livekit.SimulationRun) int {
	k := runSamples(run)
	if k < 2 {
		return 1
	}
	return max(1, int(math.Round(run.GetSampling().GetPassRate()*float64(k))))
}

// scenarioFailureCounts is the run's verdict: how many scenarios it holds and
// how many of them finished below the pass rate. An unsampled run has one job
// per scenario, so this counts failed jobs exactly as it always did.
func scenarioFailureCounts(run *livekit.SimulationRun) (scenarios, failed int) {
	required := requiredSamples(run)
	byScenario := map[string][]*livekit.SimulationRun_Job{}
	for _, j := range run.GetJobs() {
		key := j.GetScenarioId()
		if key == "" {
			key = j.GetId()
		}
		byScenario[key] = append(byScenario[key], j)
	}
	for _, samples := range byScenario {
		scenarios++
		passed, unfinished := 0, 0
		for _, j := range samples {
			switch {
			case j.Status == livekit.SimulationRun_Job_STATUS_COMPLETED:
				passed++
			case !isTerminalJobStatus(j.Status):
				unfinished++
			}
		}
		if passed < required && passed+unfinished < required {
			failed++
		}
	}
	return
}

// scenarioPassCounts folds a repeated run's jobs into scenarios: how many
// have every sample finished, and of those how many passed at least once
// (pass@k) and every time (pass^k). Zero scenarios when the run did not
// repeat, so callers can skip the line.
func scenarioPassCounts(run *livekit.SimulationRun) (scenarios, passAny, passAll int) {
	k := int(runSamples(run))
	if k < 2 {
		return
	}
	type tally struct{ terminal, passed int }
	tallies := map[string]*tally{}
	for _, j := range run.Jobs {
		if j.GetScenarioId() == "" {
			continue
		}
		t := tallies[j.GetScenarioId()]
		if t == nil {
			t = &tally{}
			tallies[j.GetScenarioId()] = t
		}
		if isTerminalJobStatus(j.Status) {
			t.terminal++
		}
		if j.Status == livekit.SimulationRun_Job_STATUS_COMPLETED {
			t.passed++
		}
	}
	for _, t := range tallies {
		if t.terminal < k {
			continue
		}
		scenarios++
		if t.passed > 0 {
			passAny++
		}
		if t.passed == k {
			passAll++
		}
	}
	return
}

// passRateLine is the pass@k / pass^k summary, or "" when the run did not
// repeat or no scenario has finished every sample.
func passRateLine(run *livekit.SimulationRun) string {
	scenarios, passAny, passAll := scenarioPassCounts(run)
	if scenarios == 0 {
		return ""
	}
	k := runSamples(run)
	return fmt.Sprintf("pass@%d %d/%d (%.2f), pass^%d %d/%d (%.2f)",
		k, passAny, scenarios, float64(passAny)/float64(scenarios),
		k, passAll, scenarios, float64(passAll)/float64(scenarios))
}

// sampleSuffix marks a job's sample when the run repeated scenarios.
func sampleSuffix(run *livekit.SimulationRun, job *livekit.SimulationRun_Job) string {
	if runSamples(run) < 2 || job.GetSample() == 0 {
		return ""
	}
	return fmt.Sprintf(" (sample %d/%d)", job.GetSample(), runSamples(run))
}

func simulationJobCounts(run *livekit.SimulationRun) (total, done, passed, failed int) {
	if run == nil {
		return
	}
	total = len(run.Jobs)
	for _, j := range run.Jobs {
		switch j.Status {
		case livekit.SimulationRun_Job_STATUS_COMPLETED:
			done++
			passed++
		case livekit.SimulationRun_Job_STATUS_FAILED:
			done++
			failed++
		}
	}
	return
}

func decodeRunSummaryStrict(run *livekit.SimulationRun) (*livekit.SimulationRunSummary, error) {
	if run == nil || len(run.SummaryZstd) == 0 {
		return nil, nil
	}
	dec, err := zstd.NewReader(nil)
	if err != nil {
		return nil, fmt.Errorf("create zstd decoder: %w", err)
	}
	defer dec.Close()
	raw, err := dec.DecodeAll(run.SummaryZstd, nil)
	if err != nil {
		return nil, fmt.Errorf("decompress summary: %w", err)
	}
	summary := &livekit.SimulationRunSummary{}
	if err := proto.Unmarshal(raw, summary); err != nil {
		return nil, fmt.Errorf("unmarshal summary: %w", err)
	}
	return summary, nil
}

func decodeRunSummary(run *livekit.SimulationRun) *livekit.SimulationRunSummary {
	summary, _ := decodeRunSummaryStrict(run)
	return summary
}
