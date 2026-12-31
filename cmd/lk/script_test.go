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

// The scripts in testdata/script run lk the way a user types it. Each is a
// txtar archive: a testscript script (see
// https://pkg.go.dev/github.com/rogpeppe/go-internal/testscript) followed by
// the files the run starts with. $HOME is $WORK/home, so a case's CLI config
// is its home/.livekit/cli-config.yaml file.
//
// `exec lk` runs this test binary as lk, through main, in a process of its
// own: lk's flags are package-level and cli/v3 keeps their parse state, so
// two runs can't share a process.
//
// Every script gets a fake LiveKit Cloud: one HTTP server, set as lk's proxy,
// that answers for any http://NAME.test host. Cases point lk at it by name,
// e.g. api_url: http://publicapi.test on a signed-in user, or url:
// ws://one.test on a configured project, so no expected output holds a port.
// Anything else lk sends through the proxy, such as the real Public API over
// https, is refused and logged. Go never proxies localhost or loopback
// addresses, so a request to one of those bypasses the fake and isn't logged.
// Two script commands drive it:
//
//	respond METHOD URL STATUS [BODY]
//		Answer METHOD URL with STATUS and BODY. A URL without a query
//		answers any query; one with a query answers only that query, and
//		wins over one without. A request with no answer gets 501. A Public
//		API body (a /v0 path) must be what the spec says that route sends:
//		see checkPublicAPIBody. A Twirp method's 200 body (a /twirp path) is
//		its response message as protojson, or empty for an empty message,
//		and goes to a protobuf client as protobuf: see twirpResponse.
//	requests [-v]
//		Print every request the fake received, in order, with the
//		credential it carried (a session token as bearer=, or as apikey= the
//		API key that issued an access token, read from its claims without
//		checking the signature) and the project it named. With -v, each URL
//		has its query, and a JSON body follows its request on a line of its
//		own, with the value of each secret replaced (see loggedBody).
//	body METHOD URL
//		Print the body of the last METHOD request to URL, a URL without a
//		query, as lk sent it.
//
// To regenerate expected output after an intended change, run
//
//	UPDATE_LK_SCRIPTS=1 go test ./cmd/lk -run TestScripts -count=1
//
// and review the diff. Every `cmp` whose expected file is in the archive is
// rewritten with what the run produced; regexp checks (stdout, stderr) are not.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/livekit/protocol/auth"
	"github.com/livekit/protocol/livekit"
	"github.com/rogpeppe/go-internal/testscript"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/livekit/livekit-cli/v3/pkg/bootstrap"
	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
)

func TestMain(m *testing.M) {
	// The tests must not read the CLI config, or act as the user signed in,
	// on the machine that runs them: how a command authenticates depends on
	// both. A script's lk (this binary, run under that name) has the script's
	// own home directory and environment.
	if name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"); name != "lk" {
		home, err := os.MkdirTemp("", "lk-test-home")
		if err != nil {
			panic(err)
		}
		// testscript.Main exits the process, so the (near-empty) directory
		// is left for the system to clear.
		os.Setenv("HOME", home)
		os.Setenv("USERPROFILE", home) // the home directory on Windows
		for _, name := range []string{legacyAuthEnv, "LIVEKIT_URL", "LIVEKIT_API_KEY", "LIVEKIT_API_SECRET"} {
			os.Unsetenv(name)
		}
	}
	testscript.Main(m, map[string]func(){"lk": func() {
		openBrowser = func(string) error { return nil }
		// Even a local template reads the HTTPS template index. Let the
		// script's fake Cloud serve that one URL over its HTTP proxy.
		http.DefaultClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == bootstrap.TemplateIndexURL+"/"+bootstrap.TemplateIndexFile {
				r = r.Clone(r.Context())
				r.URL.Scheme, r.URL.Host, r.URL.Path = "http", "templates.test", "/"+bootstrap.TemplateIndexFile
				r.Host = r.URL.Host
			}
			return http.DefaultTransport.RoundTrip(r)
		})
		main()
	}})
}

func TestScripts(t *testing.T) {
	testscript.Run(t, testscript.Params{
		Dir:   filepath.Join("testdata", "script"),
		Setup: setupScript,
		Cmds: map[string]func(*testscript.TestScript, bool, []string){
			"respond":                   cmdRespond,
			"requests":                  cmdRequests,
			"body":                      cmdBody,
			"mint":                      cmdMint,
			"capture-next-agent-upload": cmdCaptureNextAgentUpload,
		},
		UpdateScripts:       os.Getenv("UPDATE_LK_SCRIPTS") != "",
		RequireExplicitExec: true,
		RequireUniqueNames:  true,
	})
}

