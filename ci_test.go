package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestParseCapabilities(t *testing.T) {
	got, err := ParseCapabilities("fs.write, shell ,destructive")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{CapFSWrite, CapShell, CapDestructive}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
	if _, err := ParseCapabilities("fs.write,bogus"); err == nil {
		t.Fatal("expected error for unknown capability")
	}
	if got, err := ParseCapabilities(""); err != nil || len(got) != 0 {
		t.Fatalf("empty list: %v %v", got, err)
	}
}

func TestCheckGate(t *testing.T) {
	audits := []ServerAudit{
		{Client: "c", Name: "writer", Capabilities: []string{CapFSWrite}, Risk: RiskMedium},
		{Client: "c", Name: "reader", Capabilities: []string{CapFSRead}, Risk: RiskLow},
	}
	hits := CheckGate(audits, []string{CapFSWrite})
	if len(hits) != 1 || hits[0].Server != "writer" || hits[0].Capability != CapFSWrite {
		t.Fatalf("hits = %+v", hits)
	}
	if got := CheckGate(audits, []string{CapShell}); len(got) != 0 {
		t.Fatalf("unexpected hits %+v", got)
	}
}

func runCLI(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	code = run(args, &out, &errBuf)
	return code, out.String(), errBuf.String()
}

func TestCIFailsOnGateHit(t *testing.T) {
	code, stdout, stderr := runCLI(t, "ci", "--fail-on", "shell", "--root", "testdata/home")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, "shell") {
		t.Fatalf("stderr does not name the capability: %q", stderr)
	}
	if !strings.Contains(stderr, "cua-driver") {
		t.Fatalf("stderr does not name the server: %q", stderr)
	}
	_ = stdout
}

func TestCIPassesWhenGateNotHit(t *testing.T) {
	code, _, stderr := runCLI(t, "ci", "--fail-on", "fs.write,shell,destructive",
		"--rules", "testdata/rules_clean.json", "--root", "testdata/home_clean")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, stderr)
	}
}

func TestCIJSONHits(t *testing.T) {
	code, stdout, _ := runCLI(t, "ci", "--json", "--fail-on", "shell", "--root", "testdata/home")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	var payload struct {
		Hits []Hit `json:"hits"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("ci --json stdout is not JSON: %v\n%s", err, stdout)
	}
	if len(payload.Hits) == 0 {
		t.Fatalf("no hits in JSON: %s", stdout)
	}
}

func TestCIUnknownCapabilityIsUsageError(t *testing.T) {
	code, _, stderr := runCLI(t, "ci", "--fail-on", "fs.write,bogus", "--root", "testdata/home")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr, "bogus") {
		t.Fatalf("stderr should mention bogus: %q", stderr)
	}
}

func TestScanJSONOnBrokenTree(t *testing.T) {
	code, stdout, _ := runCLI(t, "scan", "--json", "--root", "testdata/home_broken")
	if code != 0 {
		t.Fatalf("exit = %d", code)
	}
	var res ScanResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("scan --json invalid JSON: %v\n%s", err, stdout)
	}
	if len(res.Clients) == 0 {
		t.Fatal("no clients in scan output")
	}
}

func TestAuditJSON(t *testing.T) {
	code, stdout, _ := runCLI(t, "audit", "--json", "--root", "testdata/home")
	if code != 0 {
		t.Fatalf("exit = %d", code)
	}
	var audits []ServerAudit
	if err := json.Unmarshal([]byte(stdout), &audits); err != nil {
		t.Fatalf("audit --json invalid JSON: %v\n%s", err, stdout)
	}
	if len(audits) == 0 {
		t.Fatal("no audits")
	}
}

func TestReportMarkdown(t *testing.T) {
	code, stdout, stderr := runCLI(t, "report", "--root", "testdata/home")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%q", code, stderr)
	}
	for _, want := range []string{"# mcp-lint", "| Client", "| cua-driver", "fs.read", "Evidence"} {
		if !strings.Contains(stdout, want) && !strings.Contains(strings.ToLower(stdout), strings.ToLower(want)) {
			t.Fatalf("report missing %q\n%s", want, stdout)
		}
	}
}

func TestReportWritesFile(t *testing.T) {
	path := t.TempDir() + "/report.md"
	code, stdout, stderr := runCLI(t, "report", "--out", path, "--root", "testdata/home")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%q", code, stderr)
	}
	if strings.Contains(stdout, "| Client") {
		t.Fatal("report printed to stdout despite --out")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "| Client") {
		t.Fatalf("file content missing table: %s", data)
	}
}

func TestCLINeverLeaksEnvValues(t *testing.T) {
	for _, args := range [][]string{
		{"scan", "--json", "--root", "testdata/home"},
		{"audit", "--json", "--root", "testdata/home"},
		{"report", "--root", "testdata/home"},
		{"scan", "--root", "testdata/home"},
		{"audit", "--root", "testdata/home"},
	} {
		_, stdout, stderr := runCLI(t, args...)
		for _, secret := range []string{"cursor-secret-value", "pi-secret-value", "ccgui-secret-value"} {
			if strings.Contains(stdout, secret) || strings.Contains(stderr, secret) {
				t.Fatalf("%v leaked %q", args, secret)
			}
		}
	}
}

func TestUnknownCommandIsUsageError(t *testing.T) {
	if code, _, _ := runCLI(t, "nope"); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
}
