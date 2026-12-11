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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/livekit/livekit-cli/v3/pkg/public"
)

func TestSIPCallPcapCommand(t *testing.T) {
	sipCmd := findCommandByName(SIPCommands, "sip")
	require.NotNil(t, sipCmd)
	callCmd := findCommandByName(sipCmd.Commands, "call")
	require.NotNil(t, callCmd)
	assert.Equal(t, true, callCmd.Metadata[userAuthOnlyKey])
	pcapCmd := findCommandByName(callCmd.Commands, "pcap")
	require.NotNil(t, pcapCmd, "'sip call pcap' command must exist")
	require.NotNil(t, pcapCmd.Action)
	for _, name := range []string{"output", "json"} {
		assert.NotNil(t, findFlagByName(pcapCmd.Flags, name), "--%s", name)
	}
}

// TestSIPCallPcapRequiresUserAuth checks the PCAP download, which has no
// API-key endpoint, refuses to run with an API key before reading its
// arguments or any config.
func TestSIPCallPcapRequiresUserAuth(t *testing.T) {
	for _, args := range [][]string{
		{"lk", "--legacy-auth", "sip", "call", "pcap", "SCL_1"},
		{"lk", "--legacy-auth", "sip", "call", "pcap"},
	} {
		app := &cli.Command{
			Name:     "lk",
			Flags:    []cli.Flag{&cli.BoolFlag{Name: "user-auth"}, &cli.BoolFlag{Name: "legacy-auth"}},
			Commands: SIPCommands,
		}
		err := app.Run(context.Background(), args)
		require.ErrorContains(t, err, "this command isn't available with an API key; re-run without --legacy-auth")
	}
}

// sipCallPcapCmdOptions runs sipCallPcapOptionsFrom with the given arguments
// on a command with the pcap command's flags.
func sipCallPcapCmdOptions(t *testing.T, args ...string) (sipCallPcapOptions, error) {
	t.Helper()
	var opts sipCallPcapOptions
	var optsErr error
	cmd := &cli.Command{
		Name: "pcap",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "json"},
			&cli.StringFlag{Name: "output", Aliases: []string{"o"}},
		},
		Action: func(_ context.Context, cmd *cli.Command) error {
			opts, optsErr = sipCallPcapOptionsFrom(cmd)
			return nil
		},
	}
	require.NoError(t, cmd.Run(context.Background(), append([]string{"pcap", "SCL_1"}, args...)))
	return opts, optsErr
}

func TestSIPCallPcapOptions(t *testing.T) {
	opts, err := sipCallPcapCmdOptions(t)
	require.NoError(t, err)
	assert.Equal(t, sipCallPcapOptions{}, opts)

	opts, err = sipCallPcapCmdOptions(t, "-o", "call.pcap")
	require.NoError(t, err)
	assert.Equal(t, sipCallPcapOptions{Output: "call.pcap"}, opts)

	_, err = sipCallPcapCmdOptions(t, "call.pcap")
	require.EqualError(t, err, `unexpected argument "call.pcap"; download to a file with -o FILE`)

	_, err = sipCallPcapCmdOptions(t, "--json", "-o", "call.pcap")
	require.EqualError(t, err, "--output can't be used with --json, which prints the URL response and downloads nothing")
}

