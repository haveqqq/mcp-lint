package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// fixtureEnv mirrors what `--root testdata/...` builds for the fake trees.
func fixtureEnv(home, appdata, project string) Env {
	return Env{Home: home, AppData: appdata, Cwd: project}
}

func findClient(t *testing.T, res ScanResult, client, pathSuffix string) ClientResult {
	t.Helper()
	for _, c := range res.Clients {
		if c.Client != client {
			continue
		}
		if pathSuffix == "" || strings.HasSuffix(filepath.ToSlash(c.Path), pathSuffix) {
			return c
		}
	}
	t.Fatalf("client %q path~%q not in result: %+v", client, pathSuffix, res.Clients)
	return ClientResult{}
}

func serverByName(t *testing.T, res ScanResult, client, name string) Server {
	t.Helper()
	for _, s := range res.Servers {
		if s.Client == client && s.Name == name {
			return s
		}
	}
	t.Fatalf("server %s/%s not found", client, name)
	return Server{}
}

func clientStatus(t *testing.T, res ScanResult, client, pathSuffix string) string {
	t.Helper()
	return findClient(t, res, client, pathSuffix).Status
}

func TestScanFixtureTree(t *testing.T) {
	res := Scan(fixtureEnv("testdata/home", "testdata/appdata", "testdata/project"))

	// 1. ~/.claude.json (global + per-project mcpServers)
	c := findClient(t, res, "claude", ".claude.json")
	if c.Status != StatusOK {
		t.Fatalf("claude status = %q err=%q", c.Status, c.Error)
	}
	if got := serverByName(t, res, "claude", "cua-driver"); got.Command == "" || got.Transport != "stdio" {
		t.Fatalf("cua-driver = %+v", got)
	}
	proj := serverByName(t, res, "claude", "proj-fs")
	if !strings.Contains(proj.Source, "projects") {
		t.Fatalf("proj-fs source = %q, want projects.*", proj.Source)
	}
	if strings.Join(proj.EnvKeys, ",") != "PROJ_TOKEN" {
		t.Fatalf("proj-fs envKeys = %v", proj.EnvKeys)
	}
	if len(proj.Args) == 0 || !strings.Contains(strings.Join(proj.Args, " "), "@modelcontextprotocol/server-filesystem") {
		t.Fatalf("proj-fs args = %v", proj.Args)
	}

	// 2. ~/.claude/settings.json (mcpServers + disabledMcpServers)
	cs := findClient(t, res, "claude", ".claude/settings.json")
	if cs.Status != StatusOK {
		t.Fatalf("claude settings status = %q err=%q", cs.Status, cs.Error)
	}
	if got := serverByName(t, res, "claude", "chrome-devtools"); got.Disabled {
		t.Fatalf("chrome-devtools wrongly disabled: %+v", got)
	}
	if got := serverByName(t, res, "claude", "legacy-git"); !got.Disabled {
		t.Fatalf("legacy-git should be disabled: %+v", got)
	}

	// 3. ~/.cursor/mcp.json
	if got := clientStatus(t, res, "cursor", "mcp.json"); got != StatusOK {
		t.Fatalf("cursor status = %q", got)
	}
	cur := serverByName(t, res, "cursor", "fs")
	if strings.Join(cur.EnvKeys, ",") != "API_KEY" {
		t.Fatalf("cursor envKeys = %v", cur.EnvKeys)
	}

	// 4. VS Code user settings.json (JSONC) + mcp.json
	if got := clientStatus(t, res, "vscode", "User/settings.json"); got != StatusOK {
		t.Fatalf("vscode settings status = %q", got)
	}
	if got := serverByName(t, res, "vscode", "fetch"); got.Transport != "stdio" || got.Command != "uvx" {
		t.Fatalf("vscode fetch = %+v", got)
	}
	remote := serverByName(t, res, "vscode", "remote-docs")
	if remote.Transport != "sse" || remote.URL != "https://mcp.example.com/sse" {
		t.Fatalf("vscode remote-docs = %+v", remote)
	}
	if got := serverByName(t, res, "vscode", "git"); got.Command != "npx" {
		t.Fatalf("vscode git = %+v", got)
	}

	// 5. ~/.codex/config.toml
	if got := clientStatus(t, res, "codex", "config.toml"); got != StatusOK {
		t.Fatalf("codex status = %q", got)
	}
	repl := serverByName(t, res, "codex", "node_repl")
	wantEnv := []string{"CODEX_HOME", "NODE_REPL_NATIVE_PIPE_CONNECT_TIMEOUT_MS", "NODE_REPL_NODE_PATH"}
	if strings.Join(repl.EnvKeys, ",") != strings.Join(wantEnv, ",") {
		t.Fatalf("codex envKeys = %v, want %v (env_vars + [.env] keys, deduped)", repl.EnvKeys, wantEnv)
	}
	rd := serverByName(t, res, "codex", "remote_docs")
	if rd.URL != "https://mcp.example.com/sse" || rd.Command != "" {
		t.Fatalf("codex remote_docs = %+v", rd)
	}

	// 6. ~/.ccgui/config.json (providers[].settingsConfig.mcpServers + engine-level mcpServers)
	if got := clientStatus(t, res, "ccgui", "config.json"); got != StatusOK {
		t.Fatalf("ccgui status = %q", got)
	}
	cd := serverByName(t, res, "ccgui", "chrome-devtools")
	if !strings.Contains(cd.Source, "claude.providers") {
		t.Fatalf("ccgui source = %q", cd.Source)
	}
	if !cd.Disabled {
		t.Fatalf("ccgui chrome-devtools should be disabled: %+v", cd)
	}
	dbx := serverByName(t, res, "ccgui", "dbx")
	if strings.Join(dbx.EnvKeys, ",") != "DBX_PASSWORD" {
		t.Fatalf("ccgui dbx envKeys = %v", dbx.EnvKeys)
	}

	// 7. ~/.pi/agent/mcp.json + tool names from mcp-cache.json
	if got := clientStatus(t, res, "pi", "mcp.json"); got != StatusOK {
		t.Fatalf("pi status = %q", got)
	}
	pdbx := serverByName(t, res, "pi", "dbx")
	if pdbx.ToolSource != ToolSourceCache {
		t.Fatalf("pi dbx tool source = %q", pdbx.ToolSource)
	}
	if strings.Join(pdbx.Tools, ",") != "dbx_add_connection,dbx_execute_query" {
		t.Fatalf("pi dbx tools = %v", pdbx.Tools)
	}

	// 8. project-scoped configs
	if got := clientStatus(t, res, "claude-project", ".mcp.json"); got != StatusOK {
		t.Fatalf("claude-project status = %q", got)
	}
	if got := serverByName(t, res, "claude-project", "proj-memory"); got.Client != "claude-project" {
		t.Fatalf("proj-memory = %+v", got)
	}
	if got := clientStatus(t, res, "vscode-project", ".vscode/mcp.json"); got != StatusOK {
		t.Fatalf("vscode-project status = %q", got)
	}
	if got := serverByName(t, res, "vscode-project", "proj-fetch"); got.Command != "uvx" {
		t.Fatalf("proj-fetch = %+v", got)
	}
}