// TestAgentSDKScripts runs the scripts in testdata/script-sdk: `lk agent dev`
// with real agent SDK releases, against the fake LiveKit Cloud of TestScripts.
// It needs the releases that scripts/install-agent-sdks.sh installs, in the
// directory that LK_AGENT_SDKS names ($SDKS in a script); without it, it is
// skipped.
func TestAgentSDKScripts(t *testing.T) {
	sdks := os.Getenv("LK_AGENT_SDKS")
	if sdks == "" {
		t.Skip("set LK_AGENT_SDKS to a directory made by scripts/install-agent-sdks.sh")
	}
	sdks, err := filepath.Abs(sdks)
	if err != nil {
		t.Fatal(err)
	}
	testscript.Run(t, testscript.Params{
		Dir: filepath.Join("testdata", "script-sdk"),
		Setup: func(env *testscript.Env) error {
			env.Setenv("SDKS", sdks)
			return setupScript(env)
		},
		Cmds:                map[string]func(*testscript.TestScript, bool, []string){"requests": cmdRequests, "mint": cmdMint},
		RequireExplicitExec: true,
	})
}

// fakeCloudKey finds the script's fakeCloud in its testscript values.
type fakeCloudKey struct{}

func setupScript(env *testscript.Env) error {
	fixtures, err := filepath.Abs(filepath.Join("..", "..", "pkg", "agentfs", "testdata", "docker-workspaces"))
	if err != nil {
		return err
	}
	env.Setenv("WORKSPACE_FIXTURES", fixtures)

	home := filepath.Join(env.WorkDir, "home")
	env.Setenv("HOME", home)
	env.Setenv("USERPROFILE", home) // the home directory on Windows
	// lk warns about a config file anyone else can read, and txtar files are
	// written 0644.
	err = os.Chmod(filepath.Join(home, ".livekit", "cli-config.yaml"), 0o600)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	// lk offers to install skills when it finds a coding agent on PATH,
	// which would add a line to stderr on some machines and not others.
	env.Setenv(skillsPromptOptOutEnv, "1")

	cloud := newFakeCloud()
	env.Defer(cloud.Close)
	env.Values[fakeCloudKey{}] = cloud
	env.Setenv("HTTP_PROXY", cloud.URL)
	env.Setenv("HTTPS_PROXY", cloud.URL)
	// Under -race, lk would otherwise sleep a second before each clean exit.
	env.Setenv("GORACE", strings.TrimSpace(env.Getenv("GORACE")+" atexit_sleep_ms=0"))
	return nil
}

// fakeCloud is an HTTP proxy that serves canned responses for any .test host
// and refuses everything else. It logs every request it receives.
type fakeCloud struct {
	*httptest.Server

	mu        sync.Mutex
	responses map[string]cannedResponse // by "METHOD URL", with the query only if respond had one
	log       []loggedRequest
	bodies    map[string]string // the last request body, by "METHOD URL" without the query

	// mint makes the fake answer a Public API token request it has no canned
	// response for as the Public API does: with an access token carrying the
	// requested grants, signed with mintKey(project). A request without one of
	// the sessions as its bearer gets 401.
	mint     bool
	sessions map[string]bool
	// secrets are the API secrets the fake knows, by API key. A request whose
	// access token is signed by a known key with the wrong secret is logged
	// with badsig.
	secrets map[string]string
}

// loggedRequest is a request the fake received, as `requests` prints it.
type loggedRequest struct {
	target string // METHOD URL, without the query
	query  string
	suffix string // the credential and the project
	body   string // see loggedBody
}

type cannedResponse struct {
	status int
	body   string
}