// pcapServers starts a stand-in Public API, which answers the PCAP URL of
// SIP call SCL_1 in project p1, and the object store its URL points at,
// which serves pcap. The URL holds its secret in its path, as the API's does.
// storeAuth collects the Authorization header of each request the store got.
func pcapServers(t *testing.T, pcap []byte) (api *public.Client, storeAuth *[]string) {
	t.Helper()
	var auth []string
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		if r.URL.Path != "/p/tok/o/p1/SCL_1.pcap" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.tcpdump.pcap")
		_, _ = w.Write(pcap)
	}))
	t.Cleanup(store.Close)

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/projects/p1/sip/calls/SCL_1/pcap-url" || r.Header.Get("Authorization") != "Bearer sekret" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":5,"message":"PCAP not found"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"url":%q,"expiresAt":"2026-12-11T12:15:00Z"}`, store.URL+"/p/tok/o/p1/SCL_1.pcap")
	}))
	t.Cleanup(apiSrv.Close)

	client, err := public.New(apiSrv.URL, "sekret")
	require.NoError(t, err)
	return client, &auth
}

// TestFetchSIPCallPcap downloads the PCAP from the URL the stand-in API hands
// out, to the default name or -o.
func TestFetchSIPCallPcap(t *testing.T) {
	pcap := []byte("\xd4\xc3\xb2\xa1packets")

	tests := []struct {
		name     string
		output   string
		wantFile string
	}{
		{name: "into -o ., under the default name", output: ".", wantFile: "SCL_1.pcap"},
		{name: "to -o", output: filepath.Join("out", "call.pcap"), wantFile: filepath.Join("out", "call.pcap")},
		{name: "into a directory -o names, under the default name", output: "out", wantFile: filepath.Join("out", "SCL_1.pcap")},
		{name: "into -o ending in a separator, as a directory", output: "out/", wantFile: filepath.Join("out", "SCL_1.pcap")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			require.NoError(t, os.Mkdir("out", 0o755))
			client, storeAuth := pcapServers(t, pcap)
			stdout, stderr := captureOut(t)

			require.NoError(t, fetchSIPCallPcap(context.Background(), client, "p1", "SCL_1", sipCallPcapOptions{Output: tt.output}, false))

			got, err := os.ReadFile(tt.wantFile)
			require.NoError(t, err)
			assert.Equal(t, pcap, got)
			assert.Regexp(t, `^http://127\.0\.0\.1:\d+/p/tok/o/p1/SCL_1\.pcap\n$`, stdout.String(), "stdout is the URL")
			assert.Contains(t, stderr.String(), "Saved the PCAP of SIP call SCL_1 to "+tt.wantFile, "stderr names the path saved to")
			assert.Equal(t, []string{""}, *storeAuth, "the object store gets the URL and nothing else")

			leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(tt.wantFile), ".*"))
			require.NoError(t, err)
			assert.Empty(t, leftovers, "no partial file is left behind")
		})
	}
}

// TestFetchSIPCallPcapURL checks that without -o the command prints the URL,
// or with --json the API's response, and downloads nothing.
func TestFetchSIPCallPcapURL(t *testing.T) {
	t.Chdir(t.TempDir())
	client, storeAuth := pcapServers(t, []byte("pcap"))

	stdout, stderr := captureOut(t)
	require.NoError(t, fetchSIPCallPcap(context.Background(), client, "p1", "SCL_1", sipCallPcapOptions{}, false))
	assert.Regexp(t, `^http://127\.0\.0\.1:\d+/p/tok/o/p1/SCL_1\.pcap\n$`, stdout.String())
	assert.Contains(t, stderr.String(), "The URL expires")

	stdout, stderr = captureOut(t)
	require.NoError(t, fetchSIPCallPcap(context.Background(), client, "p1", "SCL_1", sipCallPcapOptions{}, true))
	var resp map[string]any
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &resp))
	assert.Contains(t, resp["url"], "/p/tok/o/p1/SCL_1.pcap")
	assert.Equal(t, "2026-12-11T12:15:00Z", resp["expiresAt"])
	assert.Len(t, resp, 2)
	assert.Empty(t, stderr.String())

	assert.Empty(t, *storeAuth, "nothing is downloaded")
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	assert.Empty(t, entries)
}

// TestFetchSIPCallPcapNotFound checks a call with no PCAP says what that can
// mean, names the project, and leaves no file behind.
func TestFetchSIPCallPcapNotFound(t *testing.T) {
	t.Chdir(t.TempDir())
	client, _ := pcapServers(t, []byte("pcap"))
	stdout, _ := captureOut(t)

	err := fetchSIPCallPcap(context.Background(), client, "p1", "SCL_other", sipCallPcapOptions{Output: "."}, false)
	require.ErrorContains(t, err, "SIP call SCL_other has no PCAP")
	require.ErrorContains(t, err, "a few minutes after the call ends")
	require.ErrorContains(t, err, "or there is no such call in project p1")
	assert.Empty(t, stdout.String())
	entries, rerr := os.ReadDir(".")
	require.NoError(t, rerr)
	assert.Empty(t, entries)
}

