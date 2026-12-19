package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Client result statuses.
const (
	StatusOK         = "ok"
	StatusNotFound   = "not_found"
	StatusParseError = "parse_error"
	StatusNoSection  = "no_mcp_section"
)

// ToolSourceCache means tool names came from a client's read-only MCP tool cache.
const ToolSourceCache = "cache"

// Env is the filesystem context used for discovery. Tests point it at fixtures.
// Demo marks --demo runs; FS, when non-nil, supplies configs from an embedded
// tree instead of the real disk.
type Env struct {
	Home    string `json:"home"`
	AppData string `json:"appData,omitempty"`
	Cwd     string `json:"cwd"`
	Demo    bool   `json:"-"`
	FS      fs.FS  `json:"-"`
}

// readConfig is the single read path for config and cache files, so demo mode
// can substitute the embedded tree without changing discovery.
func readConfig(env Env, p string) ([]byte, error) {
	if env.FS != nil {
		return fs.ReadFile(env.FS, filepath.ToSlash(p))
	}
	return os.ReadFile(p)
}

// DefaultEnv resolves the real machine paths.
func DefaultEnv() Env {
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	return Env{Home: home, AppData: os.Getenv("APPDATA"), Cwd: cwd}
}

// Server is one MCP server entry. Env values are never stored, only key names.
type Server struct {
	Client      string   `json:"client"`
	Name        string   `json:"name"`
	Transport   string   `json:"transport"`
	Command     string   `json:"command,omitempty"`
	URL         string   `json:"url,omitempty"`
	Args        []string `json:"args,omitempty"`
	EnvKeys     []string `json:"envKeys,omitempty"`
	Tools       []string `json:"tools,omitempty"`
	ToolSource  string   `json:"toolSource,omitempty"`
	Source      string   `json:"source,omitempty"`
	SourceCount int      `json:"sourceCount,omitempty"`
	ConfigPath  string   `json:"configPath"`
	Disabled    bool     `json:"disabled,omitempty"`
}

// ClientResult is the outcome of probing one config file.
type ClientResult struct {
	Client  string   `json:"client"`
	Path    string   `json:"path"`
	Status  string   `json:"status"`
	Error   string   `json:"error,omitempty"`
	Servers []Server `json:"servers,omitempty"`
}

// ScanResult is the whole scan. Demo is set for --demo so clients can label
// the data without guessing from paths.
type ScanResult struct {
	Home    string         `json:"home"`
	Cwd     string         `json:"cwd"`
	Demo    bool           `json:"demo,omitempty"`
	Clients []ClientResult `json:"clients"`
	Servers []Server       `json:"servers"`
	Notes   []string       `json:"notes,omitempty"`
}

type probe struct {
	client string
	path   string
	mode   string
}

const (
	modeClaudeJSON     = "claude-json"
	modeClaudeSettings = "claude-settings"
	modeMCPJSON        = "mcp-json"
	modeVSCodeSettings = "vscode-settings"
	modeVSCodeMCP      = "vscode-mcp"
	modeCodexTOML      = "codex-toml"
	modeCCGUI          = "ccgui"
)

