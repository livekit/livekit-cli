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
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os/signal"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/console"
	"github.com/livekit/livekit-cli/v3/pkg/portaudio"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

func init() {
	AgentCommands[0].Commands = append(AgentCommands[0].Commands, consoleCommand)
}

var consoleCommand = &cli.Command{
	Name:      "console",
	Usage:     "Talk to a local agent yourself, by voice or by typing",
	ArgsUsage: "[entrypoint] [-- node/python-args...]",
	Description: `Runs your agent locally and connects it straight to your microphone and
speakers, so you can try it out as a user would without joining a LiveKit
room. This is the interactive, human-facing way to test an agent; the
terminal shows the live transcript, tool calls, handoffs, and latency metrics.

Keys while it runs:

   m        mute or unmute the microphone
   ctrl+t   switch between voice and text mode (type a turn, press enter)
   ?        show shortcuts
   q        quit (ctrl+c in text mode)

Use --endpoint chat to talk to a named Python Agents 2.0 text endpoint.
Start directly in text mode with --text: STT and TTS are turned off, so only
your LLM and tools run. Pick audio devices with --input-device and
--output-device (see --list-devices), and use --record to save the audio and a
session report under console-recordings/.

The agent is the project in the current directory (or nearest parent) with its
default entrypoint, or the file you name:

   lk agent console src/my_agent.py
   lk agent console agent.ts -- --env-file=.env   # args after -- go to node/python

Console needs a terminal. For scripts and coding agents that drive a
conversation one command at a time, use "lk agent debugger" instead.

` + consoleCredentialsHelp,
	// Hide the implicit `help` subcommand so shell completion falls back to
	// native filename completion for the entrypoint arg (see startCommand).
	HideHelpCommand: true,
	Flags: []cli.Flag{
		&cli.IntFlag{
			Name:    "port",
			Aliases: []string{"p"},
			Usage:   "TCP `PORT` for agent communication. Defaults to 0 (auto-select).",
			Value:   0,
		},
		&cli.StringFlag{
			Name:  "input-device",
			Usage: "Input device index or `NAME` substring.",
		},
		&cli.StringFlag{
			Name:  "output-device",
			Usage: "Output device index or `NAME` substring.",
		},
		&cli.BoolFlag{
			Name:  "list-devices",
			Usage: "List available audio devices and exit.",
		},
		&cli.BoolFlag{
			Name:  "no-aec",
			Usage: "Disable acoustic echo cancellation.",
		},
		&cli.BoolFlag{
			Name:    "text",
			Aliases: []string{"t"},
			Usage:   "Start in text mode instead of audio mode.",
		},
		consoleEndpointFlag,
		&cli.BoolFlag{
			Name:  "record",
			Usage: "Record audio and a session report to console-recordings/.",
		},
	},
	Action: runConsole,
}