func newFakeCloud() *fakeCloud {
	f := &fakeCloud{responses: map[string]cannedResponse{}, bodies: map[string]string{}, secrets: map[string]string{}, sessions: map[string]bool{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	return f
}

// projectInPath finds the project id in a Public API path such as
// /v0/projects/p_1/keys or /v0/workspaces/w_1/projects/p_1.
var projectInPath = regexp.MustCompile(`/projects/([^/:]+)`)

// tokenRequestPath matches a Public API token request, capturing the project.
var tokenRequestPath = regexp.MustCompile(`^/v0/projects/([^/:]+)/tokens$`)

// mintKey is the API key the fake signs a project's minted tokens with.
func mintKey(projectID string) string { return "APImint_" + projectID }

const mintSecret = "secretmint"

func (f *fakeCloud) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	// lk reaches a .test host through the proxy as plain HTTP. An https URL
	// arrives as a CONNECT tunnel, which the fake never opens.
	if r.Method == http.MethodConnect || !strings.HasSuffix(r.URL.Hostname(), ".test") {
		f.log = append(f.log, loggedRequest{target: fmt.Sprintf("%s %s refused: not a fake host", r.Method, r.Host)})
		http.Error(w, "fake cloud: lk tried to reach "+r.Host, http.StatusForbidden)
		return
	}

	target := r.Method + " " + r.URL.Scheme + "://" + r.URL.Host + r.URL.Path
	suffix := ""
	if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		if v, err := auth.ParseAPIToken(token); err == nil {
			suffix += " apikey=" + v.APIKey()
			if secret, known := f.secrets[v.APIKey()]; known {
				if _, _, err := v.Verify(secret); err != nil {
					suffix += " badsig"
				}
			}
		} else {
			suffix += " bearer=" + token
		}
	}
	if m := projectInPath.FindStringSubmatch(r.URL.Path); m != nil {
		suffix += " project=" + m[1]
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "fake cloud: "+err.Error(), http.StatusBadRequest)
		return
	}
	f.bodies[target] = string(body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	f.log = append(f.log, loggedRequest{target: target, query: r.URL.RawQuery, suffix: suffix, body: loggedBody(r.Header.Get("Content-Type"), body)})

	res, ok := f.responses[target+"?"+r.URL.Query().Encode()]
	if !ok {
		res, ok = f.responses[target]
	}
	if m := tokenRequestPath.FindStringSubmatch(r.URL.Path); !ok && f.mint && r.Method == http.MethodPost && m != nil {
		res, ok = f.mintToken(r, m[1]), true
	}
	if !ok {
		res = cannedResponse{http.StatusNotImplemented, `{"code":12,"message":"fake cloud: no response for ` + target + `"}`}
		if strings.HasPrefix(r.URL.Path, "/twirp/") {
			res.body = `{"code":"unimplemented","msg":"fake cloud: no response for ` + target + `"}`
		}
	}
	if strings.HasPrefix(r.URL.Path, "/twirp/") && res.status == http.StatusOK && r.Header.Get("Content-Type") == protobufContentType {
		msg, err := twirpResponse(r.URL.Path, res.body)
		if err == nil {
			var b []byte
			if b, err = proto.Marshal(msg); err == nil {
				w.Header().Set("Content-Type", protobufContentType)
				_, _ = w.Write(b)
				return
			}
		}
		res = cannedResponse{http.StatusInternalServerError, `{"code":"internal","msg":"fake cloud: ` + err.Error() + `"}`}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.status)
	fmt.Fprint(w, res.body)
}

const protobufContentType = "application/protobuf"

// twirpResponse decodes body, the protojson 200 body of the Twirp method at
// path (such as /twirp/livekit.CloudAgent/ListAgents), into the method's
// response message. An empty body is an empty message. Decoding is strict,
// so a field the message doesn't have fails.
func twirpResponse(path, body string) (proto.Message, error) {
	service, method, _ := strings.Cut(strings.TrimPrefix(path, "/twirp/"), "/")
	d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(service))
	if err != nil {
		return nil, fmt.Errorf("no Twirp service %s: %w", service, err)
	}
	sd, ok := d.(protoreflect.ServiceDescriptor)
	if !ok {
		return nil, fmt.Errorf("%s is not a service", service)
	}
	md := sd.Methods().ByName(protoreflect.Name(method))
	if md == nil {
		return nil, fmt.Errorf("no method %s in %s", method, service)
	}
	mt, err := protoregistry.GlobalTypes.FindMessageByName(md.Output().FullName())
	if err != nil {
		return nil, err
	}
	msg := mt.New().Interface()
	if body == "" {
		return msg, nil
	}
	return msg, protojson.Unmarshal([]byte(body), msg)
}