// Scan probes every known config location and never fails: unreadable or broken
// files degrade to a status plus a reason.
func Scan(env Env) ScanResult {
	res := ScanResult{Home: env.Home, Cwd: env.Cwd, Demo: env.Demo}
	if env.Demo {
		res.Notes = append(res.Notes, "demo mode: bundled testdata/demo fixtures, real configs untouched")
	}

	probes := []probe{
		{"claude", filepath.Join(env.Home, ".claude.json"), modeClaudeJSON},
		{"claude", filepath.Join(env.Home, ".claude", "settings.json"), modeClaudeSettings},
		{"cursor", filepath.Join(env.Home, ".cursor", "mcp.json"), modeMCPJSON},
		{"codex", filepath.Join(env.Home, ".codex", "config.toml"), modeCodexTOML},
		{"ccgui", filepath.Join(env.Home, ".ccgui", "config.json"), modeCCGUI},
		{"pi", filepath.Join(env.Home, ".pi", "agent", "mcp.json"), modeMCPJSON},
		{"claude-project", filepath.Join(env.Cwd, ".mcp.json"), modeMCPJSON},
	}
	if p, ok := vscodePath(env, "settings.json"); ok {
		probes = append(probes, probe{"vscode", p, modeVSCodeSettings})
	} else {
		res.Clients = append(res.Clients, ClientResult{Client: "vscode", Path: p, Status: StatusNotFound, Error: "APPDATA not set"})
	}
	if p, ok := vscodePath(env, "mcp.json"); ok {
		probes = append(probes, probe{"vscode", p, modeVSCodeMCP})
	}
	probes = append(probes, probe{"vscode-project", filepath.Join(env.Cwd, ".vscode", "mcp.json"), modeVSCodeMCP})

	for _, pr := range probes {
		res.Clients = append(res.Clients, probeOne(pr, env))
	}

	attachCachedTools(&res, env)

	sort.SliceStable(res.Clients, func(i, j int) bool {
		if res.Clients[i].Client != res.Clients[j].Client {
			return res.Clients[i].Client < res.Clients[j].Client
		}
		return res.Clients[i].Path < res.Clients[j].Path
	})
	for _, c := range res.Clients {
		res.Servers = append(res.Servers, c.Servers...)
	}
	sort.SliceStable(res.Servers, func(i, j int) bool {
		a, b := res.Servers[i], res.Servers[j]
		if a.Client != b.Client {
			return a.Client < b.Client
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ConfigPath < b.ConfigPath
	})
	return res
}

func vscodePath(env Env, name string) (string, bool) {
	if env.AppData == "" {
		return "", false
	}
	return filepath.Join(env.AppData, "Code", "User", name), true
}

func probeOne(pr probe, env Env) ClientResult {
	out := ClientResult{Client: pr.client, Path: pr.path}
	data, err := readConfig(env, pr.path)
	if err != nil {
		out.Status = StatusNotFound
		if !os.IsNotExist(err) {
			out.Error = err.Error()
		}
		return out
	}

	var servers []Server
	var found bool
	switch pr.mode {
	case modeCodexTOML:
		root, err := parseTOML(data)
		if err != nil {
			return failure(out, "invalid TOML: %v", err)
		}
		servers, found = extractCodex(root)
	case modeCCGUI:
		root, err := readJSONMap(data)
		if err != nil {
			return failure(out, "invalid JSON: %v", err)
		}
		servers, found = extractCCGUI(root)
	case modeVSCodeSettings:
		root, err := readJSONMap(data)
		if err != nil {
			return failure(out, "invalid JSON(C): %v", err)
		}
		servers, found = extractVSCodeSettings(root)
	case modeVSCodeMCP:
		root, err := readJSONMap(data)
		if err != nil {
			return failure(out, "invalid JSON(C): %v", err)
		}
		servers, found = extractVSCodeMCP(root)
	case modeClaudeSettings:
		root, err := readJSONMap(data)
		if err != nil {
			return failure(out, "invalid JSON: %v", err)
		}
		disabled := stringSet(root["disabledMcpServers"])
		servers, found = extractFlatServers(root["mcpServers"], disabled, "")
	case modeClaudeJSON:
		root, err := readJSONMap(data)
		if err != nil {
			return failure(out, "invalid JSON: %v", err)
		}
		disabled := stringSet(root["disabledMcpServers"])
		servers, found = extractFlatServers(root["mcpServers"], disabled, "")
		if projects, ok := root["projects"].(map[string]any); ok {
			for _, name := range sortedKeys(projects) {
				pm, ok := projects[name].(map[string]any)
				if !ok {
					continue
				}
				extra, ok := extractFlatServers(pm["mcpServers"], nil, "projects."+name+".mcpServers")
				servers = append(servers, extra...)
				found = found || ok
			}
		}
	default: // modeMCPJSON
		root, err := readJSONMap(data)
		if err != nil {
			return failure(out, "invalid JSON: %v", err)
		}
		disabled := stringSet(root["disabledMcpServers"])
		servers, found = extractFlatServers(root["mcpServers"], disabled, "mcpServers")
	}

	if !found {
		out.Status = StatusNoSection
		return out
	}
	servers = mergeIdentical(servers)
	for i := range servers {
		servers[i].Client = pr.client
		servers[i].ConfigPath = pr.path
	}
	sort.SliceStable(servers, func(i, j int) bool { return servers[i].Name < servers[j].Name })
	out.Status = StatusOK
	out.Servers = servers
	return out
}

// mergeIdentical collapses the same server declared by several entries of one
// config file (e.g. CC GUI repeats mcpServers per model provider) and records
// how many declarations were merged, so one row does not overstate risk.
func mergeIdentical(in []Server) []Server {
	index := map[string]int{}
	out := make([]Server, 0, len(in))
	for _, s := range in {
		key := strings.Join([]string{
			s.Name, s.Transport, s.Command, s.URL,
			strings.Join(s.Args, "\x00"), strings.Join(s.EnvKeys, ","),
		}, "\x01")
		if i, ok := index[key]; ok {
			out[i].SourceCount++
			if out[i].Source == "" {
				out[i].Source = s.Source
			}
			continue
		}
		index[key] = len(out)
		out = append(out, s)
	}
	return out
}

func failure(out ClientResult, format string, a ...any) ClientResult {
	out.Status = StatusParseError
	out.Error = fmt.Sprintf(format, a...)
	return out
}

// attachCachedTools reads pi's MCP tool cache (names only, no descriptions).
func attachCachedTools(res *ScanResult, env Env) {
	cachePath := filepath.Join(env.Home, ".pi", "agent", "mcp-cache.json")
	data, err := readConfig(env, cachePath)
	if err != nil {
		return
	}
	root, err := readJSONMap(data)
	if err != nil {
		res.Notes = append(res.Notes, fmt.Sprintf("%s unreadable: %v", cachePath, err))
		return
	}
	servers, ok := root["servers"].(map[string]any)
	if !ok {
		return
	}
	tools := map[string][]string{}
	for name, raw := range servers {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		list, ok := entry["tools"].([]any)
		if !ok {
			continue
		}
		var names []string
		for _, item := range list {
			tm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if n, ok := tm["name"].(string); ok && n != "" {
				names = append(names, n)
			}
		}
		sort.Strings(names)
		tools[name] = names
	}
	for ci := range res.Clients {
		if res.Clients[ci].Client != "pi" {
			continue
		}
		for si := range res.Clients[ci].Servers {
			srv := &res.Clients[ci].Servers[si]
			if names, ok := tools[srv.Name]; ok {
				srv.Tools = names
				srv.ToolSource = ToolSourceCache
			}
		}
	}
}

// extractFlatServers handles the de-facto standard {"name": {config}} shape.
func extractFlatServers(raw any, disabled map[string]bool, source string) ([]Server, bool) {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, false
	}
	var out []Server
	for _, name := range sortedKeys(m) {
		cfg, ok := m[name].(map[string]any)
		if !ok {
			continue
		}
		s := serverFromConfig(name, cfg)
		if disabled[name] || boolField(cfg, "disabled") {
			s.Disabled = true
		}
		s.Source = source
		out = append(out, s)
	}
	return out, true
}

