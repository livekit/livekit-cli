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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"

	"github.com/urfave/cli/v3"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/livekit/livekit-cli/v3/pkg/util"
)

const flagRequest = "request"

var unmarshaller = protojson.UnmarshalOptions{
	AllowPartial: true,
}

type protoType[T any] interface {
	*T
	proto.Message
}

type protoTypeValidator[T any] interface {
	protoType[T]
	Validate() error
}

func ReadRequest[T any, P protoType[T]](cmd *cli.Command) (*T, error) {
	return ReadRequestFileOrLiteral[T, P](cmd.String(flagRequest))
}

func ReadRequestArg[T any, P protoType[T]](cmd *cli.Command) (*T, error) {
	reqFile, err := extractArg(cmd)
	if err != nil {
		return nil, err
	}
	return ReadRequestFileOrLiteral[T, P](reqFile)
}

func ReadRequestArgOrFlag[T any, P protoType[T]](cmd *cli.Command) (*T, error) {
	reqFile, err := extractArg(cmd)
	if err != nil {
		return ReadRequest[T, P](cmd)
	}
	return ReadRequestFileOrLiteral[T, P](reqFile)
}

// readFileOrLiteral resolves the input to raw bytes, accepting a literal
// value, a filesystem path, or "-" to read from stdin.
func readFileOrLiteral(pathOrLiteral string) ([]byte, error) {
	if pathOrLiteral == "-" {
		return io.ReadAll(os.Stdin)
	}
	if _, err := os.Stat(pathOrLiteral); err == nil {
		return os.ReadFile(pathOrLiteral)
	}
	return []byte(pathOrLiteral), nil
}

// ReadJSONFileOrLiteral reads JSON from a literal string, a file path, or
// stdin (when pathOrLiteral is "-"). If a non-nil target pointer is provided,
// the JSON is decoded into it. The raw, validated JSON is always returned.
func ReadJSONFileOrLiteral(pathOrLiteral string, target ...any) (json.RawMessage, error) {
	b, err := readFileOrLiteral(pathOrLiteral)
	if err != nil {
		return nil, err
	}

	if len(target) > 0 && target[0] != nil {
		if err := json.Unmarshal(b, target[0]); err != nil {
			return nil, err
		}
	} else if !json.Valid(b) {
		return nil, errors.New("invalid JSON input")
	}

	return json.RawMessage(b), nil
}

func ReadRequestFileOrLiteral[T any, P protoType[T]](pathOrLiteral string) (P, error) {
	// This allows us to read JSON from either CLI arg or FS
	reqBytes, err := readFileOrLiteral(pathOrLiteral)
	if err != nil {
		return nil, err
	}

	var req P = new(T)
	if err := unmarshaller.Unmarshal(reqBytes, req); err != nil {
		return nil, err
	}
	return req, nil
}

func RequestFlag[T any, P protoType[T]]() *cli.StringFlag {
	return &cli.StringFlag{
		Name:     flagRequest,
		Usage:    RequestDesc[T, P](),
		Required: true,
	}
}

func RequestDesc[T any, _ protoType[T]]() string {
	typ := reflect.TypeFor[T]().Name()
	return typ + " as JSON file (or - for stdin)"
}

func createReq[T any, P protoTypeValidator[T], R any](
	ctx context.Context,
	cmd *cli.Command, req P,
	fill func(p P) error,
	create func(ctx context.Context, p P) (R, error),
) (R, error) {
	if fill != nil {
		if err := fill(req); err != nil {
			var none R
			return none, err
		}
	}
	if cmd.Bool("verbose") {
		util.PrintJSON(req)
	}
	if err := req.Validate(); err != nil {
		var none R
		return none, err
	}
	return create(ctx, req)
}

func createAndPrintLegacy[T any, P protoType[T], R any](
	ctx context.Context,
	cmd *cli.Command,
	create func(ctx context.Context, p P) (R, error),
	print func(r R),
) error {
	req, err := ReadRequest[T, P](cmd)
	if err != nil {
		return err
	}
	if cmd.Bool("verbose") {
		util.PrintJSON(req)
	}
	info, err := create(ctx, req)
	if err != nil {
		return err
	}
	print(info)
	return nil
}

