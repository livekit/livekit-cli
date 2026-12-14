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
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/public"
	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
	"github.com/livekit/livekit-cli/v3/pkg/public/render"
	"github.com/livekit/livekit-cli/v3/pkg/util"
)

func init() {
	AgentCommands[0].Commands = append(AgentCommands[0].Commands, agentThreadCommand, agentDatabaseCommand)
}

func storePageFlags(noun string, extra ...cli.Flag) []cli.Flag {
	return append(append([]cli.Flag{jsonFlag}, pageFlags(20, noun)...), extra...)
}

func scopeFlag() cli.Flag {
	return &cli.StringFlag{Name: "scope", Required: true, Usage: "Thread scope, usually the caller's identity"}
}
func threadWriteFlags() []cli.Flag {
	return []cli.Flag{jsonFlag, &cli.DurationFlag{Name: "idle-ttl", Usage: "Expire after this much inactivity, e.g. 24h"}, &cli.StringSliceFlag{Name: "attribute", Usage: "Set KEY=VALUE (repeatable), KEY= removes an attribute on update"}}
}

var agentThreadCommand = &cli.Command{
	Name: "thread", Aliases: []string{"threads"}, Usage: "Manage persistent conversations across text and voice", Metadata: userAuthOnly,
	Description: "Use the same scope as your agent. Listing requires a scope. A thread ID (AT_…) identifies one conversation and its backing database. Updates reset the inactivity timer.",
	Commands: []*cli.Command{
		{Name: "list", Usage: "List conversations in a single scope", Flags: storePageFlags("threads", scopeFlag()), Action: projectRead(storeOptions, storeThread)},
		{Name: "get", Usage: "Inspect thread metadata and lifetime", ArgsUsage: "THREAD_ID", Flags: []cli.Flag{jsonFlag}, Action: projectRead(storeOptions, storeThread)},
		{Name: "items", Usage: "Read the conversation timeline", ArgsUsage: "THREAD_ID", Flags: storePageFlags("items", &cli.StringFlag{Name: "agent", Usage: "Only read this agent's partition"}, &cli.BoolFlag{Name: "newest-first", Usage: "Page backwards from the latest item"}), Action: projectRead(storeOptions, storeThread)},
		{Name: "diagnostics", Usage: "Check delegation, tool outcomes and handoffs on one page of events", ArgsUsage: "THREAD_ID", Flags: storePageFlags("events", &cli.StringFlag{Name: "agent", Usage: "Only read this agent's partition"}), Action: projectRead(storeOptions, storeThread)},
		{Name: "tasks", Usage: "Read stored background tasks", ArgsUsage: "THREAD_ID", Flags: storePageFlags("tasks", &cli.StringFlag{Name: "status", Usage: "Filter by task status, e.g. working or completed"}), Action: projectRead(storeOptions, storeThread)},
		{Name: "create", DisableSliceFlagSeparator: true, Usage: "Create an empty conversation", Flags: append(threadWriteFlags(), scopeFlag()), Action: projectRead(storeOptions, storeThread)},
		{Name: "update", DisableSliceFlagSeparator: true, Usage: "Merge attributes or change the idle TTL", ArgsUsage: "THREAD_ID", Flags: threadWriteFlags(), Action: projectRead(storeOptions, storeThread)},
		{Name: "delete", Usage: "Permanently delete a conversation and its database", ArgsUsage: "THREAD_ID", Flags: []cli.Flag{jsonFlag}, Action: projectRead(storeOptions, storeThread)},
	},
}