func extractVSCodeSettings(root map[string]any) ([]Server, bool) {
	if m, ok := root["mcp"].(map[string]any); ok {
		if servers, found := extractFlatServers(m["servers"], stringSet(m["disabled"]), "mcp.servers"); found {
			return servers, true
		}
	}
	return extractFlatServers(root["mcpServers"], nil, "mcpServers")
}

func extractVSCodeMCP(root map[string]any) ([]Server, bool) {
	if servers, found := extractFlatServers(root["servers"], nil, "servers"); found {
		return servers, true
	}
	return extractFlatServers(root["mcpServers"], nil, "mcpServers")
}

// extractCCGUI walks <engine>.providers.<id>.settingsConfig.mcpServers and
// <engine>.mcpServers of the CC GUI config.
func extractCCGUI(root map[string]any) ([]Server, bool) {
	var out []Server
	found := false
	for _, engine := range sortedKeys(root) {
		em, ok := root[engine].(map[string]any)
		if !ok {
			continue
		}
		if servers, ok := extractFlatServers(em["mcpServers"], nil, engine+".mcpServers"); ok {
			out = append(out, servers...)
			found = true
		}
		providers, ok := em["providers"].(map[string]any)
		if !ok {
			continue
		}
		for _, id := range sortedKeys(providers) {
			pm, ok := providers[id].(map[string]any)
			if !ok {
				continue
			}
			disabled := stringSet(pm["disabledMcpServers"])
			if sc, ok := pm["settingsConfig"].(map[string]any); ok {
				disabled = stringSet(sc["disabledMcpServers"])
				source := engine + ".providers." + id + ".settingsConfig"
				if servers, ok := extractFlatServers(sc["mcpServers"], disabled, source); ok {
					out = append(out, servers...)
					found = true
				}
				continue
			}
			source := engine + ".providers." + id + ".mcpServers"
			if servers, ok := extractFlatServers(pm["mcpServers"], disabled, source); ok {
				out = append(out, servers...)
				found = true
			}
		}
	}
	return out, found
}