// createAndPrintReqs creates what each request file among the arguments
// asks for, or with no argument what the flags do (see fill), and prints
// each result with print, or as JSON with --json (see printEach).
func createAndPrintReqs[T any, P protoTypeValidator[T], R any](
	ctx context.Context,
	cmd *cli.Command,
	fill func(p P) error,
	create func(ctx context.Context, p P) (R, error),
	print func(r R),
) error {
	args := cmd.Args()
	if !args.Present() {
		if fill == nil {
			return errors.New("at least one JSON request file is required")
		}
		var req P = new(T)
		info, err := createReq(ctx, cmd, req, fill, create)
		if err != nil {
			return err
		}
		printOrJSON(cmd, print)(info)
		return nil
	}
	if args.Len() > 1 {
		stdinCount := 0
		for _, file := range args.Slice() {
			if file == "-" {
				stdinCount++
				if stdinCount > 1 {
					return errors.New("stdin can only be used once")
				}
			}
		}
	}
	return printEach(cmd, args.Slice(), func(file string) (R, error) {
		req, err := ReadRequestFileOrLiteral[T, P](file)
		if err != nil {
			var none R
			return none, fmt.Errorf("could not read request: %w", err)
		}
		return createReq(ctx, cmd, req, fill, create)
	}, print)
}

// printEach runs do for each of args, in order, and prints its results:
// each with print as soon as it is there, or with --json as one JSON
// document. For one argument that is the result, as a command prints it
// that takes a single one; for several it is an array of the results, in
// the order of the arguments.
//
// It stops at the first that fails, and returns its error. With --json and
// several arguments, the array then holds the results of the arguments
// before it, which is what the command did by then; it isn't printed when
// that is nothing.
func printEach[R any](cmd *cli.Command, args []string, do func(arg string) (R, error), print func(R)) error {
	if !cmd.Bool("json") || len(args) == 1 {
		for _, arg := range args {
			res, err := do(arg)
			if err != nil {
				return err
			}
			printOrJSON(cmd, print)(res)
		}
		return nil
	}
	var (
		results []R
		failed  error
	)
	for _, arg := range args {
		res, err := do(arg)
		if err != nil {
			failed = err
			break
		}
		results = append(results, res)
	}
	if len(results) == 0 {
		return failed
	}
	// Each item is the result as it prints alone, so a script reads the same
	// object from an array as from a single result.
	items := make([]json.RawMessage, len(results))
	for i, res := range results {
		var item bytes.Buffer
		if err := util.PrintJSONTo(&item, res); err != nil {
			return errors.Join(failed, err)
		}
		items[i] = item.Bytes()
	}
	if err := util.PrintJSONTo(out.ResultWriter(), items); err != nil {
		return errors.Join(failed, err)
	}
	return failed
}

// forEachIDResult is printEach for a command whose arguments are IDs.
func forEachIDResult[R any](cmd *cli.Command, do func(id string) (R, error), print func(R)) error {
	args := cmd.Args()
	if !args.Present() {
		return errors.New("at least one ID is required")
	}
	return printEach(cmd, args.Slice(), do, print)
}

func forEachID(ctx context.Context, cmd *cli.Command, fnc func(ctx context.Context, id string) error) error {
	args := cmd.Args()
	if !args.Present() {
		return errors.New("at least one ID is required")
	}
	for _, id := range args.Slice() {
		if err := fnc(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func listAndPrint[
	ReqT any, Req protoType[ReqT],
	T any, _ protoType[T],
	Resp interface {
		proto.Message
		GetItems() []*T
	},
](
	ctx context.Context,
	cmd *cli.Command,
	getList func(ctx context.Context, req Req) (Resp, error), req Req,
	header []string, tableRow func(item *T) []string,
) error {
	res, err := getList(ctx, req)
	if err != nil {
		return err
	}

	if cmd.Bool("json") {
		util.PrintJSON(res)
	} else {
		table := util.CreateTable().
			Headers(header...)
		for _, item := range res.GetItems() {
			if item == nil {
				continue
			}
			row := tableRow(item)
			if len(row) == 0 {
				continue
			}
			table.Row(row...)
		}
		out.Result(table)
	}

	return nil
}
