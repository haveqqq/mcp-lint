package main

import (
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func demoAudits(t *testing.T, res ScanResult) []ServerAudit {
	t.Helper()
	rules, err := LoadRules("")
	if err != nil {
		t.Fatal(err)
	}
	return Audit(res, rules)
}

func auditFor(t *testing.T, audits []ServerAudit, client, name string) ServerAudit {
	t.Helper()
	for _, a := range audits {
		if a.Client == client && a.Name == name {
			return a
		}
	}
	t.Fatalf("audit %s/%s not found", client, name)
	return ServerAudit{}
}

func capsSeen(audits []ServerAudit) map[string]int {
	seen := map[string]int{}
	for _, a := range audits {
		for _, c := range a.Capabilities {
			seen[c]++
		}
	}
	return seen
}

// Demo mode must exercise every capability class, including the cases that are
// otherwise impossible to show without a real machine.
func TestDemoScanCoversAllCapabilities(t *testing.T) {
	res := Scan(demoEnv())
	if !res.Demo {
		t.Fatal("demo scan not marked demo")
	}
	if len(res.Servers) < 6 {
		t.Fatalf("demo servers = %d, want >= 6", len(res.Servers))
	}
	for _, s := range res.Servers {
		if !strings.HasPrefix(strings.ToLower(filepath.ToSlash(s.ConfigPath)), "demo/home") {
			t.Fatalf("demo server %s/%s reads outside the demo tree: %s", s.Client, s.Name, s.ConfigPath)
		}
	}

	audits := demoAudits(t, res)
	seen := capsSeen(audits)
	for _, want := range KnownCapabilities {
		if seen[want] == 0 {
			t.Fatalf("demo data does not cover %q; have %v", want, seen)
		}
	}

	// one server both network and shell
	cd := auditFor(t, audits, "claude", "chrome-devtools")
	if !containsAll(cd.Capabilities, CapNetwork, CapShell) {
		t.Fatalf("chrome-devtools caps = %v, want network+shell", cd.Capabilities)
	}

	// filesystem server: fs.read + fs.write
	fsAudit := auditFor(t, audits, "claude", "filesystem")
	if !containsAll(fsAudit.Capabilities, CapFSRead, CapFSWrite) {
		t.Fatalf("filesystem caps = %v, want fs.read+fs.write", fsAudit.Capabilities)
	}

	// secrets server: env key names visible, values never read
	pgAudit := auditFor(t, audits, "cursor", "postgres")
	if !containsAll(pgAudit.Capabilities, CapNetwork, CapSecrets) {
		t.Fatalf("postgres caps = %v, want network+secrets", pgAudit.Capabilities)
	}
	pg := serverByName(t, res, "cursor", "postgres")
	if strings.Join(pg.EnvKeys, ",") != "DATABASE_URL,PGPASSWORD" {
		t.Fatalf("postgres envKeys = %v", pg.EnvKeys)
	}

	// destructive comes from tool names containing drop/truncate
	dbm := auditFor(t, audits, "pi", "db-maintenance")
	if !containsAll(dbm.Capabilities, CapDestructive) {
		t.Fatalf("db-maintenance caps = %v, want destructive", dbm.Capabilities)
	}
	hits := map[string]ToolHit{}
	for _, h := range dbm.Tools {
		hits[h.Name] = h
	}
	for _, tool := range []string{"drop_table", "truncate_table"} {
		if hits[tool].Source != ToolHitRule || !containsAll(hits[tool].Capabilities, CapDestructive) {
			t.Fatalf("%s hit = %+v, want destructive rule hit", tool, hits[tool])
		}
	}

	// one server whose tools are all unknown: no guessed capability
	mystery := auditFor(t, audits, "pi", "mystery-tools")
	if len(mystery.Capabilities) != 0 || mystery.Risk != RiskUnknown {
		t.Fatalf("mystery-tools = caps %v risk %q, want unknown", mystery.Capabilities, mystery.Risk)
	}
	if len(mystery.Tools) != 2 {
		t.Fatalf("mystery-tools tools = %+v", mystery.Tools)
	}
	for _, h := range mystery.Tools {
		if h.Source != ToolHitUnknown {
			t.Fatalf("mystery tool %q source = %q, want unknown", h.Name, h.Source)
		}
	}
}

func TestDemoNeverLeaksEnvValues(t *testing.T) {
	res := Scan(demoEnv())
	rules, err := LoadRules("")
	if err != nil {
		t.Fatal(err)
	}
	scanJSON, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	auditJSON, err := json.Marshal(Audit(res, rules))
	if err != nil {
		t.Fatal(err)
	}
	md := RenderMarkdown(res, Audit(res, rules))
	for _, blob := range []string{string(scanJSON), string(auditJSON), md} {
		if strings.Contains(blob, "demo-not-a-real-credential") {
			t.Fatal("demo output leaked the fixture env value")
		}
	}
	if !strings.Contains(string(scanJSON), "DATABASE_URL") || !strings.Contains(string(scanJSON), "PGPASSWORD") {
		t.Fatal("demo scan JSON must keep env key names")
	}
}

// --demo wins over --root; without --demo the real path logic is untouched.
func TestDemoModeIgnoresRootAndRealConfigs(t *testing.T) {
	want := Scan(demoEnv())
	for _, root := range []string{"", "testdata/home", "testdata/definitely-missing"} {
		if got := Scan(selectEnv(root, true)); got.Home != want.Home || len(got.Servers) != len(want.Servers) || !got.Demo {
			t.Fatalf("--demo with root %q differs from demoEnv(): %+v", root, got)
		}
	}

	missing := fixtureEnv("testdata/definitely-missing", "testdata/definitely-missing", "testdata/definitely-missing")
	real := Scan(missing)
	if real.Demo {
		t.Fatal("real scan marked demo")
	}
	if len(real.Servers) != 0 {
		t.Fatalf("real missing tree yielded servers: %+v", real.Servers)
	}
	for _, c := range real.Clients {
		if c.Status != StatusNotFound {
			t.Fatalf("%s status = %q, want not_found", c.Client, c.Status)
		}
	}
}

func TestDemoCLICommands(t *testing.T) {
	// scan --demo --json
	code, stdout, stderr := runCLI(t, "scan", "--demo", "--json")
	if code != 0 {
		t.Fatalf("scan --demo exit = %d; stderr=%q", code, stderr)
	}
	var res ScanResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("scan --demo --json: %v\n%s", err, stdout)
	}
	if !res.Demo || res.Home != "demo/home" || len(res.Servers) < 6 {
		t.Fatalf("demo scan = demo:%v home:%q servers:%d", res.Demo, res.Home, len(res.Servers))
	}

	// audit --demo --json
	code, stdout, stderr = runCLI(t, "audit", "--demo", "--json")
	if code != 0 {
		t.Fatalf("audit --demo exit = %d; stderr=%q", code, stderr)
	}
	var audits []ServerAudit
	if err := json.Unmarshal([]byte(stdout), &audits); err != nil {
		t.Fatalf("audit --demo --json: %v\n%s", err, stdout)
	}
	if len(audits) < 6 {
		t.Fatalf("demo audits = %d, want >= 6", len(audits))
	}
	for _, want := range KnownCapabilities {
		if capsSeen(audits)[want] == 0 {
			t.Fatalf("demo audit misses %q", want)
		}
	}

	// report --demo
	code, stdout, stderr = runCLI(t, "report", "--demo")
	if code != 0 {
		t.Fatalf("report --demo exit = %d; stderr=%q", code, stderr)
	}
	for _, want := range []string{"db-maintenance", "mystery-tools", "filesystem", "demo"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("demo report missing %q", want)
		}
	}

	// real mode on an empty tree still reports not_found, never demo data
	code, stdout, stderr = runCLI(t, "scan", "--json", "--root", "testdata/definitely-missing")
	if code != 0 {
		t.Fatalf("real scan exit = %d; stderr=%q", code, stderr)
	}
	var realScan ScanResult
	if err := json.Unmarshal([]byte(stdout), &realScan); err != nil {
		t.Fatal(err)
	}
	if realScan.Demo {
		t.Fatal("scan without --demo marked demo")
	}
	if len(realScan.Servers) != 0 {
		t.Fatalf("scan without --demo returned %d servers", len(realScan.Servers))
	}
	for _, c := range realScan.Clients {
		if c.Status != StatusNotFound {
			t.Fatalf("real empty tree: %s status = %q, want not_found", c.Client, c.Status)
		}
	}
}

