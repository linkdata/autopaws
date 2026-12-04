package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/linkdata/autopaws/apiwire"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type failedMCPTransport struct{ failure error }

func (transport failedMCPTransport) Connect(context.Context) (mcp.Connection, error) {
	return nil, transport.failure
}

type preInitPingTransport struct{ mcp.Transport }

func (transport preInitPingTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	conn, err := transport.Transport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	id, _ := jsonrpc.MakeID("pre-init")
	if err := callMCPFixture(ctx, conn, &jsonrpc.Request{ID: id, Method: "ping"}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func callMCPFixture(ctx context.Context, conn mcp.Connection, request *jsonrpc.Request) error {
	if err := conn.Write(ctx, request); err != nil {
		return err
	}
	message, err := conn.Read(ctx)
	if err != nil {
		return err
	}
	if response, ok := message.(*jsonrpc.Response); !ok || response.ID != request.ID || response.Error != nil {
		return errors.New("fixture MCP request did not receive a successful response")
	}
	return nil
}

func TestCommandHelpAndArguments(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "not-created")
	for _, vector := range []struct {
		args []string
		code int
		text string
	}{
		{[]string{"-help"}, 0, "127.0.0.1:9329"},
		{[]string{"-h"}, 0, "-capture-log"},
		{[]string{"-capture-log", logPath, "--help"}, 0, "Usage:"},
		{[]string{"-config", filepath.Join(t.TempDir(), "missing.yaml"), "--help"}, 0, "-config"},
		{[]string{"-unknown"}, 2, "flag provided but not defined"},
		{[]string{"-api"}, 2, "flag needs an argument"},
		{[]string{"extra"}, 2, "unexpected arguments: extra"},
		{[]string{"-api="}, 2, "-api:"},
		{[]string{"-api", "localhost"}, 2, "-api:"},
		{[]string{"-api", "localhost:"}, 2, "1..65535"},
		{[]string{"-api", "localhost:0"}, 2, "1..65535"},
		{[]string{"-api", "localhost:65536"}, 2, "1..65535"},
		{[]string{"-api", "localhost:http"}, 2, "1..65535"},
		{[]string{"-vision-api", "http://localhost:11434/v1"}, 2, "configured together"},
		{[]string{"-vision-model", "model"}, 2, "configured together"},
		{[]string{"-vision-api", "file:///tmp/vision", "-vision-model", "model"}, 2, "http(s) URL"},
		{[]string{"-vision-api", "http://localhost:11434/v1", "-vision-model", "model", "-vision-request-json", "{\"stream\":true}"}, 2, "cannot override stream"},
	} {
		t.Run(strings.Join(vector.args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), vector.args, nil, &stdout, &stderr)
			if code != vector.code {
				t.Fatalf("exit %d; want %d: %s %s", code, vector.code, stdout.String(), stderr.String())
			}
			output, other := &stderr, &stdout
			if vector.code == 0 {
				output, other = &stdout, &stderr
			}
			if !strings.Contains(output.String(), vector.text) || other.Len() != 0 {
				t.Fatalf("wrong command output: stdout %q stderr %q", stdout.String(), stderr.String())
			}
		})
	}
	if _, err := os.Stat(logPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("help created a capture directory: %v", err)
	}
}

func TestCommandConfigAndOverrides(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "autopaws.yaml")
	missing := filepath.Join(directory, "missing")
	for _, vector := range []struct {
		name, contents string
		args           []string
		code           int
		text           string
	}{
		{"shared file", "api: localhost:9329\ntarget-layout: absent\nvision-api: http://localhost:11434/v1\nvision-model: model\nvision-max-width: 1280\nvision-request-json: '{\"reasoning_effort\":\"none\"}'", nil, 1, "transport failure"},
		{"invalid API", "api: localhost:0", nil, 2, "1..65535"},
		{"disabled API", "api: ''\nweb: localhost:9330", nil, 2, "-api:"},
		{"API override", "api: localhost:0", []string{"-api=localhost:9329"}, 1, "transport failure"},
		{"vision pair", "vision-model: model", nil, 2, "configured together"},
		{"vision width", "vision-api: http://localhost/v1\nvision-model: model\nvision-max-width: 0", nil, 2, "64..4096"},
		{"vision JSON", "vision-api: http://localhost/v1\nvision-model: model\nvision-request-json: '{\"stream\":true}'", nil, 2, "cannot override stream"},
		{"vision override", "vision-model: model", []string{"-vision-model="}, 1, "transport failure"},
		{"API token file", "token-file: " + missing, nil, 1, missing},
		{"inline token", "token: '  a+;å% secret  '", nil, 1, "transport failure"},
		{"invalid token", "token: '  '", nil, 1, "token"},
		{"conflicting tokens", "token: secret\ntoken-file: " + missing, nil, 1, "token"},
		{"vision token file", "vision-token-file: " + missing, nil, 1, "vision token:"},
		{"invalid file", "unknown: true", nil, 2, "unknown setting"},
	} {
		t.Run(vector.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(vector.contents), 0o600); err != nil {
				t.Fatal(err)
			}
			args := append([]string{"-config", path}, vector.args...)
			var stdout, stderr bytes.Buffer
			code := run(t.Context(), args, failedMCPTransport{errors.New("transport failure")}, &stdout, &stderr)
			if code != vector.code || stdout.Len() != 0 || !strings.Contains(stderr.String(), vector.text) {
				t.Fatalf("config exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestCommandAddressValidationAndTransportFailure(t *testing.T) {
	failure := errors.New("transport failure")
	for _, address := range []string{"localhost:1", "[::1]:65535", ":9329"} {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), []string{"-api", address}, failedMCPTransport{failure}, &stdout, &stderr); code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), failure.Error()) {
			t.Fatalf("runtime failure at %q: exit %d stdout %q stderr %q", address, code, stdout.String(), stderr.String())
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var stdout, stderr bytes.Buffer
	if code := run(ctx, nil, nil, &stdout, &stderr); code != 0 || stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatalf("pre-canceled command touched stdio/transport: %d %q %q", code, stdout.String(), stderr.String())
	}
}

