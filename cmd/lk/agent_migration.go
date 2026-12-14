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
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/agentfs"
	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
	"github.com/livekit/livekit-cli/v3/pkg/util"
	"github.com/livekit/protocol/livekit/agent"
)

func init() {
	AgentCommands[0].Commands = append(AgentCommands[0].Commands, &cli.Command{
		Name: "migration", Metadata: userAuthOnly,
		Usage:       "Dry-run a Python starter deploy or rollback against an existing thread",
		Description: "Read both uv.lock files, resolve entrypoints, inspect the fixture's schema and read one stored event. Unknown reader versions block the check. This command never deploys, executes project code, writes a fixture or migrates data.",
		Flags: []cli.Flag{jsonFlag,
			&cli.StringFlag{Name: "thread-id", Required: true, Usage: "Representative populated test fixture (AT_…)"},
			&cli.StringFlag{Name: "candidate", Value: ".", Usage: "Path of the candidate project"},
			&cli.StringFlag{Name: "prior", Required: true, Usage: "Path of the retained prior release"},
			&cli.StringFlag{Name: "operation", Value: "deploy", Usage: "deploy targets the candidate, rollback targets the prior release"},
		},
		Action: projectRead(migrationOptions, migrationCheck),
	})
}

type migrationPin struct {
	Entrypoint string   `json:"entrypoint"`
	Source     string   `json:"entrypointSha256"`
	Lock       string   `json:"lockSha256"`
	SDK        string   `json:"sdk"`
	Plugins    []string `json:"plugins"`
	Schema     int      `json:"threadSchema,omitempty"`
}

type migrationReport struct {
	Project       string       `json:"projectId"`
	Thread        string       `json:"threadId"`
	Operation     string       `json:"operation"`
	Candidate     migrationPin `json:"candidate"`
	Prior         migrationPin `json:"prior"`
	SchemaState   string       `json:"schemaState"`
	SchemaVersion string       `json:"schemaVersion"`
	Tip           string       `json:"tip"`
	ReadEvent     bool         `json:"readEvent"`
	Blockers      []string     `json:"blockers"`
	Remaining     []string     `json:"remainingChecks"`
}

func migrationOptions(cmd *cli.Command) (migrationReport, error) {
	o := migrationReport{Thread: cmd.String("thread-id"), Operation: cmd.String("operation"), Blockers: []string{},
		Remaining: []string{"Test the candidate write and prior-reader recovery on a separate fixture.", "Keep the prior image, verify voice and A2A continuity, then check live traffic after switching."}}
	if cmd.NArg() != 0 || !storeID.MatchString(o.Thread) || !strings.HasPrefix(o.Thread, "AT_") {
		return o, errors.New("use --thread-id with a populated AT_… test fixture")
	}
	if o.Operation != "deploy" && o.Operation != "rollback" {
		return o, errors.New("--operation must be deploy or rollback")
	}
	var err error
	o.Candidate, err = readMigrationPin(cmd.String("candidate"))
	if err != nil {
		return o, fmt.Errorf("candidate: %w", err)
	}
	o.Prior, err = readMigrationPin(cmd.String("prior"))
	if err != nil {
		return o, fmt.Errorf("prior: %w", err)
	}
	return o, nil
}