// TestFetchSIPCallPcapNotAdmin checks a permission denial says what the read
// requires, and doesn't suggest an API key, which can't make this read.
func TestFetchSIPCallPcapNotAdmin(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":7,"message":"this needs ADMIN on the project"}`))
	}))
	t.Cleanup(api.Close)
	client, err := public.New(api.URL, "sekret")
	require.NoError(t, err)
	captureOut(t)

	err = fetchSIPCallPcap(context.Background(), client, "p1", "SCL_1", sipCallPcapOptions{}, false)
	require.ErrorContains(t, err, "this needs ADMIN on the project")
	require.ErrorContains(t, err, "reading a SIP call's PCAP requires being a project admin")
	assert.NotContains(t, err.Error(), "API key")
}

// TestFetchSIPCallPcapOtherNotFound checks a 404 that isn't the API's "PCAP
// not found", as a server without the RPC answers, isn't explained as a call
// with no PCAP.
func TestFetchSIPCallPcapOtherNotFound(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":5,"message":"not found"}`))
	}))
	t.Cleanup(api.Close)
	client, err := public.New(api.URL, "sekret")
	require.NoError(t, err)
	captureOut(t)

	err = fetchSIPCallPcap(context.Background(), client, "p1", "SCL_1", sipCallPcapOptions{}, false)
	require.ErrorContains(t, err, "not found")
	assert.NotContains(t, err.Error(), "has no PCAP")
}

// TestFetchSIPCallPcapDownloadFails checks a refused download leaves an
// existing file intact and no partial or claimed file behind, says the URL
// may have expired, and doesn't hold the URL's path, where the secret is,
// even when the store's answer repeats it.
func TestFetchSIPCallPcapDownloadFails(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile("SCL_1.pcap", []byte("earlier"), 0o600))
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":"NotAuthorizedOrNotFound","path":"` + r.URL.Path + `"}`))
	}))
	t.Cleanup(store.Close)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"url":%q}`, store.URL+"/p/sekret-token/o/SCL_1.pcap")
	}))
	t.Cleanup(api.Close)
	client, err := public.New(api.URL, "sekret")
	require.NoError(t, err)
	captureOut(t)

	for _, output := range []string{"SCL_1.pcap", "."} {
		err = fetchSIPCallPcap(context.Background(), client, "p1", "SCL_1", sipCallPcapOptions{Output: output}, false)
		require.ErrorContains(t, err, "download PCAP: unexpected response (HTTP 404): Not Found; the URL may have expired, so run the command again")
		assert.NotContains(t, err.Error(), "sekret-token")

		got, rerr := os.ReadFile("SCL_1.pcap")
		require.NoError(t, rerr)
		assert.Equal(t, "earlier", string(got))
		entries, rerr := os.ReadDir(".")
		require.NoError(t, rerr)
		assert.Len(t, entries, 1)
	}
}

// TestFetchSIPCallPcapExistingFile checks a download never replaces a file at
// the default name, and replaces a file -o names.
func TestFetchSIPCallPcapExistingFile(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile("SCL_1.pcap", []byte("earlier"), 0o600))
	client, _ := pcapServers(t, []byte("pcap"))

	for _, want := range []string{"SCL_1-1.pcap", "SCL_1-2.pcap"} {
		_, stderr := captureOut(t)
		require.NoError(t, fetchSIPCallPcap(context.Background(), client, "p1", "SCL_1", sipCallPcapOptions{Output: "."}, false))
		assert.Contains(t, stderr.String(), "to "+want+" (")
		got, err := os.ReadFile(want)
		require.NoError(t, err)
		assert.Equal(t, "pcap", string(got))
	}
	got, err := os.ReadFile("SCL_1.pcap")
	require.NoError(t, err)
	assert.Equal(t, "earlier", string(got))

	captureOut(t)
	require.NoError(t, fetchSIPCallPcap(context.Background(), client, "p1", "SCL_1", sipCallPcapOptions{Output: "SCL_1.pcap"}, false))
	got, err = os.ReadFile("SCL_1.pcap")
	require.NoError(t, err)
	assert.Equal(t, "pcap", string(got))
}

func TestDefaultSIPCallPcapFile(t *testing.T) {
	assert.Equal(t, "SCL_1.pcap", defaultSIPCallPcapFile("SCL_1"))
	assert.Equal(t, ".._.._etc_passwd.pcap", defaultSIPCallPcapFile("../../etc/passwd"))
	assert.Equal(t, `a_b.pcap`, defaultSIPCallPcapFile(`a\b`))
}