func extractCodex(root map[string]any) ([]Server, bool) {
	return extractFlatServers(root["mcp_servers"], nil, "mcp_servers")
}

// serverFromConfig maps both JSON and TOML server entries to a Server.
func serverFromConfig(name string, cfg map[string]any) Server {
	s := Server{Name: name}
	if v, ok := cfg["command"].(string); ok {
		s.Command = v
	}
	if v, ok := cfg["url"].(string); ok {
		s.URL = v
	}
	s.Args = stringList(cfg["args"])
	s.EnvKeys = envKeyNames(cfg)
	s.Transport = transportOf(cfg, s)
	return s
}

func transportOf(cfg map[string]any, s Server) string {
	for _, key := range []string{"type", "transport"} {
		if v, ok := cfg[key].(string); ok && v != "" {
			switch strings.ToLower(v) {
			case "streamable-http", "http", "streamablehttp":
				return "http"
			case "sse":
				return "sse"
			case "stdio":
				return "stdio"
			}
			return strings.ToLower(v)
		}
	}
	if s.Command != "" {
		return "stdio"
	}
	if s.URL != "" {
		return "http"
	}
	return "unknown"
}

func envKeyNames(cfg map[string]any) []string {
	set := map[string]bool{}
	if m, ok := cfg["env"].(map[string]any); ok {
		for k := range m {
			set[k] = true
		}
	}
	for _, k := range stringList(cfg["env_vars"]) {
		set[k] = true
	}
	if len(set) == 0 {
		return nil
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func boolField(m map[string]any, key string) bool {
	v, _ := m[key].(bool)
	return v
}

func stringSet(raw any) map[string]bool {
	out := map[string]bool{}
	if raw == nil {
		return out
	}
	for _, s := range stringList(raw) {
		out[s] = true
	}
	return out
}

// stringList accepts []any (JSON), []string (TOML parser) or a scalar.
func stringList(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return append([]string(nil), v...)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		return []string{v}
	}
	return nil
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// readJSONMap parses JSON with JSONC tolerance (comments, trailing commas, BOM).
func readJSONMap(data []byte) (map[string]any, error) {
	cleaned := stripJSONC(stripBOM(data))
	var m map[string]any
	if err := json.Unmarshal(cleaned, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func stripBOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		return b[3:]
	}
	return b
}

// stripJSONC removes // and /* */ comments outside strings, then trailing commas.
func stripJSONC(b []byte) []byte {
	out := make([]byte, 0, len(b))
	inString := false
	escaped := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inString {
			out = append(out, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out = append(out, c)
			continue
		}
		if c == '/' && i+1 < len(b) {
			if b[i+1] == '/' {
				for i < len(b) && b[i] != '\n' {
					i++
				}
				if i < len(b) {
					out = append(out, b[i])
				}
				continue
			}
			if b[i+1] == '*' {
				i += 2
				for i+1 < len(b) && !(b[i] == '*' && b[i+1] == '/') {
					i++
				}
				i++
				out = append(out, ' ')
				continue
			}
		}
		out = append(out, c)
	}
	return stripTrailingCommas(out)
}

func stripTrailingCommas(b []byte) []byte {
	out := make([]byte, 0, len(b))
	inString := false
	escaped := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inString {
			out = append(out, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out = append(out, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(b) && (b[j] == ' ' || b[j] == '\t' || b[j] == '\n' || b[j] == '\r') {
				j++
			}
			if j < len(b) && (b[j] == '}' || b[j] == ']') {
				continue // drop trailing comma
			}
		}
		out = append(out, c)
	}
	return out
}
