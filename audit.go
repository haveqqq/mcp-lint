package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Capability classes used by audit/report/ci.
const (
	CapFSRead      = "fs.read"
	CapFSWrite     = "fs.write"
	CapShell       = "shell"
	CapNetwork     = "network"
	CapSecrets     = "secrets"
	CapDestructive = "destructive"
)

// KnownCapabilities is the closed vocabulary; rules files may not invent more.
var KnownCapabilities = []string{CapFSRead, CapFSWrite, CapShell, CapNetwork, CapSecrets, CapDestructive}

const (
	RiskHigh    = "high"
	RiskMedium  = "medium"
	RiskLow     = "low"
	RiskUnknown = "unknown"
)

// Evidence sources.
const (
	EvidenceRuleServer = "rule:server"
	EvidenceRuleTool   = "rule:tool"
	EvidenceName       = "name"
)

// Tool hit sources.
const (
	ToolHitRule    = "rule"
	ToolHitUnknown = "unknown"
)

//go:embed rules.json
var embeddedRules []byte

// RuleEntry maps a name pattern to capability classes.
type RuleEntry struct {
	Match        string   `json:"match"`
	Capabilities []string `json:"capabilities"`
	Note         string   `json:"note"`
}

// Rules is the audit rule set.
type Rules struct {
	Version int         `json:"version"`
	Source  string      `json:"-"`
	Servers []RuleEntry `json:"servers"`
	Tools   []RuleEntry `json:"tools"`
}

// LoadRules loads rules.json, or the embedded copy when path is empty.
func LoadRules(path string) (Rules, error) {
	var (
		data   []byte
		source string
		err    error
	)
	if path == "" {
		data, source = embeddedRules, "embedded rules.json"
	} else {
		data, err = os.ReadFile(path)
		if err != nil {
			return Rules{}, fmt.Errorf("read rules: %w", err)
		}
		source = path
	}
	var rules Rules
	if err := json.Unmarshal(stripBOM(data), &rules); err != nil {
		return Rules{}, fmt.Errorf("%s: invalid JSON: %w", source, err)
	}
	rules.Source = source
	if err := rules.validate(); err != nil {
		return Rules{}, fmt.Errorf("%s: %w", source, err)
	}
	return rules, nil
}

func (r Rules) validate() error {
	known := map[string]bool{}
	for _, c := range KnownCapabilities {
		known[c] = true
	}
	if len(r.Servers) == 0 && len(r.Tools) == 0 {
		return fmt.Errorf("rules file has no server or tool rules")
	}
	check := func(kind string, entries []RuleEntry) error {
		for _, e := range entries {
			if strings.TrimSpace(e.Match) == "" {
				return fmt.Errorf("%s rule with empty match", kind)
			}
			if len(e.Capabilities) == 0 {
				return fmt.Errorf("%s rule %q has no capabilities", kind, e.Match)
			}
			for _, c := range e.Capabilities {
				if !known[c] {
					return fmt.Errorf("%s rule %q uses unknown capability %q", kind, e.Match, c)
				}
			}
		}
		return nil
	}
	if err := check("server", r.Servers); err != nil {
		return err
	}
	return check("tool", r.Tools)
}

// Evidence explains one capability decision.
type Evidence struct {
	Capability string `json:"capability"`
	Source     string `json:"source"`
	Detail     string `json:"detail"`
}

// ToolHit is the audit outcome for a single tool name.
type ToolHit struct {
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities,omitempty"`
	Source       string   `json:"source"`
	Detail       string   `json:"detail,omitempty"`
}

// ServerAudit is the audit outcome for a single server.
type ServerAudit struct {
	Client       string     `json:"client"`
	Name         string     `json:"name"`
	Transport    string     `json:"transport,omitempty"`
	ConfigPath   string     `json:"configPath,omitempty"`
	Source       string     `json:"source,omitempty"`
	SourceCount  int        `json:"sourceCount,omitempty"`
	Disabled     bool       `json:"disabled,omitempty"`
	Risk         string     `json:"risk"`
	Capabilities []string   `json:"capabilities"`
	Evidence     []Evidence `json:"evidence,omitempty"`
	Tools        []ToolHit  `json:"tools,omitempty"`
	ToolSource   string     `json:"toolSource,omitempty"`
}

