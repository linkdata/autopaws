//go:build (linux || darwin || windows) && (amd64 || arm64)

package api

import (
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linkdata/autopaws/apiwire"
)

func TestMCPRegistrationFollowsAuthenticatedConnection(t *testing.T) {
	server, controller, _ := bareServer(t, Options{Token: "secret"})
	address, cancel := serveForTest(t, server, controller)
	assertClients := func(want ...apiwire.MCPClient) <-chan struct{} {
		t.Helper()
		clients, changed := server.WatchMCPClients()
		if !slices.Equal(clients, want) {
			t.Fatalf("registered clients = %+v, want %+v", clients, want)
		}
		return changed
	}
	changed := assertClients()
	awaitClients := func(want ...apiwire.MCPClient) {
		t.Helper()
		select {
		case <-changed:
		case <-time.After(3 * time.Second):
			t.Fatal("registration change did not notify watchers")
		}
		changed = assertClients(want...)
	}
	register := func(token, params string) *net.TCPConn {
		t.Helper()
		conn := dialTest(t, address)
		writeTest(t, conn, fmt.Sprintf("{\"method\":\"register_mcp\",\"token\":%q,\"params\":%s}\n", token, params))
		return conn
	}
	if response := replyTest(t, register("wrong", `{"version":"v0.9.2"}`)); response.Error != apiwire.ErrUnauthorized {
		t.Fatalf("unauthenticated registration: %+v", response)
	}
	for _, invalid := range []string{"", " ", strings.Repeat("a", maxMCPVersionLength+1), strings.Repeat(" ", maxMCPVersionLength) + "v"} {
		if response := replyTest(t, register("secret", fmt.Sprintf(`{"version":%q}`, invalid))); response.Error != apiwire.ErrInvalidParams {
			t.Fatalf("invalid registration: %+v", response)
		}
	}
	for _, invalid := range []string{
		`{"version":"v0.9.2","address":"192.0.2.1:9329"}`,
		fmt.Sprintf(`{"version":"v0.9.2","path":%q}`, strings.Repeat("a", maxMCPPathLength+1)),
	} {
		if response := replyTest(t, register("secret", invalid)); response.Error != apiwire.ErrInvalidParams {
			t.Fatalf("invalid identity registration: %+v", response)
		}
	}
	if assertClients() != changed {
		t.Fatal("rejected registration changed the client snapshot")
	}

	current := register("secret", `{"version":"v0.9.2"}`)
	currentClient := apiwire.MCPClient{Version: "v0.9.2", Address: current.LocalAddr().String()}
	awaitClients(currentClient)
	path := `\\?\C:\Program Files` + strings.Repeat(`\AutoPaws`, 600) + `\autopaws-mcp.exe `
	first := register("secret", fmt.Sprintf(`{"version":"v0.9.1","path":%q,"client_name":" Codex Desktop ","client_version":"0.171.0-alpha.13.2"}`, path))
	firstClient := apiwire.MCPClient{
		Version: "v0.9.1", Path: path, Address: first.LocalAddr().String(),
		ClientName: "Codex Desktop", ClientVersion: "0.171.0-alpha.13.2",
	}
	awaitClients(firstClient, currentClient)
	second := register("secret", fmt.Sprintf(`{"version":"v0.9.1","client_name":"Claude Desktop","client_version":%q}`, strings.Repeat("a", apiwire.MaxMCPClientLabelLength+1)))
	secondClient := apiwire.MCPClient{Version: "v0.9.1", Address: second.LocalAddr().String(), ClientName: "Claude Desktop"}
	awaitClients(secondClient, firstClient, currentClient)
	conn := dialTest(t, address)
	writeTest(t, conn, "{\"method\":\"ping\",\"token\":\"secret\"}\n")
	if response := replyTest(t, conn); !response.OK {
		t.Fatalf("registration blocked ordinary requests: %+v", response)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	awaitClients(secondClient, currentClient)
	cancel()
	server.Wait()
	awaitClients()
}
