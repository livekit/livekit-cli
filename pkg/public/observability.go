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

package public

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/livekit/livekit-cli/v3/pkg/public/oapi"
)

// Recording names accepted by RecordingURLOptions.Recording.
const (
	RecordingAudio       = "audio"
	RecordingChatHistory = "chat-history"
)

// RecordingURLOptions chooses which of a session's recordings
// GetSessionRecordingURL signs a URL for.
type RecordingURLOptions struct {
	// Recording is "audio" (Ogg) or "chat-history" (JSON). Required.
	Recording string
}

// parseRecordingFileType maps a friendly recording name to the wire enum.
func parseRecordingFileType(s string) (oapi.LivekitPublicapiObservabilityV1RecordingFileType, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case RecordingAudio:
		return oapi.RECORDINGFILETYPEAUDIO, nil
	case RecordingChatHistory:
		return oapi.RECORDINGFILETYPECHATHISTORY, nil
	case "":
		return "", errors.New(`recording type is required ("audio" or "chat-history")`)
	default:
		return "", fmt.Errorf("invalid recording type %q (expected \"audio\" or \"chat-history\")", s)
	}
}

// Validate reports a missing or unknown recording name. GetSessionRecordingURL
// makes the same check before sending a request; callers can run it earlier.
func (o RecordingURLOptions) Validate() error {
	_, err := parseRecordingFileType(o.Recording)
	return err
}

// GetSessionRecordingURL returns a short-lived signed URL for one of a session's
// recordings, with when it expires and when the recording started. The URL
// downloads straight from the project's data region (see DownloadRecording).
// While the session is active or has just ended, its agent can still upload
// the recording, so one that isn't there yet comes back with an empty Url and
// a DataStatus that says when to read again. Otherwise a session with no such
// recording is NotFound (see IsNotFound), or, while the project's user data
// recording is off, a FailedPrecondition that ObservabilityDisabled recognizes.
func (c *Client) GetSessionRecordingURL(ctx context.Context, projectID, sessionID string, opts RecordingURLOptions) (*oapi.LivekitPublicapiObservabilityV1RecordingGetURLResponse, error) {
	fileType, err := parseRecordingFileType(opts.Recording)
	if err != nil {
		return nil, err
	}
	resp, err := c.gen.ObservabilityServiceGetSessionRecordingURLWithResponse(ctx, projectID, sessionID,
		&oapi.ObservabilityServiceGetSessionRecordingURLParams{FileType: &fileType})
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return resp.JSON200, nil
}

// ObservabilityDisabled reports whether err is the Public API's answer to an
// observability read that found nothing while the project's user data
// recording is off. dashboardURL is the project's settings page where an admin
// turns recording on; it can be empty.
func ObservabilityDisabled(err error) (dashboardURL string, ok bool) {
	var detail struct {
		DashboardURL string `json:"dashboardUrl"`
	}
	if !errorDetail(err, "livekit.publicapi.observability.v1.ObservabilityDisabled", &detail) {
		return "", false
	}
	return detail.DashboardURL, true
}

// TranscriptItem is one entry in a session's conversation, with the variant
// the API sent decoded: exactly one of Message, ToolCall, ToolResult,
// AgentHandoff and ConfigUpdate is set, or none for a kind newer than this
// client. It marshals back to the API's own JSON.
type TranscriptItem struct {
	ID string `json:"id,omitempty"`
	// Timestamp is when the item happened: for a message, when its speaker
	// started speaking.
	Timestamp    *time.Time                                                      `json:"timestamp,omitempty"`
	Message      *oapi.LivekitPublicapiObservabilityV1TranscriptItemMessage      `json:"message,omitempty"`
	ToolCall     *oapi.LivekitPublicapiObservabilityV1TranscriptItemToolCall     `json:"toolCall,omitempty"`
	ToolResult   *oapi.LivekitPublicapiObservabilityV1TranscriptItemToolResult   `json:"toolResult,omitempty"`
	AgentHandoff *oapi.LivekitPublicapiObservabilityV1TranscriptItemAgentHandoff `json:"agentHandoff,omitempty"`
	ConfigUpdate *oapi.LivekitPublicapiObservabilityV1TranscriptItemConfigUpdate `json:"configUpdate,omitempty"`
}

