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

package util

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func PrintJSON(obj any) {
	_ = PrintJSONTo(os.Stdout, obj)
}

// PrintJSONTo writes obj to w as indented JSON. A list with nothing in it
// prints as [], never as null or as a missing key, so a caller reads the
// same shape from an empty result as from a full one: a nil slice is [], and
// a message keeps each of its own lists that is empty, as "rooms": [].
func PrintJSONTo(w io.Writer, obj any) error {
	const indent = "  "
	var txt []byte
	var err error
	if m, ok := obj.(proto.Message); ok {
		txt, err = protojson.MarshalOptions{Indent: indent}.Marshal(m)
		if err == nil {
			txt = withEmptyLists(txt, m, indent)
		}
	} else if v := reflect.ValueOf(obj); v.Kind() == reflect.Slice && v.IsNil() {
		txt = []byte("[]")
	} else {
		txt, err = json.MarshalIndent(obj, "", indent)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(txt))
	return err
}

// withEmptyLists is txt, the JSON object of m, with a key for each list
// field of m that is empty, which protojson leaves out. The keys follow the
// fields that are set. It adds nothing below the top level: an item of a
// list keeps the fields that the server set.
func withEmptyLists(txt []byte, m proto.Message, indent string) []byte {
	msg := m.ProtoReflect()
	if !msg.IsValid() {
		return txt
	}
	var empty []string
	fields := msg.Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		if fd := fields.Get(i); fd.IsList() && msg.Get(fd).List().Len() == 0 {
			empty = append(empty, fmt.Sprintf("%s%q: []", indent, fd.JSONName()))
		}
	}
	body, ok := bytes.CutSuffix(bytes.TrimSpace(txt), []byte("}"))
	if len(empty) == 0 || !ok {
		return txt
	}
	body = bytes.TrimRight(body, " \n")
	if !bytes.Equal(body, []byte("{")) {
		body = append(body, ',')
	}
	return append(body, "\n"+strings.Join(empty, ",\n")+"\n}"...)
}