func readMigrationPin(dir string) (migrationPin, error) {
	p := migrationPin{Plugins: []string{}}
	pt, err := agentfs.DetectProjectType(os.DirFS(dir))
	if err != nil || !pt.IsPython() {
		return p, errors.New("expected a Python starter directory with uv.lock")
	}
	p.Entrypoint, err = findEntrypoint(dir, "", pt)
	if err != nil {
		return p, err
	}
	entry, err := os.ReadFile(filepath.Join(dir, p.Entrypoint))
	if err != nil {
		return p, err
	}
	p.Source = fmt.Sprintf("%x", sha256.Sum256(entry))
	lock, err := os.ReadFile(filepath.Join(dir, "uv.lock"))
	if err != nil {
		return p, err
	}
	p.Lock = fmt.Sprintf("%x", sha256.Sum256(lock))
	var deps struct {
		Packages []struct{ Name, Version string } `toml:"package"`
	}
	if err := toml.Unmarshal(lock, &deps); err != nil {
		return p, err
	}
	for _, pkg := range deps.Packages {
		switch {
		case pkg.Name == "livekit-agents":
			if p.SDK != "" && p.SDK != pkg.Version {
				return p, errors.New("ambiguous livekit-agents versions in uv.lock")
			}
			p.SDK = pkg.Version
		case strings.HasPrefix(pkg.Name, "livekit-plugins-"):
			p.Plugins = append(p.Plugins, pkg.Name+"=="+pkg.Version)
		}
	}
	slices.Sort(p.Plugins)
	if p.SDK == "" {
		return p, errors.New("missing livekit-agents pin in uv.lock")
	}
	// The reviewed beta's thread/db.rs requires an exact match to the
	// protocol v1 schema. Avoid inferring compatibility from a semver range.
	if p.SDK == "2.0.0b2" && agent.ThreadSchemaVersion == 1 {
		p.Schema = 1
	}
	return p, nil
}

func migrationCheck(ctx context.Context, c *public.Client, project string, o migrationReport, asJSON bool) error {
	o.Project = project
	s, err := c.GetDatabaseSchema(ctx, project, o.Thread)
	if err != nil {
		return cloudOnlyAPIError(err)
	}
	o.SchemaVersion = util.Deref(s.ThreadSchemaVersion)
	o.SchemaState = util.Deref(s.ThreadSchemaState)
	o.Tip = util.Deref(s.Tip)
	switch {
	case o.SchemaState != "readable_shape" || util.Deref(s.Truncated):
		o.Blockers = append(o.Blockers, "A populated fixture with readable thread columns is required.")
	default:
		rows, _, err := c.GetThreadItems(ctx, project, o.Thread, "", oapi.SORTORDERASC, public.PageOptions{Limit: 1})
		if err != nil {
			return cloudOnlyAPIError(err)
		}
		o.ReadEvent = len(rows) == 1 && rows[0].Item != nil
		if !o.ReadEvent {
			o.Blockers = append(o.Blockers, "The fixture has no readable stored event.")
		}
	}
	check := func(label string, p migrationPin) {
		if p.Schema == 0 {
			o.Blockers = append(o.Blockers, label+" SDK has no verified thread schema mapping.")
			return
		}
		if strconv.Itoa(p.Schema) != o.SchemaVersion {
			o.Blockers = append(o.Blockers, label+" SDK schema differs from the fixture.")
		}
	}
	check("Candidate", o.Candidate)
	check("Prior", o.Prior)
	if !slices.Equal(o.Candidate.Plugins, o.Prior.Plugins) {
		o.Blockers = append(o.Blockers, "Plugin pins changed. Verify both releases with the voice fixture.")
	}
	if asJSON {
		if err := util.PrintJSONTo(out.ResultWriter(), o); err != nil {
			return err
		}
	} else {
		target := "candidate"
		if o.Operation == "rollback" {
			target = "prior"
		}
		out.Resultf("Dry run · %s → %s · %s · %s\n", o.Operation, target, project, o.Thread)
		printPin := func(label string, p migrationPin) {
			out.Resultf("%s · %s (%s) · SDK %s · lock %s\n", label, render.StripControls(p.Entrypoint), p.Source[:12], render.StripControls(p.SDK), p.Lock[:12])
			for _, plugin := range p.Plugins {
				out.Resultf("  %s\n", render.StripControls(plugin))
			}
		}
		printPin("Candidate", o.Candidate)
		printPin("Prior", o.Prior)
		out.Resultf("Snapshot %s · schema %s · %s · stored event read %t\n", render.StripControls(o.Tip), render.StripControls(o.SchemaVersion), render.StripControls(o.SchemaState), o.ReadEvent)
		for _, b := range o.Blockers {
			out.Result("Blocked · " + b)
		}
		if len(o.Blockers) == 0 {
			out.Result("Static compatibility checks passed. No code or data changed.")
		}
		for _, step := range o.Remaining {
			out.Result("Pending · " + step)
		}
	}
	if len(o.Blockers) > 0 {
		return fmt.Errorf("%s compatibility check blocked", o.Operation)
	}
	return nil
}