// TranscriptPage is one page of a session's transcript.
type TranscriptPage struct {
	// Items are oldest first, in the order the agent recorded them.
	Items []TranscriptItem
	// NextCursor is non-empty when more pages remain (pass it back as
	// PageOptions.Cursor).
	NextCursor string
	// SkippedRecords counts this page's records the server couldn't read as
	// transcript items and left out.
	SkippedRecords int
	// DataStatus says whether more of the session's data can still arrive,
	// and when to read again; nil from a Public API that doesn't say.
	DataStatus *oapi.LivekitPublicapiObservabilityV1DataStatus
}

// GetSessionTranscript returns one page of a session's conversation: messages
// with their roles and latencies, tool calls and results, agent handoffs and
// configuration changes. The agent exports its transcript when the session
// ends, so an active session returns what exists so far, usually nothing,
// without an error; DataStatus says whether more can still arrive. An
// unknown session is NotFound (see IsNotFound); an empty first page while the
// project's user data recording is off is a FailedPrecondition that
// ObservabilityDisabled recognizes.
func (c *Client) GetSessionTranscript(ctx context.Context, projectID, sessionID string, opts PageOptions) (*TranscriptPage, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	params := &oapi.ObservabilityServiceGetSessionTranscriptParams{}
	params.PagePageSize, params.PageCursor = opts.params()
	resp, err := c.gen.ObservabilityServiceGetSessionTranscriptWithResponse(ctx, projectID, sessionID, params)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	// The generated item is a union that hides which variant it holds, so
	// decode the body again into items that say.
	var body struct {
		Items []TranscriptItem `json:"items"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		return nil, fmt.Errorf("unexpected response from server: %w", err)
	}
	page := &TranscriptPage{Items: body.Items, NextCursor: pageCursor(resp.JSON200.PageInfo), DataStatus: resp.JSON200.DataStatus}
	if n := resp.JSON200.SkippedRecords; n != nil {
		page.SkippedRecords = *n
	}
	return page, nil
}

// LogOptions filters, orders and pages GetSessionLogs. Zero values return every
// record, oldest first, with the server's page size. A cursor pages only a
// request with the same Levels and SortOrder.
type LogOptions struct {
	PageOptions
	// Levels keeps records at any of these levels: "trace", "debug", "info",
	// "warn", "error" or "fatal" ("warning" and "critical", as Python names
	// them, also work). Empty returns every record, including those with no
	// level, such as a passed evaluation.
	Levels []string
	// SortOrder orders by time: "asc" (the server's default) or "desc".
	SortOrder string
}

// parseLogLevel maps a friendly log level name to the wire enum.
func parseLogLevel(s string) (oapi.LivekitPublicapiObservabilityV1LogLevel, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "trace":
		return oapi.LOGLEVELTRACE, nil
	case "debug":
		return oapi.LOGLEVELDEBUG, nil
	case "info":
		return oapi.LOGLEVELINFO, nil
	case "warn", "warning":
		return oapi.LOGLEVELWARN, nil
	case "error":
		return oapi.LOGLEVELERROR, nil
	case "fatal", "critical":
		return oapi.LOGLEVELFATAL, nil
	default:
		return "", fmt.Errorf("invalid log level %q (expected trace, debug, info, warn, error or fatal)", s)
	}
}

// getSessionLogsParams translates opts into the generated query params,
// rejecting a negative limit and unknown level or sort order names before any
// request is sent.
func getSessionLogsParams(opts LogOptions) (*oapi.ObservabilityServiceGetSessionLogsParams, error) {
	if err := opts.PageOptions.Validate(); err != nil {
		return nil, err
	}
	params := &oapi.ObservabilityServiceGetSessionLogsParams{}
	params.PagePageSize, params.PageCursor = opts.params()
	if len(opts.Levels) > 0 {
		levels := make([]oapi.LivekitPublicapiObservabilityV1LogLevel, 0, len(opts.Levels))
		for _, name := range opts.Levels {
			level, err := parseLogLevel(name)
			if err != nil {
				return nil, err
			}
			levels = append(levels, level)
		}
		params.LogLevels = &levels
	}
	if opts.SortOrder != "" {
		order, err := parseSortOrder(opts.SortOrder)
		if err != nil {
			return nil, err
		}
		params.SortOrder = &order
	}
	return params, nil
}

// Validate reports a negative limit or an unknown level or sort order name.
// GetSessionLogs makes the same checks before sending a request; callers can
// run them earlier.
func (o LogOptions) Validate() error {
	_, err := getSessionLogsParams(o)
	return err
}

// LogPage is one page of a session's agent logs.
type LogPage struct {
	// Records are in the requested time order, oldest first by default.
	Records []oapi.LivekitPublicapiObservabilityV1LogRecord
	// NextCursor is non-empty when more pages remain (pass it back as
	// LogOptions.Cursor).
	NextCursor string
	// DataStatus says whether more of the session's data can still arrive,
	// and when to read again; nil from a Public API that doesn't say.
	DataStatus *oapi.LivekitPublicapiObservabilityV1DataStatus
}

// GetSessionLogs returns one page of the log records a session's agents
// exported: what the dashboard's logs panel shows, without the chat history
// GetSessionTranscript reads. An active session returns what its agents have
// exported so far. An unknown session is NotFound (see IsNotFound); an empty
// unfiltered first page while the project's user data recording is off is a
// FailedPrecondition that ObservabilityDisabled recognizes. A read filtered by
// Levels can come back empty without an error.
func (c *Client) GetSessionLogs(ctx context.Context, projectID, sessionID string, opts LogOptions) (*LogPage, error) {
	params, err := getSessionLogsParams(opts)
	if err != nil {
		return nil, err
	}
	resp, err := c.gen.ObservabilityServiceGetSessionLogsWithResponse(ctx, projectID, sessionID, params)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return &LogPage{Records: items(resp.JSON200.Items), NextCursor: pageCursor(resp.JSON200.PageInfo), DataStatus: resp.JSON200.DataStatus}, nil
}

// TracePage is one page of a session's trace spans.
type TracePage struct {
	// Spans are by start time, oldest first, ties broken by span id. Each names
	// its parent, so the pages together rebuild the span tree.
	Spans []oapi.LivekitPublicapiObservabilityV1Span
	// NextCursor is non-empty when more pages remain (pass it back as
	// PageOptions.Cursor).
	NextCursor string
	// DataStatus says whether more of the session's data can still arrive,
	// and when to read again; nil from a Public API that doesn't say.
	DataStatus *oapi.LivekitPublicapiObservabilityV1DataStatus
}

// GetSessionTraces returns one page of the spans a session's agents exported:
// what the dashboard's trace view shows. A span's attributes are typed, with
// its resource's and scope's merged in. The pages read the spans the first
// page found, so a span exported later needs a new read; an active session
// returns what its agents have exported so far. An unknown session is NotFound
// (see IsNotFound); an empty first page while the project's user data
// recording is off is a FailedPrecondition that ObservabilityDisabled
// recognizes.
func (c *Client) GetSessionTraces(ctx context.Context, projectID, sessionID string, opts PageOptions) (*TracePage, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	params := &oapi.ObservabilityServiceGetSessionTracesParams{}
	params.PagePageSize, params.PageCursor = opts.params()
	resp, err := c.gen.ObservabilityServiceGetSessionTracesWithResponse(ctx, projectID, sessionID, params)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	return &TracePage{Spans: items(resp.JSON200.Items), NextCursor: pageCursor(resp.JSON200.PageInfo), DataStatus: resp.JSON200.DataStatus}, nil
}

// MetricOptions filters and pages GetSessionMetrics. Zero values return every
// metric's points, oldest first, with the server's page size. A cursor pages
// only a request with the same Names.
type MetricOptions struct {
	PageOptions
	// Names keeps only the points of these metrics, matched exactly, such as
	// lk.agents.turn.e2e_latency. Empty returns every metric.
	Names []string
}

// getSessionMetricsParams translates opts into the generated query params,
// rejecting a negative limit and a blank metric name before any request is
// sent.
func getSessionMetricsParams(opts MetricOptions) (*oapi.ObservabilityServiceGetSessionMetricsParams, error) {
	if err := opts.PageOptions.Validate(); err != nil {
		return nil, err
	}
	params := &oapi.ObservabilityServiceGetSessionMetricsParams{}
	params.PagePageSize, params.PageCursor = opts.params()
	if len(opts.Names) > 0 {
		names := make([]string, 0, len(opts.Names))
		for _, name := range opts.Names {
			name = strings.TrimSpace(name)
			if name == "" {
				return nil, errors.New("metric name must not be empty")
			}
			names = append(names, name)
		}
		params.Names = &names
	}
	return params, nil
}

// Validate reports a negative limit or a blank metric name. GetSessionMetrics
// makes the same checks before sending a request; callers can run them
// earlier.
func (o MetricOptions) Validate() error {
	_, err := getSessionMetricsParams(o)
	return err
}

// MetricPoint is one OpenTelemetry metric data point a session's agent
// exported, with the data the API sent decoded: Value for a gauge or sum,
// Histogram for a histogram or exponential histogram, or neither for a kind
// newer than this client. It marshals back to the API's own JSON.
type MetricPoint struct {
	// Name is the metric's name, such as lk.agents.turn.e2e_latency.
	Name string `json:"name,omitempty"`
	// Unit is the metric's unit as the agent declared it, such as "s" or
	// "{token}"; empty when it declared none.
	Unit string                                         `json:"unit,omitempty"`
	Kind oapi.LivekitPublicapiObservabilityV1MetricKind `json:"kind,omitempty"`
	// StartTime and EndTime are the interval the point covers; a gauge has no
	// StartTime.
	StartTime *time.Time `json:"startTime,omitempty"`
	EndTime   *time.Time `json:"endTime,omitempty"`
	// Attributes are typed, with the point's resource's and scope's merged in.
	Attributes map[string]*oapi.GoogleProtobufValue                 `json:"attributes,omitempty"`
	Value      *float64                                             `json:"value,omitempty"`
	Histogram  *oapi.LivekitPublicapiObservabilityV1MetricHistogram `json:"histogram,omitempty"`
}

// MetricPage is one page of a session's metric points.
type MetricPage struct {
	// Points are by end time, oldest first.
	Points []MetricPoint
	// NextCursor is non-empty when more pages remain (pass it back as
	// MetricOptions.Cursor).
	NextCursor string
	// DataStatus says whether more of the session's data can still arrive,
	// and when to read again; nil from a Public API that doesn't say.
	DataStatus *oapi.LivekitPublicapiObservabilityV1DataStatus
}

// GetSessionMetrics returns one page of the OpenTelemetry metric points a
// session's agents exported, such as turn latencies and token usage. They are
// the raw metrics agents emit, so they won't exactly match the dashboard's
// metrics panel, which derives its numbers from the transcript and traces;
// only agents that export OpenTelemetry metrics to LiveKit Cloud produce them.
// An active session returns what its agents have exported so far. An unknown
// session is NotFound (see IsNotFound); an empty unfiltered first page while
// the project's user data recording is off is a FailedPrecondition that
// ObservabilityDisabled recognizes. A read filtered by Names can come back
// empty without an error.
func (c *Client) GetSessionMetrics(ctx context.Context, projectID, sessionID string, opts MetricOptions) (*MetricPage, error) {
	params, err := getSessionMetricsParams(opts)
	if err != nil {
		return nil, err
	}
	resp, err := c.gen.ObservabilityServiceGetSessionMetricsWithResponse(ctx, projectID, sessionID, params)
	if err != nil {
		return nil, err
	}
	if resp.JSON200 == nil {
		return nil, responseError(resp.StatusCode(), resp.Body)
	}
	// The generated point is a union that hides whether it holds a value or a
	// histogram, so decode the body again into points that say.
	var body struct {
		Items []MetricPoint `json:"items"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		return nil, fmt.Errorf("unexpected response from server: %w", err)
	}
	return &MetricPage{Points: body.Items, NextCursor: pageCursor(resp.JSON200.PageInfo), DataStatus: resp.JSON200.DataStatus}, nil
}