func TestUIDemoAPIData(t *testing.T) {
	opts, ok := parseUIOptions([]string{"--demo"}, io.Discard)
	if !ok || !opts.Demo {
		t.Fatalf("ui --demo not parsed: %+v ok=%v", opts, ok)
	}
	rules, err := LoadRules(opts.Rules)
	if err != nil {
		t.Fatal(err)
	}
	h := newUIHandler(selectEnv(opts.Root, opts.Demo), rules)

	rr := doRequest(t, h, "GET", "/api/scan")
	if rr.Code != 200 {
		t.Fatalf("/api/scan status = %d", rr.Code)
	}
	var scan ScanResult
	if err := json.Unmarshal(rr.Body.Bytes(), &scan); err != nil {
		t.Fatal(err)
	}
	if !scan.Demo || len(scan.Servers) < 6 {
		t.Fatalf("ui demo scan = demo:%v servers:%d", scan.Demo, len(scan.Servers))
	}

	rr = doRequest(t, h, "GET", "/api/audit")
	if rr.Code != 200 {
		t.Fatalf("/api/audit status = %d", rr.Code)
	}
	var audits []ServerAudit
	if err := json.Unmarshal(rr.Body.Bytes(), &audits); err != nil {
		t.Fatal(err)
	}
	seen := capsSeen(audits)
	for _, want := range KnownCapabilities {
		if seen[want] == 0 {
			t.Fatalf("ui demo audit misses %q", want)
		}
	}

	// HTML must expose the demo banner hook (text comes from both i18n tables).
	if !strings.Contains(string(uiHTML), `id="demo-banner"`) {
		t.Fatal("ui.html missing demo banner")
	}
	if !strings.Contains(string(uiHTML), `.demo-banner[hidden]`) {
		t.Fatal("ui.html banner must obey the hidden attribute, otherwise it shows in real mode")
	}
	if !strings.Contains(string(uiHTML), `data-i18n="demo.badge"`) || !strings.Contains(string(uiHTML), `data-i18n="demo.hint"`) {
		t.Fatal("ui.html demo banner missing i18n hooks")
	}

	// A real-mode handler must not claim demo data.
	rr = doRequest(t, uiHandlerFor(t, "testdata/home", "testdata/appdata", "testdata/project"), "GET", "/api/scan")
	var realScan ScanResult
	if err := json.Unmarshal(rr.Body.Bytes(), &realScan); err != nil {
		t.Fatal(err)
	}
	if realScan.Demo {
		t.Fatal("real-mode /api/scan marked demo")
	}
}