func runConsole(ctx context.Context, cmd *cli.Command) error {
	endpoint := cmd.String("endpoint")
	textMode := cmd.Bool("text") || cmd.IsSet("endpoint")

	var inputDev, outputDev *portaudio.DeviceInfo
	if !textMode {
		if err := portaudio.Initialize(); err != nil {
			return fmt.Errorf("failed to initialize PortAudio: %w", err)
		}
		defer portaudio.Terminate()

		if cmd.Bool("list-devices") {
			return listDevices()
		}

		var err error
		if q := cmd.String("input-device"); q != "" {
			inputDev, err = portaudio.FindDevice(q, true)
		} else {
			inputDev, err = portaudio.DefaultInputDevice()
		}
		if err != nil {
			return fmt.Errorf("input device: %w", err)
		}

		if q := cmd.String("output-device"); q != "" {
			outputDev, err = portaudio.FindDevice(q, false)
		} else {
			outputDev, err = portaudio.DefaultOutputDevice()
		}
		if err != nil {
			return fmt.Errorf("output device: %w", err)
		}
	}

	port := cmd.Int("port")
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	var err error
	server, err := console.NewTCPServer(addr)
	if err != nil {
		return err
	}
	defer server.Close()

	actualAddr := server.Addr().String()
	if inputDev != nil {
		out.Statusf("Input:  %s", inputDev.Name)
		out.Statusf("Output: %s", outputDev.Name)
	}

	projectDir, projectType, entrypoint, err := detectProject(cmd)
	if err != nil {
		return err
	}

	if err := validateConsoleEndpoint(cmd, projectType); err != nil {
		return err
	}
	out.Statusf("Detected %s agent (%s in %s)", projectType.Lang(), util.Accented(entrypoint), util.Accented(projectDir))

	// Resolve credentials before the TUI takes the terminal. Console runs the
	// agent here, so an agent with its own providers needs no LiveKit key:
	// without one lk warns (how to add one, for LiveKit Inference) and starts
	// it anyway.
	credsEnv, err := resolveOptionalCredentials(ctx, cmd, projectDir)
	if err != nil {
		return err
	}

	// Show spinner while starting agent
	stopSpinner := startSpinner("Starting agent")
	agentProc, err := startAgent(AgentStartConfig{
		Dir:         projectDir,
		Entrypoint:  entrypoint,
		ProjectType: projectType,
		RuntimeArgs: forwardedArgs(cmd),
		CLIArgs:     buildConsoleArgs(actualAddr, cmd.Bool("record"), endpoint),
		FailSignals: consoleCrashSignals,
		Env:         credsEnv,
	})
	if err != nil {
		stopSpinner()
		return fmt.Errorf("failed to start agent: %w", err)
	}
	defer agentProc.Kill()

	// Stream agent logs to the TUI
	agentProc.LogStream = make(chan string, 1024)

	// Wait for TCP connection, agent crash, timeout, or cancellation
	type acceptResult struct {
		conn net.Conn
		err  error
	}
	acceptCh := make(chan acceptResult, 1)
	go func() {
		conn, err := server.Accept()
		acceptCh <- acceptResult{conn, err}
	}()

	var conn net.Conn
	select {
	case res := <-acceptCh:
		stopSpinner()
		if res.err != nil {
			return fmt.Errorf("agent connection: %w", res.err)
		}
		conn = res.conn
	case err := <-agentProc.Done():
		stopSpinner()
		if err != nil {
			return fmt.Errorf("the agent exited before connecting: %w\n\n%s", err, consoleExitDetail(agentProc, endpoint))
		}
		return fmt.Errorf("the agent exited before connecting.\n\n%s", consoleExitDetail(agentProc, endpoint))
	case <-agentProc.Failed():
		stopSpinner()
		// The crash marker arrives mid-traceback; give trailing output a moment.
		time.Sleep(500 * time.Millisecond)
		return fmt.Errorf("the agent job crashed before connecting.\n\n%s", consoleExitDetail(agentProc, endpoint))
	case <-time.After(60 * time.Second):
		stopSpinner()
		return fmt.Errorf("timed out waiting for the agent to connect.\n\n%s", consoleExitDetail(agentProc, endpoint))
	case <-ctx.Done():
		stopSpinner()
		return ctx.Err()
	}
	pipeline, err := console.NewPipeline(console.PipelineConfig{
		InputDevice:  inputDev,
		OutputDevice: outputDev,
		NoAEC:        cmd.Bool("no-aec"),
		Conn:         conn,
	})
	if err != nil {
		return fmt.Errorf("pipeline: %w", err)
	}

	pipelineCtx, pipelineCancel := context.WithCancel(ctx)
	defer pipelineCancel()

	go func() {
		pipeline.Start(pipelineCtx)
	}()

	// Redirect Go's default logger to discard so it doesn't corrupt the TUI
	log.SetOutput(io.Discard)

	// Remove the global SIGINT handler (from signal.NotifyContext in main.go)
	// so that ctrl+C in raw mode reaches Bubble Tea as a key event, and after
	// the TUI exits, a ctrl+C during cleanup uses the default handler (terminate).
	signal.Reset(syscall.SIGINT)

	var inputDevName, outputDevName string
	if inputDev != nil {
		inputDevName = inputDev.Name
	}
	if outputDev != nil {
		outputDevName = outputDev.Name
	}
	model := newConsoleModel(pipeline, pipelineCancel, agentProc, inputDevName, outputDevName, textMode)
	model.endpoint = endpoint
	p := tea.NewProgram(model, tea.WithoutSignalHandler())

	if _, err := p.Run(); err != nil {
		return err
	}

	return nil
}

func listDevices() error {
	devices, err := portaudio.ListDevices()
	if err != nil {
		return err
	}

	headerStyle := lipgloss.NewStyle().Bold(true).Foreground(util.Brand())
	defaultStyle := lipgloss.NewStyle().Foreground(util.Success())

	out.Result(headerStyle.Render(fmt.Sprintf("  %-4s %-8s %-45s %s", "#", "Type", "Name", "Default")))
	out.Result(strings.Repeat("─", 70))

	for _, d := range devices {
		devType := ""
		if d.MaxInputChannels > 0 && d.MaxOutputChannels > 0 {
			devType = "Both"
		} else if d.MaxInputChannels > 0 {
			devType = "Input"
		} else {
			devType = "Output"
		}

		defStr := ""
		if d.IsDefaultInput {
			defStr += defaultStyle.Render("✓ input")
		}
		if d.IsDefaultOutput {
			if defStr != "" {
				defStr += " "
			}
			defStr += defaultStyle.Render("✓ output")
		}

		out.Resultf("  %-4d %-8s %-45s %s\n", d.Index, devType, d.Name, defStr)
	}

	return nil
}