// gzipMagic opens every gzip stream (RFC 1952).
var gzipMagic = []byte{0x1f, 0x8b}

// signedURLClient downloads from the signed URLs the Public API returns:
// recordings, builder agent code and SIP call PCAPs. It is its own client, not
// http.DefaultClient, so nothing else in the process can give it a cookie jar
// or a credential-adding transport, and so a stalled server can't hang the
// download forever: it must start answering within ResponseHeaderTimeout, and
// the whole download, an hour-long recording included, must finish within
// Timeout.
var signedURLClient = &http.Client{
	Timeout: 10 * time.Minute,
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	},
}

// DownloadRecording copies the recording at a signed URL from
// GetSessionRecordingURL into w and returns the bytes written. The URL carries
// its own authorization, so the request sends no credentials: never the user's
// session token, and no cookie, even across a redirect. Its errors never hold
// the URL's path or query string, where the signature is, and never quote the
// store's answer, which can repeat either. Chat history is stored
// gzip-encoded; a gzip body is decompressed whether or not the HTTP transport
// already did it, so w always gets the plain file.
func DownloadRecording(ctx context.Context, signedURL string, w io.Writer) (int64, error) {
	resp, err := getSignedURL(ctx, "recording", signedURL)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, signedURLStatusError("recording", resp.StatusCode)
	}

	br := bufio.NewReader(resp.Body)
	var body io.Reader = br
	if head, _ := br.Peek(len(gzipMagic)); bytes.Equal(head, gzipMagic) {
		zr, err := gzip.NewReader(br)
		if err != nil {
			return 0, fmt.Errorf("download recording: %w", err)
		}
		defer zr.Close()
		body = zr
	}
	n, err := io.Copy(w, body)
	if err != nil {
		return n, fmt.Errorf("download recording: %w", err)
	}
	return n, nil
}