var agentDatabaseCommand = &cli.Command{
	Name: "database", Aliases: []string{"db", "databases"}, Usage: "Manage AgentDB storage in a project", Metadata: userAuthOnly,
	Description: "Both thread databases (AT_…) and standalone databases (DB_…) appear in this inventory. Only standalone databases can be deleted here.",
	Commands: []*cli.Command{
		{Name: "list", Usage: "List thread and standalone databases", Flags: storePageFlags("databases"), Action: projectRead(storeOptions, storeDatabase)},
		{Name: "get", Usage: "Inspect storage and lifetime", ArgsUsage: "DATABASE_ID", Flags: []cli.Flag{jsonFlag}, Action: projectRead(storeOptions, storeDatabase)},
		{Name: "create", Usage: "Create standalone storage", Flags: []cli.Flag{jsonFlag, &cli.DurationFlag{Name: "ttl", Usage: "Expire after this duration, e.g. 24h"}}, Action: projectRead(storeOptions, storeDatabase)},
		{
			Name: "schema", Usage: "Inspect the tables and columns in a snapshot", ArgsUsage: "DATABASE_ID", Flags: []cli.Flag{jsonFlag}, Action: projectRead(storeOptions, storeDatabase),
		},
		{
			Name: "query", Usage: "Run a bounded read-only SELECT on a snapshot", ArgsUsage: "DATABASE_ID",
			Flags: []cli.Flag{jsonFlag, &cli.StringFlag{Name: "sql", Usage: "A single SELECT statement", Required: true}, &cli.IntFlag{Name: "limit", Value: 25, Usage: "Maximum rows, 1 to 100"}}, Action: projectRead(storeOptions, storeDatabase),
		},
		{
			Name: "export", Usage: "Save a private SQLite snapshot to a new file", ArgsUsage: "DATABASE_ID",
			Flags: []cli.Flag{jsonFlag, &cli.StringFlag{Name: "output", Aliases: []string{"o"}, Usage: "New SQLite file", Required: true}}, Action: projectRead(storeOptions, storeDatabase),
		},
		{Name: "delete", Usage: "Permanently delete standalone storage", ArgsUsage: "DATABASE_ID", Flags: []cli.Flag{jsonFlag}, Action: projectRead(storeOptions, storeDatabase)},
	},
}

type storeRequest struct {
	action, id, scope, agent string
	sql, output              string
	limit                    int32
	yes                      bool
	page                     public.PageOptions
	ttl                      *string
	attributes               *map[string]string
	order                    oapi.LivekitPublicapiCommonV1SortOrder
	status                   *oapi.LivekitAgentAgentTaskStatus
}

var storeID = regexp.MustCompile("^(AT|DB)_[A-Za-z0-9_-]+$")

func storeOptions(cmd *cli.Command) (storeRequest, error) {
	o := storeRequest{action: cmd.Name, id: cmd.Args().First(), yes: cmd.Bool("yes")}
	if cmd.ArgsUsage != "" {
		if cmd.NArg() != 1 || !storeID.MatchString(o.id) {
			return o, fmt.Errorf("expected one %s", cmd.ArgsUsage)
		}
		if cmd.ArgsUsage == "THREAD_ID" && !strings.HasPrefix(o.id, "AT_") {
			return o, errors.New("thread ID must start with AT_")
		}
		if cmd.Name == "delete" && cmd.ArgsUsage == "DATABASE_ID" && strings.HasPrefix(o.id, "AT_") {
			return o, errors.New("deleting thread storage deletes its conversation too. Use lk agent thread delete THREAD_ID")
		}
	} else if cmd.NArg() != 0 {
		return o, fmt.Errorf("unexpected argument %q", o.id)
	}
	if cmd.Name == "query" {
		o.sql = strings.TrimSpace(cmd.String("sql"))
		if len(o.sql) == 0 || len(o.sql) > 4096 {
			return o, errors.New("--sql must contain 1 to 4096 bytes")
		}
		limit := cmd.Int("limit")
		if limit < 1 || limit > 100 {
			return o, errors.New("--limit must be between 1 and 100")
		}
		o.limit = int32(limit)
	}
	if cmd.Name == "export" {
		o.output = cmd.String("output")
		if o.output == "" || o.output == "-" {
			return o, errors.New("--output must be a new SQLite file path")
		}
	}
	if cmd.Name == "delete" {
		if err := requireYesIfCantAsk(cmd, "deletion is permanent"); err != nil {
			return o, err
		}
	}
	if cmd.Name == "list" || cmd.Name == "items" || cmd.Name == "tasks" || cmd.Name == "diagnostics" {
		var err error
		o.page, err = pageOptions(cmd)
		if err != nil {
			return o, err
		}
	}
	if cmd.IsSet("scope") {
		o.scope = cmd.String("scope")
		if strings.TrimSpace(o.scope) == "" || len(o.scope) > 256 {
			return o, errors.New("--scope must contain 1 to 256 bytes")
		}
	}
	if cmd.Name == "items" || cmd.Name == "diagnostics" {
		o.agent = cmd.String("agent")
		o.order = oapi.SORTORDERASC
		if cmd.Bool("newest-first") {
			o.order = oapi.SORTORDERDESC
		}
	}
	if cmd.IsSet("status") {
		status := oapi.LivekitAgentAgentTaskStatus(strings.ToUpper(strings.ReplaceAll(cmd.String("status"), "-", "_")))
		switch status {
		case oapi.SUBMITTED, oapi.WORKING, oapi.INPUTREQUIRED, oapi.COMPLETED, oapi.FAILED, oapi.CANCELED, oapi.REJECTED:
			o.status = &status
		default:
			return o, errors.New("expected submitted, working, input-required, completed, failed, canceled or rejected")
		}
	}
	for _, flag := range []string{"ttl", "idle-ttl"} {
		if !cmd.IsSet(flag) {
			continue
		}
		d := cmd.Duration(flag)
		if d <= 0 || d%time.Second != 0 {
			return o, fmt.Errorf("--%s must be a positive number of whole seconds", flag)
		}
		ttl := fmt.Sprintf("%ds", d/time.Second)
		o.ttl = &ttl
	}
	if cmd.IsSet("attribute") {
		attrs := map[string]string{}
		for _, kv := range cmd.StringSlice("attribute") {
			key, value, ok := strings.Cut(kv, "=")
			if !ok || strings.TrimSpace(key) == "" {
				return o, errors.New("use --attribute KEY=VALUE")
			}
			attrs[key] = value
		}
		o.attributes = &attrs
	}
	if cmd.Name == "update" && o.attributes == nil && o.ttl == nil {
		return o, errors.New("provide --attribute or --idle-ttl")
	}
	return o, nil
}

