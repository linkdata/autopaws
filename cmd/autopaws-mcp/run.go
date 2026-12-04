package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/linkdata/autopaws/apiclient"
	"github.com/linkdata/autopaws/apiwire"
	"github.com/linkdata/autopaws/internal/buildversion"
	"github.com/linkdata/autopaws/internal/config"
	"github.com/linkdata/autopaws/internal/token"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Release builds set this through -ldflags=-X=main.version=VERSION.
var version = "devel"

type mcpOptions struct {
	APIAddress     string
	CaptureLogDir  string
	PostInputDelay time.Duration
	Version        string
	Logger         *slog.Logger
	Vision         *visionClient
}

func run(ctx context.Context, args []string, transport mcp.Transport, stdout, stderr io.Writer) int {
	var cfg config.MCP
	var err error
	if cfg, err = config.ParseMCP(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			config.WriteMCPUsage(stdout)
			return 0
		}
		fmt.Fprintln(stderr, err)
		if errors.Is(err, config.ErrUsage) {
			config.WriteMCPUsage(stderr)
		}
		return 2
	}
	options := mcpOptions{Version: buildversion.Current(version), APIAddress: cfg.API, CaptureLogDir: cfg.CaptureLog, PostInputDelay: time.Duration(cfg.PostInputDelayMS) * time.Millisecond}
	if err := validateAPIAddress(options.APIAddress); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if ctx.Err() != nil {
		return 0
	}
	var secret string
	secret, err = token.Resolve(cfg.Token, cfg.TokenFile)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	options.Logger = slog.New(slog.NewTextHandler(stderr, nil))
	vision := visionConfig{API: cfg.VisionAPI, Model: cfg.VisionModel, MaxWidth: cfg.VisionMaxWidth, RequestJSON: cfg.VisionRequestJSON}
	vision.Token, err = token.ReadFile(cfg.VisionTokenFile)
	if err != nil {
		fmt.Fprintln(stderr, "vision token:", err)
		return 1
	}
	options.Vision, err = newVisionClient(vision)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	client := apiclient.NewWithToken(options.APIAddress, secret)
	server := newServer(ctx, options, client)
	registrationCtx, stopRegistration := context.WithCancel(ctx)
	var registrationMu sync.Mutex
	var registrationDone <-chan struct{}
	var stopCurrent context.CancelFunc
	var clientName, clientVersion string
	// Legacy initialization and stateless discovery both pass through the receiving handler.
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
			result, err := next(ctx, method, request)
			if err != nil {
				return result, err
			}
			peer, ok := request.(interface {
				ProtocolVersion() string
				ClientInfo() *mcp.Implementation
			})
			if !ok || peer.ProtocolVersion() == "" {
				return result, nil
			}
			name, appVersion := registrationClientInfo(peer.ClientInfo())
			registrationMu.Lock()
			defer registrationMu.Unlock()
			if (clientName != "" && name != "" && clientName != name) ||
				(clientVersion != "" && appVersion != "" && clientVersion != appVersion) {
				return result, nil
			}
			name, appVersion = cmp.Or(clientName, name), cmp.Or(clientVersion, appVersion)
			if registrationDone != nil && name == clientName && appVersion == clientVersion {
				return result, nil
			}
			clientName, clientVersion = name, appVersion
			previousDone, stopPrevious := registrationDone, stopCurrent
			currentCtx, cancelCurrent := context.WithCancel(registrationCtx)
			currentDone := make(chan struct{})
			registrationDone, stopCurrent = currentDone, cancelCurrent
			go func() {
				defer close(currentDone)
				defer cancelCurrent()
				// Drain the old connection before dialing again without delaying the MCP response.
				if previousDone != nil {
					stopPrevious()
					<-previousDone
				}
				registerMCP(currentCtx, client, options.Version, name, appVersion)
			}()
			return result, nil
		}
	})
	err = server.Run(ctx, transport)
	stopRegistration()
	if registrationDone != nil {
		<-registrationDone
	}
	if err != nil {
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			return 0
		}
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func registrationClientInfo(info *mcp.Implementation) (name, version string) {
	if info == nil {
		return "", ""
	}
	if len(info.Name) <= apiwire.MaxMCPClientLabelLength {
		name = strings.TrimSpace(info.Name)
	}
	if len(info.Version) <= apiwire.MaxMCPClientLabelLength {
		version = strings.TrimSpace(info.Version)
	}
	return name, version
}

func registerMCP(ctx context.Context, client apiCaller, version, clientName, clientVersion string) {
	params := struct {
		Version       string `json:"version"`
		Path          string `json:"path,omitempty"`
		ClientName    string `json:"client_name,omitempty"`
		ClientVersion string `json:"client_version,omitempty"`
	}{Version: version, ClientName: clientName, ClientVersion: clientVersion}
	if path, err := os.Executable(); err == nil {
		params.Path = path
	}
	for ctx.Err() == nil {
		err := client.Call(ctx, "register_mcp", params, nil)
		delay := time.Second
		switch {
		case errors.Is(err, apiwire.ErrInvalidParams):
			return
		case errors.Is(err, apiwire.ErrUnknownMethod), errors.Is(err, apiwire.ErrUnauthorized):
			delay = 30 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func validateAPIAddress(address string) error {
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("-api: %w", err)
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return errors.New("-api: expected a numeric port in 1..65535")
	}
	return nil
}