// Audit classifies every scanned server.
func Audit(res ScanResult, rules Rules) []ServerAudit {
	out := make([]ServerAudit, 0, len(res.Servers))
	for _, s := range res.Servers {
		out = append(out, classifyServer(s, rules))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Client != out[j].Client {
			return out[i].Client < out[j].Client
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ConfigPath < out[j].ConfigPath
	})
	return out
}

func classifyServer(s Server, rules Rules) ServerAudit {
	a := ServerAudit{
		Client:      s.Client,
		Name:        s.Name,
		Transport:   s.Transport,
		ConfigPath:  s.ConfigPath,
		Source:      s.Source,
		SourceCount: s.SourceCount,
		Disabled:    s.Disabled,
		ToolSource:  s.ToolSource,
	}
	caps := map[string]bool{}

	add := func(capability, source, detail string) {
		if caps[capability] {
			return
		}
		caps[capability] = true
		a.Evidence = append(a.Evidence, Evidence{Capability: capability, Source: source, Detail: detail})
	}

	candidates := serverCandidates(s)
	for _, rule := range rules.Servers {
		if cand, ok := matchAny(rule.Match, candidates); ok {
			for _, cap := range rule.Capabilities {
				add(cap, EvidenceRuleServer, fmt.Sprintf("%q matched %q", rule.Match, cand))
			}
		}
	}

	for _, tool := range s.Tools {
		var hitCaps []string
		var details []string
		for _, rule := range rules.Tools {
			if matchName(rule.Match, tool) {
				hitCaps = append(hitCaps, rule.Capabilities...)
				details = append(details, rule.Match)
			}
		}
		hit := ToolHit{Name: tool, Source: ToolHitUnknown}
		if len(hitCaps) > 0 {
			hit.Capabilities = sortedUnique(hitCaps)
			hit.Source = ToolHitRule
			hit.Detail = strings.Join(details, ", ")
			for _, cap := range hit.Capabilities {
				add(cap, EvidenceRuleTool, fmt.Sprintf("tool %q via rule %q", tool, hit.Detail))
			}
		}
		a.Tools = append(a.Tools, hit)
	}
	sort.SliceStable(a.Tools, func(i, j int) bool { return a.Tools[i].Name < a.Tools[j].Name })

	if len(caps) == 0 {
		for _, cap := range heuristics(s) {
			add(cap, EvidenceName, fmt.Sprintf("keyword for %s in server name/command/args", cap))
		}
	}

	a.Capabilities = make([]string, 0, len(caps))
	for c := range caps {
		a.Capabilities = append(a.Capabilities, c)
	}
	sort.Strings(a.Capabilities)
	a.Risk = riskOf(a.Capabilities)
	sort.SliceStable(a.Evidence, func(i, j int) bool {
		if a.Evidence[i].Capability != a.Evidence[j].Capability {
			return a.Evidence[i].Capability < a.Evidence[j].Capability
		}
		return a.Evidence[i].Detail < a.Evidence[j].Detail
	})
	return a
}

func serverCandidates(s Server) []string {
	cands := []string{strings.ToLower(s.Name)}
	if s.Command != "" {
		base := strings.ToLower(filepath.Base(strings.ReplaceAll(s.Command, "\\", "/")))
		cands = append(cands, strings.TrimSuffix(base, ".exe"))
	}
	for _, arg := range s.Args {
		cands = append(cands, strings.ToLower(arg))
	}
	if len(s.Args) > 0 {
		cands = append(cands, strings.ToLower(strings.Join(s.Args, " ")))
	}
	return cands
}