func storePage[T any](p public.PageOptions, asJSON bool, empty string, headers []string, row func(T) []string, fetch func(public.PageOptions) ([]T, string, error)) error {
	records, next, err := readPages(p, fetch)
	if err != nil {
		return cloudOnlyAPIError(err)
	}
	return util.RenderPage(out, asJSON, records, next, empty, headers, row)
}

func storeDelete(ctx context.Context, project string, o storeRequest, asJSON bool, what string, remove func(context.Context, string, string) error) error {
	title := fmt.Sprintf("Delete %s %s in project %s?", what, o.id, project)
	if err := confirmAction(ctx, o.yes, title, "The stored data will be permanently lost.", "deletion cancelled"); err != nil {
		return err
	}
	if err := remove(ctx, project, o.id); err != nil {
		return cloudOnlyAPIError(err)
	}
	return util.RenderAction(out, asJSON, "id", o.id, "deleted", "Deleted "+o.id)
}

func storeThread(ctx context.Context, c *public.Client, project string, o storeRequest, asJSON bool) error {
	var thread *oapi.LivekitAgentAgentThreadThread
	var err error
	switch o.action {
	case "list":
		return storePage(o.page, asJSON, "No threads in this scope.", render.ThreadHeaders, render.ThreadRow, func(p public.PageOptions) ([]oapi.LivekitAgentAgentThreadThread, string, error) {
			return c.ListThreads(ctx, project, o.scope, p)
		})
	case "items":
		return storePage(o.page, asJSON, "No conversation items.", []string{"Seq", "Agent", "Kind", "Content"}, render.ThreadItemRow, func(p public.PageOptions) ([]oapi.LivekitAgentAgentThreadItem, string, error) {
			return c.GetThreadItems(ctx, project, o.id, o.agent, o.order, p)
		})
	case "diagnostics":
		page, cursor, err := c.GetThreadDiagnostics(ctx, project, o.id, o.agent, o.page)
		if err != nil {
			return cloudOnlyAPIError(err)
		}
		return render.ThreadDiagnostics(out, asJSON, page, cursor)
	case "tasks":
		return storePage(o.page, asJSON, "No named background tasks.", []string{"Task ID", "Name", "Status", "Updated"}, render.ThreadTaskRow, func(p public.PageOptions) ([]oapi.LivekitAgentAgentTaskTask, string, error) {
			return c.GetThreadTasks(ctx, project, o.id, o.status, p)
		})
	case "get":
		thread, err = c.GetThread(ctx, project, o.id)
	case "create":
		thread, err = c.CreateThread(ctx, project, oapi.ThreadServiceCreateThreadJSONRequestBody{Scope: &o.scope, IdleTtl: o.ttl, Attributes: o.attributes})
	case "update":
		thread, err = c.UpdateThread(ctx, project, o.id, oapi.ThreadServiceUpdateThreadJSONRequestBody{IdleTtl: o.ttl, Attributes: o.attributes})
	case "delete":
		return storeDelete(ctx, project, o, asJSON, "thread and backing database", c.DeleteThread)
	default:
		return fmt.Errorf("unsupported thread action %q", o.action)
	}
	if err != nil {
		return cloudOnlyAPIError(err)
	}
	return util.RenderOne(out, asJSON, *thread, render.ThreadHeaders, render.ThreadRow)
}

