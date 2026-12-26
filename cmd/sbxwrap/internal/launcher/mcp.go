package launcher

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"slices"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/netpolicy"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

// mcpServer is what `sbx mcp inspect --json` reports about a registered
// server, reduced to what deriving its network rule needs.
type mcpServer struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

func parseMcpServer(out []byte) (mcpServer, error) {
	var server mcpServer
	if err := json.Unmarshal(out, &server); err != nil {
		return mcpServer{}, fmt.Errorf("sbx mcp inspect: %w", err)
	}
	return server, nil
}

// mcpAllowHost derives the allow rule a sandbox needs to reach the server.
// The gateway inside the sandbox dials the server's URL through the proxy,
// which matches the host's loopback as localhost:<port> whichever literal
// the URL spells it with. A stdio server is run by sbx on the host and
// reached without a network rule.
func mcpAllowHost(server mcpServer) (string, error) {
	if server.Type != "remote" {
		return "", nil
	}
	if server.URL == "" {
		return "", errors.New("remote MCP server has no URL")
	}
	u, err := url.Parse(server.URL)
	if err != nil {
		return "", err
	}
	host := u.Hostname()
	if host == "" {
		return "", fmt.Errorf("%s: no host", server.URL)
	}
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		default:
			return "", fmt.Errorf("%s: no port", server.URL)
		}
	}
	if isHostLoopback(host) {
		host = "localhost"
	}
	return net.JoinHostPort(host, port), nil
}

func isHostLoopback(host string) bool {
	if host == "localhost" || host == "host.docker.internal" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func mcpAddArgv(name string, args []string) []string {
	return append([]string{"mcp", "add", name}, args...)
}

func mcpLoadArgv(sandbox, name string) []string {
	return []string{"mcp", "load", name, "--sandbox", sandbox}
}

// Mcp replaces this process with `sbx mcp ...` for the subcommands that
// take no sandbox (ls, rm, inspect, auth) and for sbx's own usage errors.
func Mcp(args []string) error {
	return execSbx(append([]string{"mcp"}, args...))
}

// McpAdd registers the server with sbx and then loads it into the sandbox.
// The add runs with this process's terminal: a remote server may start an
// OAuth flow that prompts and opens a browser.
func McpAdd(sandbox, name string, args []string) error {
	cmd := exec.Command("sbx", mcpAddArgv(name, args)...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("sbx mcp add %s: %w (already registered? load it with: sbxwrap mcp load %s)", name, err, name)
	}
	return McpLoad(sandbox, name)
}

// McpLoad allows the server's host for the sandbox and then attaches the
// server to its gateway. The rule goes first because the gateway connects
// as soon as the server is loaded, and a connection the proxy refuses
// would leave the server marked as failed.
func McpLoad(sandbox, name string) error {
	out, err := sbx.Output("mcp", "inspect", name, "--json")
	if err != nil {
		return err
	}
	server, err := parseMcpServer(out)
	if err != nil {
		return err
	}
	host, err := mcpAllowHost(server)
	if err != nil {
		return fmt.Errorf("mcp server %s: %w", name, err)
	}
	if host != "" {
		if err := allowOnce(sandbox, host); err != nil {
			return err
		}
	}
	return sbx.Run(mcpLoadArgv(sandbox, name)...)
}

// allowOnce adds host to the sandbox's allow rules unless one for it is
// already there, so loading the same server twice does not stack rules.
func allowOnce(sandbox, host string) error {
	rules, _, err := netpolicy.Rules(sandbox)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(rules, func(r netpolicy.Rule) bool { return !r.Deny() && r.Resource == host }) {
		fmt.Fprintf(os.Stderr, "sbxwrap mcp: %s is already allowed for %s\n", host, sandbox)
		return nil
	}
	if err := netpolicy.Allow(sandbox, []string{host}); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "sbxwrap mcp: allowed %s for %s\n", host, sandbox)
	return nil
}