func matchAny(pattern string, candidates []string) (string, bool) {
	for _, cand := range candidates {
		if matchName(pattern, cand) {
			return cand, true
		}
	}
	return "", false
}

// matchName accepts a glob when the pattern contains '*', otherwise a
// case-insensitive substring match.
func matchName(pattern, name string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	if p == "" {
		return false
	}
	n := strings.ToLower(name)
	if strings.Contains(p, "*") {
		return globMatch(p, n)
	}
	return strings.Contains(n, p)
}

// globMatch supports '*' only.
func globMatch(pattern, s string) bool {
	pi, si := 0, 0
	star, mark := -1, 0
	for si < len(s) {
		if pi < len(pattern) && pattern[pi] == '*' {
			star = pi
			pi++
			mark = si
			continue
		}
		if pi < len(pattern) && pattern[pi] == s[si] {
			pi++
			si++
			continue
		}
		if star >= 0 {
			pi = star + 1
			mark++
			si = mark
			continue
		}
		return false
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

// riskOf: shell/secrets/destructive are high, network/fs.write medium,
// fs.read alone low, nothing matched unknown.
func riskOf(caps []string) string {
	if len(caps) == 0 {
		return RiskUnknown
	}
	high, medium, low := false, false, false
	for _, c := range caps {
		switch c {
		case CapShell, CapSecrets, CapDestructive:
			high = true
		case CapNetwork, CapFSWrite:
			medium = true
		case CapFSRead:
			low = true
		}
	}
	switch {
	case high:
		return RiskHigh
	case medium:
		return RiskMedium
	case low:
		return RiskLow
	}
	return RiskUnknown
}

// heuristics is the documented fallback when no rule matched: whole-token
// keyword matches only, so "keyboard" cannot become "secrets".
var heuristicKeywords = []struct {
	capability string
	keywords   []string
}{
	{CapFSRead, []string{"read", "readfile", "filesystem", "fs", "file", "files", "glob", "grep", "cat", "view", "open"}},
	{CapFSWrite, []string{"write", "writefile", "edit", "patch", "create", "mkdir", "move", "rename", "append", "upload", "save"}},
	{CapShell, []string{"shell", "exec", "execute", "command", "cmd", "bash", "terminal", "subprocess", "process", "repl", "docker", "kubectl", "git", "ssh"}},
	{CapNetwork, []string{"network", "http", "https", "url", "web", "browser", "fetch", "request", "api", "ws", "socket", "port", "remote", "proxy", "database", "sql", "db", "postgres", "mysql", "redis", "s3", "cloud"}},
	{CapSecrets, []string{"secret", "secrets", "token", "key", "keys", "credential", "credentials", "auth", "oauth", "password", "passwd", "vault", "1password", "env", "dotenv"}},
	{CapDestructive, []string{"delete", "remove", "rm", "drop", "truncate", "purge", "wipe", "kill", "shutdown", "reboot", "reset", "uninstall", "prune", "format", "overwrite"}},
}

func heuristics(s Server) []string {
	tokens := map[string]bool{}
	for _, cand := range serverCandidates(s) {
		for _, tok := range tokenize(cand) {
			tokens[tok] = true
		}
	}
	var out []string
	for _, group := range heuristicKeywords {
		for _, kw := range group.keywords {
			if tokens[kw] {
				out = append(out, group.capability)
				break
			}
		}
	}
	return out
}

// tokenize splits camelCase and non-alphanumeric separators into lowercase tokens.
func tokenize(s string) []string {
	var out []string
	var buf strings.Builder
	flush := func() {
		if buf.Len() > 0 {
			out = append(out, strings.ToLower(buf.String()))
			buf.Reset()
		}
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			if i > 0 && r >= 'A' && r <= 'Z' {
				flush()
			}
			buf.WriteRune(r)
		default:
			flush()
		}
	}
	flush()
	return out
}

func sortedUnique(items []string) []string {
	set := map[string]bool{}
	for _, s := range items {
		if s != "" {
			set[s] = true
		}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