// getSignedURL sends a GET for signedURL with signedURLClient and returns the
// response, whatever its status. what names the download in an error, as in
// "download recording". A signed URL's secret can be in its path (an Oracle
// pre-authenticated request) or its query string (a signature), so an error
// names only the URL's scheme and host.
func getSignedURL(ctx context.Context, what, signedURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, signedURL, nil)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", what, hostOnlyURLError(err))
	}
	resp, err := signedURLClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", what, hostOnlyURLError(err))
	}
	return resp, nil
}

// signedURLStatusError is the error for a signed URL that answered status and
// not 200. It names the status and never quotes the answer's body: a store
// can repeat the URL it was asked for there, or name another signed URL, and
// either holds a secret.
func signedURLStatusError(what string, status int) error {
	switch status {
	case http.StatusForbidden, http.StatusNotFound:
		// A store answers an expired URL like one it never issued.
		return fmt.Errorf("download %s: unexpected response (HTTP %d): %s; the URL may have expired, so run the command again",
			what, status, http.StatusText(status))
	default:
		return fmt.Errorf("download %s: unexpected response (HTTP %d): %s", what, status, http.StatusText(status))
	}
}

// errSignedURLRequest stands in for the cause of a failed request to a signed
// URL when the cause's text could hold a URL.
var errSignedURLRequest = errors.New("the request failed")

