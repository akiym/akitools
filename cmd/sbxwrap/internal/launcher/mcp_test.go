package launcher

import (
	"slices"
	"testing"
)

func TestMcpAllowHost(t *testing.T) {
	tests := []struct {
		name    string
		server  mcpServer
		want    string
		wantErr bool
	}{
		{
			name:   "loopback IPv4 becomes localhost with the port",
			server: mcpServer{Type: "remote", URL: "http://127.0.0.1:9876/mcp"},
			want:   "localhost:9876",
		},
		{
			name:   "localhost keeps its port",
			server: mcpServer{Type: "remote", URL: "http://localhost:8744/mcp"},
			want:   "localhost:8744",
		},
		{
			name:   "IPv6 loopback becomes localhost",
			server: mcpServer{Type: "remote", URL: "http://[::1]:9876/mcp"},
			want:   "localhost:9876",
		},
		{
			name:   "host.docker.internal is the host's loopback seen from a sandbox",
			server: mcpServer{Type: "remote", URL: "http://host.docker.internal:9876/mcp"},
			want:   "localhost:9876",
		},
		{
			name:   "a public host keeps its name",
			server: mcpServer{Type: "remote", URL: "https://mcp.notion.com:8443/mcp"},
			want:   "mcp.notion.com:8443",
		},
		{
			name:   "https defaults to 443",
			server: mcpServer{Type: "remote", URL: "https://mcp.notion.com/mcp"},
			want:   "mcp.notion.com:443",
		},
		{
			name:   "http defaults to 80",
			server: mcpServer{Type: "remote", URL: "http://127.0.0.1/mcp"},
			want:   "localhost:80",
		},
		{
			name:   "a stdio server runs on the host and needs no rule",
			server: mcpServer{Type: "local", URL: ""},
			want:   "",
		},
		{
			name:    "a remote server without a URL is an error",
			server:  mcpServer{Type: "remote"},
			wantErr: true,
		},
		{
			name:    "an unparsable URL is an error",
			server:  mcpServer{Type: "remote", URL: "http://[::1"},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := mcpAllowHost(tt.server)
			if (err != nil) != tt.wantErr {
				t.Fatalf("mcpAllowHost() error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("mcpAllowHost() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseMcpServer(t *testing.T) {
	out := []byte(`{
  "name": "burp",
  "type": "remote",
  "url": "http://127.0.0.1:9876/mcp",
  "remote_transport": "streamable-http",
  "requires_oauth": false
}`)
	got, err := parseMcpServer(out)
	if err != nil {
		t.Fatal(err)
	}
	want := mcpServer{Type: "remote", URL: "http://127.0.0.1:9876/mcp"}
	if got != want {
		t.Errorf("parseMcpServer() = %+v, want %+v", got, want)
	}
	if _, err := parseMcpServer([]byte("not json")); err == nil {
		t.Error("parseMcpServer() on garbage = nil error, want an error")
	}
}

func TestMcpLoadArgv(t *testing.T) {
	want := []string{"mcp", "load", "burp", "--sandbox", "claude-1"}
	if got := mcpLoadArgv("claude-1", "burp"); !slices.Equal(got, want) {
		t.Errorf("mcpLoadArgv() = %v, want %v", got, want)
	}
}

func TestMcpAddArgv(t *testing.T) {
	want := []string{"mcp", "add", "burp", "--url", "http://127.0.0.1:9876/mcp"}
	if got := mcpAddArgv("burp", []string{"--url", "http://127.0.0.1:9876/mcp"}); !slices.Equal(got, want) {
		t.Errorf("mcpAddArgv() = %v, want %v", got, want)
	}
}