func TestScanMissingClientsAreNotErrors(t *testing.T) {
	res := Scan(fixtureEnv("testdata/definitely-missing", "testdata/definitely-missing", "testdata/definitely-missing"))
	for _, client := range []string{"claude", "cursor", "vscode", "codex", "ccgui", "pi"} {
		found := false
		for _, c := range res.Clients {
			if c.Client == client {
				found = true
				if c.Status != StatusNotFound {
					t.Fatalf("%s status = %q, want %q", client, c.Status, StatusNotFound)
				}
			}
		}
		if !found {
			t.Fatalf("%s missing from scan result entirely", client)
		}
	}
	if len(res.Servers) != 0 {
		t.Fatalf("servers from missing tree = %+v", res.Servers)
	}
}

func TestScanBrokenConfigsDegradeQuietly(t *testing.T) {
	res := Scan(fixtureEnv("testdata/home_broken", "testdata/home_broken/AppData/Roaming", "testdata/home_broken"))
	cases := []struct{ client, suffix string }{
		{"claude", ".claude.json"},
		{"cursor", "mcp.json"},
		{"vscode", "User/settings.json"},
		{"codex", "config.toml"},
		{"ccgui", "config.json"},
		{"pi", "agent/mcp.json"},
	}
	for _, tc := range cases {
		c := findClient(t, res, tc.client, tc.suffix)
		if c.Status != StatusParseError {
			t.Fatalf("%s %s status = %q err=%q, want %q", tc.client, tc.suffix, c.Status, c.Error, StatusParseError)
		}
		if c.Error == "" {
			t.Fatalf("%s parse_error without reason", tc.client)
		}
	}
	if len(res.Servers) != 0 {
		t.Fatalf("broken configs yielded servers: %+v", res.Servers)
	}
}