// mintToken answers a token request for project as the Public API's
// CreateToken does: an access token with the requested grants, signed with
// mintKey(project). The caller holds f.mu.
func (f *fakeCloud) mintToken(r *http.Request, project string) cannedResponse {
	if bearer, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); !f.sessions[bearer] {
		return cannedResponse{http.StatusUnauthorized, `{"error":{"code":"unauthenticated","message":"authentication required"}}`}
	}
	var req struct {
		Grants auth.ClaimGrants `json:"grants"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return cannedResponse{http.StatusBadRequest, `{"code":3,"message":"fake cloud: bad token request"}`}
	}
	at := auth.NewAccessToken(mintKey(project), mintSecret).SetValidFor(time.Hour)
	*at.GetGrants() = req.Grants
	token, err := at.ToJWT()
	if err != nil {
		return cannedResponse{http.StatusInternalServerError, `{"code":13,"message":"fake cloud: ` + err.Error() + `"}`}
	}
	f.secrets[mintKey(project)] = mintSecret
	expiresAt := time.Now().Add(time.Hour).UTC()
	body, err := json.Marshal(oapi.LivekitPublicapiProjectsV1CreateTokenResponse{Token: &token, ExpiresAt: &expiresAt})
	if err != nil {
		return cannedResponse{http.StatusInternalServerError, `{"code":13,"message":"fake cloud: ` + err.Error() + `"}`}
	}
	return cannedResponse{http.StatusOK, string(body)}
}

// cmdRespond implements `respond METHOD URL STATUS [BODY]`.
func cmdRespond(ts *testscript.TestScript, neg bool, args []string) {
	if neg {
		ts.Fatalf("unsupported: ! respond")
	}
	if len(args) != 3 && len(args) != 4 {
		ts.Fatalf("usage: respond METHOD URL STATUS [BODY]")
	}
	status, err := strconv.Atoi(args[2])
	ts.Check(err)
	body := ""
	if len(args) == 4 {
		body = args[3]
	}
	ts.Check(ts.Value(fakeCloudKey{}).(*fakeCloud).respond(args[0]+" "+args[1], status, body))
}

// capture-next-agent-upload ARCHIVE points lk at a local Cloud Agents server that saves the
// source upload verbatim so a script can inspect what would be built.
func cmdCaptureNextAgentUpload(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: capture-next-agent-upload ARCHIVE")
	}
	archive := ts.MkAbs(args[0])
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	ts.Defer(server.Close)
	mux.Handle(livekit.CloudAgentPathPrefix, livekit.NewCloudAgentServer(&scriptDeployService{uploadURL: server.URL + "/source"}))
	mux.HandleFunc("PUT /source", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err == nil {
			err = os.WriteFile(archive, body, 0o600)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	mux.HandleFunc("POST /source", func(w http.ResponseWriter, r *http.Request) {
		file, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		defer file.Close()
		defer r.MultipartForm.RemoveAll()
		body, err := io.ReadAll(file)
		if err == nil {
			err = os.WriteFile(archive, body, 0o600)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /build", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	ts.Setenv("LK_AGENTS_URL", server.URL)
}

type scriptDeployService struct {
	livekit.CloudAgent
	uploadURL string
}

func (*scriptDeployService) GetClientSettings(context.Context, *livekit.ClientSettingsRequest) (*livekit.ClientSettingsResponse, error) {
	return &livekit.ClientSettingsResponse{Params: []*livekit.SettingsParam{
		{Name: "python-min-sdk-version", Value: "1.0.0"},
		{Name: "node-min-sdk-version", Value: "1.0.0"},
	}}, nil
}

func (s *scriptDeployService) CreateAgent(context.Context, *livekit.CreateAgentRequest) (*livekit.CreateAgentResponse, error) {
	return &livekit.CreateAgentResponse{AgentId: "CA_new", PresignedUrl: s.uploadURL}, nil
}

func (s *scriptDeployService) DeployAgentV2(context.Context, *livekit.DeployAgentV2Request) (*livekit.DeployAgentV2Response, error) {
	return &livekit.DeployAgentV2Response{Success: true, PresignedReq: &livekit.PresignedPostRequest{Url: s.uploadURL, Values: map[string]string{"key": "source.tar.gz"}}}, nil
}

func (*scriptDeployService) ListAgents(context.Context, *livekit.ListAgentsRequest) (*livekit.ListAgentsResponse, error) {
	return &livekit.ListAgentsResponse{Agents: []*livekit.AgentInfo{{AgentId: "CA_new", AgentName: "support"}}}, nil
}

// cmdMint implements `mint SESSION_TOKEN...`: the fake answers token
// requests made with any of those sessions as the Public API does (see
// fakeCloud.mint).
func cmdMint(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) == 0 {
		ts.Fatalf("usage: mint SESSION_TOKEN...")
	}
	f := ts.Value(fakeCloudKey{}).(*fakeCloud)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mint = true
	for _, token := range args {
		f.sessions[token] = true
	}
}

// cmdBody implements `body METHOD URL`.
func cmdBody(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 2 {
		ts.Fatalf("usage: body METHOD URL")
	}
	f := ts.Value(fakeCloudKey{}).(*fakeCloud)
	f.mu.Lock()
	body, ok := f.bodies[args[0]+" "+args[1]]
	f.mu.Unlock()
	if !ok {
		ts.Fatalf("no %s request to %s", args[0], args[1])
	}
	fmt.Fprintln(ts.Stdout(), body)
}

// cmdRequests implements `requests [-v]`.
func cmdRequests(ts *testscript.TestScript, neg bool, args []string) {
	verbose := len(args) == 1 && args[0] == "-v"
	if neg || (len(args) != 0 && !verbose) {
		ts.Fatalf("usage: requests [-v]")
	}
	// Taking Stdout even with nothing to print replaces the last command's
	// stdout, so `! stdout .` checks that no request arrived.
	stdout := ts.Stdout()
	for _, r := range ts.Value(fakeCloudKey{}).(*fakeCloud).loggedRequests() {
		if !verbose {
			fmt.Fprintln(stdout, r.target+r.suffix)
			continue
		}
		target := r.target
		if r.query != "" {
			target += "?" + r.query
		}
		fmt.Fprintln(stdout, target+r.suffix)
		if r.body != "" {
			fmt.Fprintln(stdout, "  "+r.body)
		}
	}
}

// loggedBody is body, a request body of contentType, as `requests -v`
// prints it: a JSON body compacted, with its keys sorted and the value of
// each secret (every field named value) replaced by "REDACTED", so that no
// script prints a secret. It is "" for a body that isn't JSON.
func loggedBody(contentType string, body []byte) string {
	if !strings.HasPrefix(contentType, "application/json") || len(bytes.TrimSpace(body)) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return "invalid JSON: " + err.Error()
	}
	redactValues(v)
	b, err := json.Marshal(v)
	if err != nil {
		return "unprintable JSON: " + err.Error()
	}
	return string(b)
}

// redactValues replaces the value of every field named value in v, a
// decoded JSON value, by "REDACTED".
func redactValues(v any) {
	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			if k == "value" {
				v[k] = "REDACTED"
				continue
			}
			redactValues(e)
		}
	case []any:
		for _, e := range v {
			redactValues(e)
		}
	}
}

// respond answers target ("METHOD URL") with status and body, once
// checkPublicAPIBody accepts the body.
func (f *fakeCloud) respond(target string, status int, body string) error {
	method, rawURL, _ := strings.Cut(target, " ")
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	if err := checkPublicAPIBody(method, u.Path, status, body); err != nil {
		return fmt.Errorf("respond %s %d: %w", target, status, err)
	}
	if strings.HasPrefix(u.Path, "/twirp/") && status == http.StatusOK {
		if _, err := twirpResponse(u.Path, body); err != nil {
			return fmt.Errorf("respond %s %d: %w", target, status, err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := method + " " + u.Scheme + "://" + u.Host + u.Path
	if u.RawQuery != "" {
		key += "?" + u.Query().Encode()
	}
	f.responses[key] = cannedResponse{status, body}
	return nil
}

// publicAPIRoutes are the Public API routes the fake answers, each with the
// generated type of its 200 body, or nil for a route whose body isn't JSON.
var publicAPIRoutes = []struct {
	method string
	path   *regexp.Regexp
	body   func() any
}{
	{http.MethodGet, regexp.MustCompile(`^/v0/projects$`), func() any { return new(oapi.LivekitPublicapiProjectsV1ListProjectsResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+$`), func() any { return new(oapi.LivekitPublicapiProjectsV1GetProjectResponse) }},
	{http.MethodPatch, regexp.MustCompile(`^/v0/projects/[^/]+$`), func() any { return new(oapi.LivekitPublicapiProjectsV1UpdateProjectResponse) }},
	{http.MethodDelete, regexp.MustCompile(`^/v0/projects/[^/]+$`), func() any { return new(oapi.LivekitPublicapiProjectsV1DeleteProjectResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/users$`), func() any { return new(oapi.LivekitPublicapiUsersV1ListUsersResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/keys$`), func() any { return new(oapi.LivekitPublicapiProjectsV1ListKeysResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/keys$`), func() any { return new(oapi.LivekitPublicapiProjectsV1GenerateKeyResponse) }},
	{http.MethodDelete, regexp.MustCompile(`^/v0/projects/[^/]+/keys/[^/]+$`), func() any { return new(oapi.LivekitPublicapiProjectsV1DeleteKeyResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/webhooks$`), func() any { return new(oapi.LivekitPublicapiProjectsV1ListWebhooksResponse) }},
	{http.MethodPatch, regexp.MustCompile(`^/v0/projects/[^/]+/webhooks/[^/]+$`), func() any { return new(oapi.LivekitPublicapiProjectsV1UpdateWebhookResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/members$`), func() any { return new(oapi.LivekitPublicapiProjectsV1ListMembersResponse) }},
	{http.MethodDelete, regexp.MustCompile(`^/v0/projects/[^/]+/members/[^/]+$`), func() any { return new(oapi.LivekitPublicapiProjectsV1RemoveMemberResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/workspaces$`), func() any { return new(oapi.LivekitPublicapiWorkspacesV1ListWorkspacesResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/workspaces/[^/]+$`), func() any { return new(oapi.LivekitPublicapiWorkspacesV1GetWorkspaceResponse) }},
	{http.MethodDelete, regexp.MustCompile(`^/v0/workspaces/[^/]+/members/[^/]+$`), func() any { return new(oapi.LivekitPublicapiWorkspacesV1DeleteMemberResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/sessions$`), func() any { return new(oapi.LivekitPublicapiAnalyticsV1SessionsListResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/sessions/[^/]+$`), func() any { return new(oapi.LivekitPublicapiAnalyticsV1SessionsGetResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/sessions/[^/]+/recording-url$`), func() any { return new(oapi.LivekitPublicapiObservabilityV1RecordingGetURLResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/sessions/[^/]+/transcript$`), func() any { return new(oapi.LivekitPublicapiObservabilityV1TranscriptGetResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/sessions/[^/]+/logs$`), func() any { return new(oapi.LivekitPublicapiObservabilityV1LogsGetResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/sessions/[^/]+/traces$`), func() any { return new(oapi.LivekitPublicapiObservabilityV1TracesGetResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/sessions/[^/]+/metrics$`), func() any { return new(oapi.LivekitPublicapiObservabilityV1MetricsGetResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/logs$`), func() any { return new(oapi.LivekitPublicapiObservabilityV1ProjectLogsListResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/log-patterns$`), func() any { return new(oapi.LivekitPublicapiObservabilityV1LogPatternsListResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/agent-insights$`), func() any { return new(oapi.LivekitPublicapiAnalyticsV1AgentInsightsGetResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/sessions/[^/]+/evals$`), func() any { return new(oapi.LivekitPublicapiObservabilityV1SessionEvalsGetResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/scenarios:generateFromSession$`), func() any { return new(oapi.LivekitPublicapiSimulationsV1ScenariosGenerateFromSessionResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/evals$`), func() any { return new(oapi.LivekitPublicapiEvalsV1EvalsListResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/evals/[^/]+$`), func() any { return new(oapi.LivekitPublicapiEvalsV1EvalsGetResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/evals/[^/]+/diff$`), func() any { return new(oapi.LivekitPublicapiEvalsV1EvalRevisionsDiffResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/evals$`), func() any { return new(oapi.LivekitPublicapiEvalsV1EvalsCreateResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/evals:validate$`), func() any { return new(oapi.LivekitPublicapiEvalsV1EvalsValidateResponse) }},
	{http.MethodPut, regexp.MustCompile(`^/v0/projects/[^/]+/evals/[^/]+/draft$`), func() any { return new(oapi.LivekitPublicapiEvalsV1EvalDraftsSaveResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/evals/[^/]+/draft:publish$`), func() any { return new(oapi.LivekitPublicapiEvalsV1EvalDraftsPublishResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/session-labels$`), func() any { return new(oapi.LivekitPublicapiEvalsV1SessionLabelsCreateResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/session-label-settings$`), func() any { return new(oapi.LivekitPublicapiEvalsV1SessionLabelSettingsOpsGetResponse) }},
	{http.MethodPut, regexp.MustCompile(`^/v0/projects/[^/]+/session-label-settings$`), func() any { return new(oapi.LivekitPublicapiEvalsV1SessionLabelSettingsOpsUpdateResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/session-labels$`), func() any { return new(oapi.LivekitPublicapiEvalsV1SessionLabelsListResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/eval-results$`), func() any { return new(oapi.LivekitPublicapiAnalyticsV1EvalResultsGetResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/eval-sessions$`), func() any { return new(oapi.LivekitPublicapiObservabilityV1EvalSessionsListResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/failure-patterns$`), func() any { return new(oapi.LivekitPublicapiObservabilityV1FailurePatternsListResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/sip/inbound-trunks$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1InboundTrunksListResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/sip/inbound-trunks$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1InboundTrunksCreateResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/sip/inbound-trunks/[^/]+$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1InboundTrunksGetResponse) }},
	{http.MethodPatch, regexp.MustCompile(`^/v0/projects/[^/]+/sip/inbound-trunks/[^/]+$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1InboundTrunksUpdateResponse) }},
	{http.MethodDelete, regexp.MustCompile(`^/v0/projects/[^/]+/sip/inbound-trunks/[^/]+$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1InboundTrunksDeleteResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/sip/outbound-trunks$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1OutboundTrunksListResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/sip/outbound-trunks$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1OutboundTrunksCreateResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/sip/outbound-trunks/[^/]+$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1OutboundTrunksGetResponse) }},
	{http.MethodPatch, regexp.MustCompile(`^/v0/projects/[^/]+/sip/outbound-trunks/[^/]+$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1OutboundTrunksUpdateResponse) }},
	{http.MethodDelete, regexp.MustCompile(`^/v0/projects/[^/]+/sip/outbound-trunks/[^/]+$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1OutboundTrunksDeleteResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/sip/dispatch-rules$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1DispatchRulesListResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/sip/dispatch-rules$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1DispatchRulesCreateResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/sip/dispatch-rules/[^/]+$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1DispatchRulesGetResponse) }},
	{http.MethodPatch, regexp.MustCompile(`^/v0/projects/[^/]+/sip/dispatch-rules/[^/]+$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1DispatchRulesUpdateResponse) }},
	{http.MethodDelete, regexp.MustCompile(`^/v0/projects/[^/]+/sip/dispatch-rules/[^/]+$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1DispatchRulesDeleteResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/sip/participants$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1SIPParticipantsCreateResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/sip/participants:transfer$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1SIPParticipantsTransferResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/sip/calls/[^/]+/pcap-url$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1SIPCallsGetPcapURLResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/phone-numbers:search$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1PhoneNumbersSearchResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/phone-numbers$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1PhoneNumbersListResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/phone-numbers$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1PhoneNumbersPurchaseResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/phone-numbers/[^/]+$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1PhoneNumbersGetResponse) }},
	{http.MethodPatch, regexp.MustCompile(`^/v0/projects/[^/]+/phone-numbers/[^/]+$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1PhoneNumbersUpdateResponse) }},
	{http.MethodDelete, regexp.MustCompile(`^/v0/projects/[^/]+/phone-numbers/[^/]+$`), func() any { return new(oapi.LivekitPublicapiTelephonyV1PhoneNumbersReleaseResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/agent-builder/agents$`), func() any { return new(oapi.LivekitPublicapiAgentbuilderV1AgentsListResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/agent-builder/agents$`), func() any { return new(oapi.LivekitPublicapiAgentbuilderV1AgentsCreateResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/agent-builder/agents/[^/:]+$`), func() any { return new(oapi.LivekitPublicapiAgentbuilderV1AgentsGetResponse) }},
	{http.MethodPatch, regexp.MustCompile(`^/v0/projects/[^/]+/agent-builder/agents/[^/:]+$`), func() any { return new(oapi.LivekitPublicapiAgentbuilderV1AgentsUpdateResponse) }},
	{http.MethodDelete, regexp.MustCompile(`^/v0/projects/[^/]+/agent-builder/agents/[^/:]+$`), func() any { return new(oapi.LivekitPublicapiAgentbuilderV1AgentsDeleteResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/agent-builder/agents/[^/:]+:deploy$`), func() any { return new(oapi.LivekitPublicapiAgentbuilderV1AgentsDeployResponse) }},
	{http.MethodPatch, regexp.MustCompile(`^/v0/projects/[^/]+/agent-builder/agents/[^/]+/secrets$`), func() any { return new(oapi.LivekitPublicapiAgentbuilderV1AgentSecretsUpdateResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/agent-builder/agents/[^/]+/versions$`), func() any { return new(oapi.LivekitPublicapiAgentbuilderV1AgentVersionsListResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/agent-builder/agents/[^/]+/code-url$`), func() any { return new(oapi.LivekitPublicapiAgentbuilderV1AgentsGetCodeURLResponse) }},
	// The signed URL of an Agent Builder agent's code answers a zip, not JSON.
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/agent-builder/agents/[^/]+/versions/[^/]+/code$`), nil},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/agents$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentsListResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/agents/[^/]+$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentsGetResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/agents/[^/]+/versions$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentVersionsListResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/agents/[^/]+/versions/[^/]+/build-log$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentBuildLogGetResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/agents/[^/]+/secrets$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentSecretsListResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/agent-client-settings$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentClientSettingsGetResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/agents/[^/]+:restart$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentsRestartResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/agents/[^/]+:rollback$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentsRollbackResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/agents/[^/]+:promote$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentsPromoteResponse) }},
	{http.MethodDelete, regexp.MustCompile(`^/v0/projects/[^/]+/agents/[^/]+$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentsDeleteResponse) }},
	{http.MethodPatch, regexp.MustCompile(`^/v0/projects/[^/]+/agents/[^/]+/secrets$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentSecretsUpdateResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/agents$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentsCreateResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/agents/[^/]+:deploy$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentsDeployResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/agents/[^/]+:startBuild$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentBuildsStartResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/private-links$`), func() any { return new(oapi.LivekitPublicapiAgentsV1PrivateLinksCreateResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/private-links$`), func() any { return new(oapi.LivekitPublicapiAgentsV1PrivateLinksListResponse) }},
	{http.MethodDelete, regexp.MustCompile(`^/v0/projects/[^/]+/private-links/[^/]+$`), func() any { return new(oapi.LivekitPublicapiAgentsV1PrivateLinksDeleteResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/private-links/[^/]+/status$`), func() any { return new(oapi.LivekitPublicapiAgentsV1PrivateLinksGetStatusResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/agents/[^/]+/embed$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentEmbedsGetResponse) }},
	{http.MethodPatch, regexp.MustCompile(`^/v0/projects/[^/]+/agents/[^/]+/embed$`), func() any { return new(oapi.LivekitPublicapiAgentsV1AgentEmbedsUpdateResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/projects/[^/]+/simulation-runs/[^/:]+$`), func() any { return new(oapi.LivekitPublicapiSimulationsV1SimulationRunsGetResponse) }},
	{http.MethodPost, regexp.MustCompile(`^/v0/projects/[^/]+/simulation-runs/[^/:]+:cancel$`), func() any { return new(oapi.LivekitPublicapiSimulationsV1SimulationRunsCancelResponse) }},
	{http.MethodGet, regexp.MustCompile(`^/v0/users/me$`), func() any { return new(oapi.LivekitPublicapiUsersV1GetCurrentUserResponse) }},
	{http.MethodDelete, regexp.MustCompile(`^/v0/users/me/session-token$`), func() any { return new(oapi.LivekitPublicapiUsersV1SessionTokenRevokeResponse) }},
}

// middlewareError is the body the Public API's auth middleware and panic
// recovery send for a 401 or 500. The spec describes it only in prose, so
// it has no generated type; it goes away when they send a google.rpc.Status.
type middlewareError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// checkPublicAPIBody checks a canned body for a Public API route (a /v0
// path) against the client generated from the Public API's spec: a 2xx body
// must decode into the route's type in publicAPIRoutes, and an error body
// into a google.rpc.Status, or a middlewareError for a 401 or 500. Decoding
// is strict, so a field the spec doesn't have fails, and a regeneration that
// changes a type fails the scripts that send its old shape.
func checkPublicAPIBody(method, path string, status int, body string) error {
	if !strings.HasPrefix(path, "/v0/") {
		return nil
	}
	var probe struct {
		Error json.RawMessage `json:"error"`
	}
	var v any
	switch {
	case (status == http.StatusUnauthorized || status == http.StatusInternalServerError) && json.Unmarshal([]byte(body), &probe) == nil && probe.Error != nil:
		v = new(middlewareError)
	case status >= 400:
		v = new(oapi.GoogleRpcStatus)
	default:
		for _, r := range publicAPIRoutes {
			if r.method == method && r.path.MatchString(path) {
				if r.body == nil {
					return nil
				}
				v = r.body()
				break
			}
		}
		if v == nil {
			return fmt.Errorf("no generated type for %s %s; add the route to publicAPIRoutes", method, path)
		}
	}
	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("body doesn't match the spec's %T: %w", v, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("body has data after its JSON value")
	}
	return nil
}

// requests returns the log of every request the fake received, as
// `requests` prints it.
func (f *fakeCloud) requests() []string {
	var lines []string
	for _, r := range f.loggedRequests() {
		lines = append(lines, r.target+r.suffix)
	}
	return lines
}

// loggedRequests returns every request the fake received.
func (f *fakeCloud) loggedRequests() []loggedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.log)
}