// hostOnlyURLError cuts the URL that a *url.Error names down to its scheme
// and host, so a secret in the path or the query string can't reach a
// terminal or a log through an error message. It keeps the cause only when
// urlFreeCause knows its text holds no URL: net/http quotes a redirect's
// whole Location in the cause when the Location doesn't parse. Other errors
// pass through.
func hostOnlyURLError(err error) error {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		host := "[redacted]"
		if u, perr := url.Parse(uerr.URL); perr == nil && u.Host != "" {
			host = u.Scheme + "://" + u.Host
		}
		uerr.URL = host
		if !urlFreeCause(uerr.Err) {
			uerr.Err = errSignedURLRequest
		}
	}
	return err
}

// urlFreeCause reports whether err is a kind of request failure whose text
// names at most a host: a canceled or timed out request, a connection or DNS
// failure, a certificate the client doesn't trust, or a connection that
// closed early.
func urlFreeCause(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var (
		opErr   *net.OpError
		dnsErr  *net.DNSError
		certErr *tls.CertificateVerificationError
		nested  *url.Error
		netErr  net.Error
	)
	switch {
	case errors.As(err, &nested):
		return false
	case errors.As(err, &opErr), errors.As(err, &dnsErr), errors.As(err, &certErr):
		return true
	}
	return errors.As(err, &netErr) && netErr.Timeout()
}