func TestCommandSDKRunAndShutdown(t *testing.T) {
	for _, signal := range []bool{false, true} {
		t.Run(map[bool]string{false: "client exit", true: "process context"}[signal], func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			serverTransport, clientTransport := mcp.NewInMemoryTransports()
			var stdout, stderr bytes.Buffer
			done := make(chan int, 1)
			registered := make(chan json.RawMessage, 2)
			registrationClosed := make(chan error, 1)
			var registrations atomic.Int32
			fake := sdkNewAPI(t, func(conn net.Conn, request apiwire.Request) sdkReply {
				if request.Token != "a+;å% secret" {
					t.Error("configured API token was not sent")
				}
				if request.Method == "register_mcp" {
					registered <- request.Params
					if signal {
						return sdkReply{code: apiwire.ErrUnknownMethod}
					}
					if registrations.Add(1) == 1 {
						_ = conn.Close() // Simulate the daemon dropping its first registration.
						return sdkReply{}
					}
					var data [1]byte
					_, err := conn.Read(data[:])
					registrationClosed <- err
					return sdkReply{}
				}
				return sdkReply{result: map[string]bool{"fixture": true}}
			})
			tokenPath := filepath.Join(t.TempDir(), "token")
			if err := os.WriteFile(tokenPath, []byte("a+;å% secret\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			args := []string{"-api", fake.listener.Addr().String(), "-token-file", tokenPath}
			if signal {
				path := filepath.Join(t.TempDir(), "autopaws.yaml")
				contents := []byte("api: " + fake.listener.Addr().String() + "\ntoken: '  a+;å% secret  '\nvision-api: http://localhost:11434/v1\nvision-model: model\n")
				if err := os.WriteFile(path, contents, 0o600); err != nil {
					t.Fatal(err)
				}
				args = []string{"-config", path}
			}
			go func() {
				done <- run(ctx, args, serverTransport, &stdout, &stderr)
			}()
			callCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			hostApp := &mcp.Implementation{Name: "fixture-editor", Version: "3.14.2"}
			client := mcp.NewClient(hostApp, nil)
			protocol := "2026-07-28"
			var transport mcp.Transport = clientTransport
			if signal {
				protocol = "2025-11-25"
				transport = preInitPingTransport{clientTransport}
			}
			session, err := client.Connect(callCtx, transport, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			if negotiated := session.InitializeResult().ProtocolVersion; negotiated != protocol {
				t.Fatalf("negotiated protocol %q, want %q", negotiated, protocol)
			}
			wantRegistrations := 2
			if signal {
				wantRegistrations = 1
			}
			wantPath, err := os.Executable()
			if err != nil {
				wantPath = ""
			}
			for range wantRegistrations {
				select {
				case raw := <-registered:
					var report struct {
						Version       string `json:"version"`
						Path          string `json:"path"`
						ClientName    string `json:"client_name"`
						ClientVersion string `json:"client_version"`
					}
					if err := json.Unmarshal(raw, &report); err != nil || report.Version == "" ||
						report.Version != session.InitializeResult().ServerInfo.Version || report.Path != wantPath {
						t.Fatalf("registration did not identify this MCP executable: %s (%v)", raw, err)
					}
					if report.ClientName != hostApp.Name || report.ClientVersion != hostApp.Version {
						t.Fatalf("registration did not report the MCP client info: %s", raw)
					}
				case <-callCtx.Done():
					t.Fatal("MCP version registration did not reach the daemon")
				}
			}
			tools, err := session.ListTools(callCtx, nil)
			if err != nil || len(tools.Tools) != 27 {
				t.Fatalf("command did not start the MCP tools: %v, %v", tools, err)
			}
			for _, tool := range tools.Tools {
				if tool.Name == "send_key" {
					var schema []byte
					if schema, err = json.Marshal(tool.InputSchema); err != nil || bytes.Contains(schema, []byte("wait_for")) != signal {
						t.Fatalf("configured vision schema is wrong: %s, %v", schema, err)
					}
				}
			}
			var result *mcp.CallToolResult
			if result, err = session.CallTool(callCtx, &mcp.CallToolParams{Name: "get_device_info"}); err != nil || result == nil || result.IsError {
				t.Fatalf("configured API call failed: %+v, %v", result, err)
			}
			if signal {
				cancel()
			} else if err := session.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case code := <-done:
				if code != 0 || stdout.Len() != 0 || strings.Contains(stderr.String(), "a+;å% secret") {
					t.Fatalf("SDK command exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
				}
			case <-callCtx.Done():
				t.Fatal("MCP command failed to stop")
			}
			if !signal {
				select {
				case err := <-registrationClosed:
					if !errors.Is(err, io.EOF) {
						t.Fatalf("expected registration socket to close at MCP disconnect, got %v", err)
					}
				case <-callCtx.Done():
					t.Fatal("MCP disconnect left its registration socket open")
				}
			}
		})
	}
}

func TestMCPRegistrationRetryDelays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := []struct {
			after time.Duration
			err   error
		}{
			{0, io.EOF},
			{time.Second, apiwire.ErrUnknownMethod},
			{31 * time.Second, apiwire.ErrUnauthorized},
			{61 * time.Second, apiwire.ErrInvalidParams},
		}
		start, index := time.Now(), 0
		registerMCP(t.Context(), unitCaller(func(context.Context, string, any, any) error {
			if index == len(attempts) {
				t.Fatal("registration retried invalid parameters")
			}
			attempt := attempts[index]
			index++
			if elapsed := time.Since(start); elapsed != attempt.after {
				t.Fatalf("attempt %d after %v, want %v", index, elapsed, attempt.after)
			}
			return attempt.err
		}), "test", "", "")
		if index != len(attempts) {
			t.Fatalf("registration stopped after %d attempts, want %d", index, len(attempts))
		}
	})
}