func TestScanEmptyConfigsReportNoSection(t *testing.T) {
	res := Scan(fixtureEnv("testdata/home_empty", "testdata/home_empty/AppData/Roaming", "testdata/home_empty"))
	cases := []struct{ client, suffix, want string }{
		{"claude", ".claude.json", StatusNoSection},
		{"claude", ".claude/settings.json", StatusNoSection},
		{"cursor", "mcp.json", StatusOK},
		{"vscode", "User/settings.json", StatusNoSection},
		{"vscode", "User/mcp.json", StatusOK},
		{"codex", "config.toml", StatusNoSection},
		{"pi", "agent/mcp.json", StatusOK},
	}
	for _, tc := range cases {
		if got := clientStatus(t, res, tc.client, tc.suffix); got != tc.want {
			t.Fatalf("%s %s status = %q, want %q", tc.client, tc.suffix, got, tc.want)
		}
	}
	if len(res.Servers) != 0 {
		t.Fatalf("empty configs yielded servers: %+v", res.Servers)
	}
}

// The whole point of the tool: env values never reach stdout/JSON.
func TestScanOutputNeverContainsEnvValues(t *testing.T) {
	res := Scan(fixtureEnv("testdata/home", "testdata/appdata", "testdata/project"))
	blob, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	text := string(blob)
	// Values that only exist inside fixture `env` objects.
	for _, secret := range []string{"cursor-secret-value", "pi-secret-value", "ccgui-secret-value"} {
		if strings.Contains(text, secret) {
			t.Fatalf("scan JSON leaked env value %q", secret)
		}
	}
	// Placeholder markers are secrets too.
	if i := strings.Index(text, "{{SECRET_"); i >= 0 {
		t.Fatalf("scan JSON contains placeholder secret near %q", text[i:i+20])
	}
	// Key names must survive, otherwise the report is useless.
	if !strings.Contains(text, "PROJ_TOKEN") || !strings.Contains(text, "API_KEY") {
		t.Fatalf("env key names missing from scan JSON")
	}
}

func TestScanIsDeterministic(t *testing.T) {
	env := fixtureEnv("testdata/home", "testdata/appdata", "testdata/project")
	a, _ := json.Marshal(Scan(env))
	b, _ := json.Marshal(Scan(env))
	if string(a) != string(b) {
		t.Fatal("scan output is not deterministic")
	}
}

// Same server declared by several providers of one config file collapses into
// one row with a declaration count (no double counting in risk totals).
func TestScanMergesIdenticalDeclarations(t *testing.T) {
	res := Scan(fixtureEnv("testdata/home_dup", "testdata/home_dup/AppData/Roaming", "testdata/home_dup"))
	if len(res.Servers) != 1 {
		t.Fatalf("servers = %+v, want 1 merged entry", res.Servers)
	}
	got := res.Servers[0]
	if got.Name != "chrome-devtools" || got.SourceCount != 1 {
		t.Fatalf("merged = %+v", got)
	}
	if !strings.Contains(got.Source, "claude.providers") {
		t.Fatalf("source = %q", got.Source)
	}
}
