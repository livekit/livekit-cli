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
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/livekit/protocol/livekit"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func writeScenariosFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scenarios.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

func TestInsertScenarioIDsPreservesFileAndAddsMissing(t *testing.T) {
	in := `# suite for the drive-thru agent
name: drive-thru
scenarios:
  - label: order a burger # happy path
    instructions: order a burger
    agent_expectations: confirms the order
  - id: keep-me
    label: already has id
    instructions: say hi
`
	out, added, err := insertScenarioIDs([]byte(in))
	require.NoError(t, err)
	require.Equal(t, 2, added) // group id + first scenario

	var doc yaml.Node
	require.NoError(t, yaml.Unmarshal(out, &doc))
	root := doc.Content[0]
	require.Equal(t, "id", root.Content[0].Value, "group id is inserted as the first key")
	require.True(t, strings.HasPrefix(root.Content[1].Value, "SCNG_"))
	require.Equal(t, "name", root.Content[2].Value)

	scenarios := root.Content[5]
	require.Equal(t, "id", scenarios.Content[0].Content[0].Value, "scenario id is inserted as the first key")
	require.True(t, strings.HasPrefix(scenarios.Content[0].Content[1].Value, "SCN_"))
	require.Equal(t, "keep-me", scenarios.Content[1].Content[1].Value, "existing ids are untouched")

	s := string(out)
	require.Contains(t, s, "# suite for the drive-thru agent")
	require.Contains(t, s, "  - id: ", "two-space indentation is kept")
	require.Contains(t, s, "label: order a burger # happy path")

	// a fully identified file is left alone
	out2, added2, err := insertScenarioIDs(out)
	require.NoError(t, err)
	require.Equal(t, 0, added2)
	require.Nil(t, out2)
}

func TestInsertScenarioIDsLeavesEverythingElseInPlace(t *testing.T) {
	in := `# Scenarios for the drive-thru agent.
name: drive-thru  # suite name
scenarios:
  # The happy path.
  - label: order a burger # inline
    instructions: >
      order a burger
      and fries


  - # comment on the dash line
    label: "refund"
    instructions: ask for a refund
  - {label: flow, instructions: y}
  - id:
    label: empty
  - label: quoted
    id: ""  # keep this comment
  - label: tilde
    id: ~
`
	want := `# Scenarios for the drive-thru agent.
id: SCNG_x
name: drive-thru  # suite name
scenarios:
  # The happy path.
  - id: SCN_x
    label: order a burger # inline
    instructions: >
      order a burger
      and fries


  - # comment on the dash line
    id: SCN_x
    label: "refund"
    instructions: ask for a refund
  - {id: SCN_x, label: flow, instructions: y}
  - id: SCN_x
    label: empty
  - label: quoted
    id: SCN_x  # keep this comment
  - label: tilde
    id: SCN_x
`
	out, added, err := insertScenarioIDs([]byte(in))
	require.NoError(t, err)
	require.Equal(t, 7, added)
	ids := regexp.MustCompile(`(SCNG?)_[0-9A-Za-z]+`)
	require.Equal(t, want, ids.ReplaceAllString(string(out), "${1}_x"))

	crlf := strings.ReplaceAll(in, "\n", "\r\n")
	out, _, err = insertScenarioIDs([]byte(crlf))
	require.NoError(t, err)
	require.Equal(t, strings.ReplaceAll(want, "\n", "\r\n"), ids.ReplaceAllString(string(out), "${1}_x"))
}

func TestLoadScenarioGroupRequiresUniqueIDs(t *testing.T) {
	_, err := loadScenarioGroup(writeScenariosFile(t, `
id: g1
name: n
scenarios:
  - label: first
    instructions: a
  - id: s2
    label: second
    instructions: b
`))
	require.ErrorContains(t, err, `"first"`)
	require.ErrorContains(t, err, "id")

	_, err = loadScenarioGroup(writeScenariosFile(t, `
id: g1
name: n
scenarios:
  - id: dup
    label: first
    instructions: a
  - id: dup
    label: second
    instructions: b
`))
	require.ErrorContains(t, err, `duplicate scenario id "dup"`)

	_, err = loadScenarioGroup(writeScenariosFile(t, `
name: n
scenarios:
  - id: s1
    label: first
    instructions: a
`))
	require.ErrorContains(t, err, "scenarios file has no id")

	group, err := loadScenarioGroup(writeScenariosFile(t, `
id: g1
name: n
scenarios:
  - id: s1
    label: first
    instructions: a
`))
	require.NoError(t, err)
	require.Equal(t, "g1", group.GetId())
	require.Equal(t, "s1", group.GetScenarios()[0].GetId())
}

func TestScenarioGroupToYAMLFillsIDs(t *testing.T) {
	group := &livekit.ScenarioGroup{
		Name: "generated",
		Scenarios: []*livekit.Scenario{
			{Label: "a", Instructions: "x"},
			{Id: "fixed", Label: "b", Instructions: "y"},
		},
	}
	out, err := scenarioGroupToYAML(group)
	require.NoError(t, err)

	path := writeScenariosFile(t, string(out))
	loaded, err := loadScenarioGroup(path)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(loaded.GetId(), "SCNG_"))
	require.True(t, strings.HasPrefix(loaded.GetScenarios()[0].GetId(), "SCN_"))
	require.Equal(t, "fixed", loaded.GetScenarios()[1].GetId())
}

func TestScenarioPersonaModelsRoundTrip(t *testing.T) {
	const input = `
id: g1
persona_model: usim-v1
scenarios:
  - id: s1
    label: English
    instructions: Order a coffee
    agent_expectations: Take the order
  - id: s2
    label: French
    instructions: Order a coffee in French
    agent_expectations: Take the order in French
    persona_model: general
`
	group, err := loadScenarioGroup(writeScenariosFile(t, input))
	require.NoError(t, err)
	require.Equal(t, "usim-v1", group.GetPersonaModel())
	require.Len(t, group.Scenarios, 2)
	require.Empty(t, group.Scenarios[0].GetPersonaModel())
	require.Equal(t, "general", group.Scenarios[1].GetPersonaModel())

	out, err := scenarioGroupToYAML(group)
	require.NoError(t, err)
	require.YAMLEq(t, input, string(out))
}

func TestScenarioGroupToYAMLOmitsEmptyFields(t *testing.T) {
	out, err := scenarioGroupToYAML(&livekit.ScenarioGroup{
		Scenarios: []*livekit.Scenario{{Label: "a", Instructions: "x"}},
	})
	require.NoError(t, err)
	require.NotContains(t, string(out), "name:")
	require.NotContains(t, string(out), "tags:")
	require.NotContains(t, string(out), "userdata:")
	require.NotContains(t, string(out), "persona_model:")
}
