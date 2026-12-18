package main

import (
	"reflect"
	"strings"
	"testing"
)

func auditOne(t *testing.T, srv Server, rules Rules) ServerAudit {
	t.Helper()
	if srv.Client == "" {
		srv.Client = "test"
	}
	res := ScanResult{Servers: []Server{srv}}
	audits := Audit(res, rules)
	if len(audits) != 1 {
		t.Fatalf("audits = %v", audits)
	}
	return audits[0]
}

func TestEmbeddedRulesShape(t *testing.T) {
	rules, err := LoadRules("")
	if err != nil {
		t.Fatalf("embedded rules: %v", err)
	}
	if len(rules.Servers) < 10 {
		t.Fatalf("builtin server rules = %d, want >= 10", len(rules.Servers))
	}
	known := map[string]bool{}
	for _, c := range KnownCapabilities {
		known[c] = true
	}
	seen := map[string]bool{}
	for _, r := range rules.Servers {
		if strings.TrimSpace(r.Match) == "" {
			t.Fatalf("empty server match in %+v", r)
		}
		if len(r.Capabilities) == 0 {
			t.Fatalf("rule %q has no capabilities", r.Match)
		}
		for _, cap := range r.Capabilities {
			if !known[cap] {
				t.Fatalf("rule %q uses unknown capability %q", r.Match, cap)
			}
		}
		seen[r.Match] = true
	}
	if !seen["@modelcontextprotocol/server-filesystem"] {
		t.Fatalf("missing filesystem rule; have %v", seen)
	}
	if len(rules.Tools) == 0 {
		t.Fatal("no tool rules in embedded rules")
	}
}

func TestClassifyByServerRule(t *testing.T) {
	rules, err := LoadRules("")
	if err != nil {
		t.Fatal(err)
	}
	got := auditOne(t, Server{
		Name:    "fs",
		Command: "npx",
		Args:    []string{"-y", "@modelcontextprotocol/server-filesystem", "D:/work"},
	}, rules)
	if !containsAll(got.Capabilities, CapFSRead, CapFSWrite) {
		t.Fatalf("caps = %v", got.Capabilities)
	}
	if got.Risk != RiskMedium {
		t.Fatalf("risk = %q, want medium", got.Risk)
	}
	if src := evidenceSource(got, CapFSWrite); src != EvidenceRuleServer {
		t.Fatalf("fs.write evidence = %q, want %q", src, EvidenceRuleServer)
	}
}

func TestClassifyByNameHeuristic(t *testing.T) {
	rules, err := LoadRules("")
	if err != nil {
		t.Fatal(err)
	}
	got := auditOne(t, Server{Name: "weird-shell-runner", Command: "weird-bin"}, rules)
	if !containsAll(got.Capabilities, CapShell) {
		t.Fatalf("caps = %v", got.Capabilities)
	}
	if src := evidenceSource(got, CapShell); src != EvidenceName {
		t.Fatalf("shell evidence = %q, want %q", src, EvidenceName)
	}
	if got.Risk != RiskHigh {
		t.Fatalf("risk = %q, want high", got.Risk)
	}
}

func TestClassifyUnknownStaysUnknown(t *testing.T) {
	rules, err := LoadRules("")
	if err != nil {
		t.Fatal(err)
	}
	got := auditOne(t, Server{Name: "acme-mystery", Command: "mystery-bin", Args: []string{"--serve"}}, rules)
	if len(got.Capabilities) != 0 {
		t.Fatalf("unknown server got capabilities %v", got.Capabilities)
	}
	if got.Risk != RiskUnknown {
		t.Fatalf("risk = %q, want unknown", got.Risk)
	}
	if len(got.Tools) != 0 {
		t.Fatalf("tools = %v", got.Tools)
	}
}

func TestClassifyToolRulesAndUnknownTools(t *testing.T) {
	rules, err := LoadRules("")
	if err != nil {
		t.Fatal(err)
	}
	got := auditOne(t, Server{
		Name:       "acme-mystery",
		Command:    "mystery-bin",
		Tools:      []string{"read_file", "zorp_tool"},
		ToolSource: ToolSourceCache,
	}, rules)
	if !containsAll(got.Capabilities, CapFSRead) {
		t.Fatalf("caps = %v", got.Capabilities)
	}
	hits := map[string]ToolHit{}
	for _, h := range got.Tools {
		hits[h.Name] = h
	}
	if hits["read_file"].Source != ToolHitRule {
		t.Fatalf("read_file hit = %+v", hits["read_file"])
	}
	if hits["zorp_tool"].Source != ToolHitUnknown || len(hits["zorp_tool"].Capabilities) != 0 {
		t.Fatalf("zorp_tool hit = %+v", hits["zorp_tool"])
	}
	if got.Risk != RiskLow {
		t.Fatalf("risk = %q, want low", got.Risk)
	}
}

func TestRiskLevels(t *testing.T) {
	cases := []struct {
		caps []string
		want string
	}{
		{nil, RiskUnknown},
		{[]string{CapFSRead}, RiskLow},
		{[]string{CapFSRead, CapFSWrite}, RiskMedium},
		{[]string{CapNetwork}, RiskMedium},
		{[]string{CapShell}, RiskHigh},
		{[]string{CapSecrets}, RiskHigh},
		{[]string{CapDestructive}, RiskHigh},
		{[]string{CapFSRead, CapDestructive}, RiskHigh},
	}
	for _, tc := range cases {
		if got := riskOf(tc.caps); got != tc.want {
			t.Fatalf("riskOf(%v) = %q, want %q", tc.caps, got, tc.want)
		}
	}
}

func TestCustomRulesFile(t *testing.T) {
	rules, err := LoadRules("testdata/rules_clean.json")
	if err != nil {
		t.Fatalf("custom rules: %v", err)
	}
	res := Scan(fixtureEnv("testdata/home_clean", "testdata/home_clean/AppData/Roaming", "testdata/home_clean"))
	audits := Audit(res, rules)
	if len(audits) != 1 {
		t.Fatalf("audits = %+v", audits)
	}
	got := audits[0]
	if !reflect.DeepEqual(got.Capabilities, []string{CapFSRead}) {
		t.Fatalf("caps = %v", got.Capabilities)
	}
	if got.Risk != RiskLow {
		t.Fatalf("risk = %q", got.Risk)
	}
}

func TestLoadRulesRejectsBadInput(t *testing.T) {
	if _, err := LoadRules("testdata/no-such-rules.json"); err == nil {
		t.Fatal("expected error for missing rules file")
	}
	if _, err := LoadRules("testdata/broken/claude.json"); err == nil {
		t.Fatal("expected error for malformed rules file")
	}
}

func TestAuditDeterministicAndNoSecrets(t *testing.T) {
	rules, err := LoadRules("")
	if err != nil {
		t.Fatal(err)
	}
	res := Scan(fixtureEnv("testdata/home", "testdata/appdata", "testdata/project"))
	a := Audit(res, rules)
	b := Audit(res, rules)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("audit output not deterministic")
	}
}

func evidenceSource(a ServerAudit, capability string) string {
	for _, e := range a.Evidence {
		if e.Capability == capability {
			return e.Source
		}
	}
	return ""
}

func containsAll(have []string, want ...string) bool {
	set := map[string]bool{}
	for _, h := range have {
		set[h] = true
	}
	for _, w := range want {
		if !set[w] {
			return false
		}
	}
	return true
}