func storeDatabase(ctx context.Context, c *public.Client, project string, o storeRequest, asJSON bool) error {
	switch o.action {
	case "list":
		return storePage(o.page, asJSON, "No databases.", render.DatabaseHeaders, render.DatabaseRow, func(p public.PageOptions) ([]oapi.LivekitAgentDBAgentDatabase, string, error) {
			return c.ListDatabases(ctx, project, p)
		})
	case "get":
		db, err := c.GetDatabase(ctx, project, o.id)
		if err != nil {
			return cloudOnlyAPIError(err)
		}
		return util.RenderOne(out, asJSON, *db, render.DatabaseHeaders, render.DatabaseRow)
	case "create":
		db, err := c.CreateDatabase(ctx, project, oapi.DatabaseServiceCreateDatabaseJSONRequestBody{Ttl: o.ttl})
		if err != nil {
			return cloudOnlyAPIError(err)
		}
		return util.RenderOne(out, asJSON, *db, []string{"Database ID", "Expires"}, render.CreatedDatabaseRow)
	case "schema":
		r, err := c.GetDatabaseSchema(ctx, project, o.id)
		if err != nil {
			return cloudOnlyAPIError(err)
		}
		return render.AgentDatabaseSchema(out, asJSON, r)
	case "query":
		r, err := c.QueryDatabase(ctx, project, o.id, o.sql, o.limit)
		if err != nil {
			return cloudOnlyAPIError(err)
		}
		return render.AgentDatabaseQuery(out, asJSON, r)
	case "export":
		if err := confirmAction(ctx, o.yes, fmt.Sprintf("Export %s in project %s?", o.id, project), "The snapshot can contain private conversation data.", "export cancelled"); err != nil {
			return err
		}
		return saveSnapshot(ctx, c, project, o, asJSON)
	case "delete":
		return storeDelete(ctx, project, o, asJSON, "standalone database", c.DeleteDatabase)
	default:
		return fmt.Errorf("unsupported database action %q", o.action)
	}
}

// Download through the authenticated API so signed URLs never enter output.
func saveSnapshot(ctx context.Context, c *public.Client, project string, o storeRequest, asJSON bool) error {
	f, err := os.OpenFile(o.output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	saved := false
	defer func() {
		if !saved {
			f.Close()
			os.Remove(o.output)
		}
	}()
	snap, err := c.DownloadDatabase(ctx, project, o.id)
	if err != nil {
		return cloudOnlyAPIError(err)
	}
	data := util.Deref(snap.Data)
	if len(data) == 0 {
		return errors.New("empty database snapshot")
	}
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	saved = true
	if asJSON {
		return util.PrintJSONTo(out.ResultWriter(), map[string]any{"databaseId": o.id, "file": o.output, "tip": util.Deref(snap.Tip), "bytes": len(data)})
	}
	out.Statusf("Saved snapshot of %s at tip %s to %s (%d bytes)", o.id, cleanText(snap.Tip), render.StripControls(o.output), len(data))
	return nil
}
