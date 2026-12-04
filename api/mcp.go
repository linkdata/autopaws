//go:build (linux || darwin || windows) && (amd64 || arm64)

package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/linkdata/autopaws/apiwire"
)

const (
	maxMCPVersionLength = 128
	maxMCPPathLength    = 128 << 10 // Fits extended Windows paths encoded in UTF-8.
)

// WatchMCPClients reports one identity per registered TCP connection, sorted
// by version, path, and address. The channel closes when the snapshot changes.
func (server *Server) WatchMCPClients() ([]apiwire.MCPClient, <-chan struct{}) {
	server.mu.Lock()
	clients, changed := slices.Clone(server.mcpClients), server.mcpClientsChanged
	server.mu.Unlock()
	slices.SortFunc(clients, func(a, b apiwire.MCPClient) int {
		return cmp.Or(cmp.Compare(a.Version, b.Version), cmp.Compare(a.Path, b.Path), cmp.Compare(a.Address, b.Address))
	})
	return clients, changed
}

func (server *Server) registerMCP(ctx context.Context, data json.RawMessage, address string) error {
	var request struct {
		Version       string `json:"version"`
		Path          string `json:"path"`
		ClientName    string `json:"client_name"`
		ClientVersion string `json:"client_version"`
	}
	if err := params(data, &request); err != nil {
		return err
	}
	version := strings.TrimSpace(request.Version)
	if version == "" || len(request.Version) > maxMCPVersionLength {
		return fmt.Errorf("%w: version must be 1 through %d bytes", apiwire.ErrInvalidParams, maxMCPVersionLength)
	}
	if len(request.Path) > maxMCPPathLength {
		return fmt.Errorf("%w: path must be at most %d bytes", apiwire.ErrInvalidParams, maxMCPPathLength)
	}
	client := apiwire.MCPClient{
		Version: version, Path: request.Path, Address: address,
		ClientName: mcpClientLabel(request.ClientName), ClientVersion: mcpClientLabel(request.ClientVersion),
	}
	server.mu.Lock()
	if err := ctx.Err(); err != nil {
		server.mu.Unlock()
		return err
	}
	server.mcpClients = append(server.mcpClients, client)
	server.notifyMCPClientsLocked()
	server.mu.Unlock()

	<-ctx.Done()

	server.mu.Lock()
	index := slices.Index(server.mcpClients, client)
	server.mcpClients = slices.Delete(server.mcpClients, index, index+1)
	server.notifyMCPClientsLocked()
	server.mu.Unlock()
	return ctx.Err()
}

func mcpClientLabel(value string) string {
	if len(value) > apiwire.MaxMCPClientLabelLength {
		return ""
	}
	return strings.TrimSpace(value)
}

func (server *Server) notifyMCPClientsLocked() {
	close(server.mcpClientsChanged)
	server.mcpClientsChanged = make(chan struct{})
}