func TestCommandMCPRegistrationFillsMissingHostInfo(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	registered := make(chan json.RawMessage, 3)
	closed := make(chan error, 3)
	fake := sdkNewAPI(t, func(conn net.Conn, request apiwire.Request) sdkReply {
		if request.Method != "register_mcp" {
			t.Errorf("unexpected API method %q", request.Method)
			return sdkReply{code: apiwire.ErrUnknownMethod}
		}
		registered <- request.Params
		var data [1]byte
		_, err := conn.Read(data[:])
		closed <- err
		return sdkReply{}
	})
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"-api", fake.listener.Addr().String()}, serverTransport, io.Discard, io.Discard)
	}()
	conn, err := clientTransport.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	for index, step := range []struct {
		method                string
		info                  *mcp.Implementation
		wantName, wantVersion string
		conflict              bool
	}{
		{method: "server/discover"},
		{method: "tools/list", info: &mcp.Implementation{Name: "first-editor"}, wantName: "first-editor"},
		{method: "tools/list", info: &mcp.Implementation{Name: "other-editor", Version: "3.14.2"}, conflict: true},
		{method: "tools/list", info: &mcp.Implementation{Name: "first-editor", Version: "4.2.0"}, wantName: "first-editor", wantVersion: "4.2.0"},
	} {
		meta := map[string]any{
			mcp.MetaKeyProtocolVersion:    "2026-07-28",
			mcp.MetaKeyClientCapabilities: map[string]any{},
		}
		if step.info != nil {
			meta[mcp.MetaKeyClientInfo] = step.info
		}
		params, err := json.Marshal(map[string]any{"_meta": meta})
		if err != nil {
			t.Fatal(err)
		}
		id, _ := jsonrpc.MakeID(float64(index + 1))
		if err := callMCPFixture(ctx, conn, &jsonrpc.Request{ID: id, Method: step.method, Params: params}); err != nil {
			t.Fatalf("%s: %v", step.method, err)
		}
		if step.conflict {
			continue
		}
		if index > 0 {
			select {
			case err := <-closed:
				if !errors.Is(err, io.EOF) {
					t.Fatalf("previous registration socket returned %v, want EOF", err)
				}
			case <-ctx.Done():
				t.Fatal("late host details left the previous registration open")
			}
		}
		select {
		case raw := <-registered:
			var report apiwire.MCPClient
			if err := json.Unmarshal(raw, &report); err != nil || report.ClientName != step.wantName || report.ClientVersion != step.wantVersion {
				t.Fatalf("registration = %s (%v), want host %q version %q", raw, err, step.wantName, step.wantVersion)
			}
		case <-ctx.Done():
			t.Fatalf("missing registration for host %q version %q", step.wantName, step.wantVersion)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("MCP command exit %d", code)
		}
	case <-ctx.Done():
		t.Fatal("MCP command failed to stop after replacing registration")
	}
}
