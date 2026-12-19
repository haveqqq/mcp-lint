package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the testable entry point. Exit codes: 0 ok, 1 ci gate hit, 2 usage error.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "scan":
		return cmdScan(args[1:], stdout, stderr)
	case "audit":
		return cmdAudit(args[1:], stdout, stderr)
	case "report":
		return cmdReport(args[1:], stdout, stderr)
	case "ci":
		return cmdCI(args[1:], stdout, stderr)
	case "ui":
		return cmdUI(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "mcp-lint: unknown command %q\n", args[0])
		usage(stderr)
		return 2
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `mcp-lint — 只读扫描本机 MCP 配置并归类能力

用法:
  mcp-lint scan    [--json] [--root DIR] [--demo]
  mcp-lint audit   [--json] [--rules FILE] [--root DIR] [--demo]
  mcp-lint report  [--out FILE] [--rules FILE] [--root DIR] [--demo]
  mcp-lint ci      [--fail-on fs.write,shell,destructive] [--json] [--rules FILE] [--root DIR]
  mcp-lint ui      [--port 8790] [--host 127.0.0.1] [--root DIR] [--rules FILE] [--demo]

--demo 使用内嵌 testdata/demo 固定配置（忽略 --root，不读本机真实配置）

退出码: 0 正常 / 1 ci 命中门禁 / 2 用法或规则文件错误
`)
}

// envFromRoot: --root points every client path at a fixture tree, including the
// Windows APPDATA sub-tree (<root>/AppData/Roaming), which keeps scans scriptable.
func envFromRoot(root string) Env {
	if root == "" {
		return DefaultEnv()
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}
	return Env{Home: abs, AppData: filepath.Join(abs, "AppData", "Roaming"), Cwd: abs}
}

// selectEnv picks --demo (embedded fixtures) over --root/real machine.
func selectEnv(root string, demo bool) Env {
	if demo {
		return demoEnv()
	}
	return envFromRoot(root)
}

func parseFlags(name string, args []string, stderr io.Writer, setup func(*flag.FlagSet)) (*flag.FlagSet, bool) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	setup(fs)
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(stderr, "mcp-lint %s: %v\n", name, err)
		return fs, false
	}
	return fs, true
}

func cmdScan(args []string, stdout, stderr io.Writer) int {
	var jsonOut *bool
	var root *string
	var demo *bool
	_, ok := parseFlags("scan", args, stderr, func(fs *flag.FlagSet) {
		jsonOut = fs.Bool("json", false, "emit JSON")
		root = fs.String("root", "", "scan a fake home tree instead of the real machine")
		demo = fs.Bool("demo", false, "use embedded demo fixtures instead of real configs")
	})
	if !ok {
		return 2
	}
	res := Scan(selectEnv(*root, *demo))
	if *jsonOut {
		return writeJSON(stdout, stderr, res)
	}
	printScan(stdout, res)
	return 0
}

func printScan(w io.Writer, res ScanResult) {
	fmt.Fprintf(w, "mcp-lint scan  home=%s  project=%s\n\n", res.Home, res.Cwd)
	found, missing, broken := 0, 0, 0
	for _, c := range res.Clients {
		switch c.Status {
		case StatusOK:
			found++
		case StatusNotFound:
			missing++
		case StatusParseError:
			broken++
		}
		fmt.Fprintf(w, "%s  %s  [%s]", c.Client, c.Path, c.Status)
		if c.Error != "" {
			fmt.Fprintf(w, "  (%s)", c.Error)
		}
		fmt.Fprintln(w)
		for _, s := range c.Servers {
			fmt.Fprintf(w, "    %-24s %-7s %s", s.Name, s.Transport, commandLine(s))
			if len(s.EnvKeys) > 0 {
				fmt.Fprintf(w, "  env:{%s}", strings.Join(s.EnvKeys, ","))
			}
			if s.Source != "" {
				fmt.Fprintf(w, "  src:%s", s.Source)
				if s.SourceCount > 0 {
					fmt.Fprintf(w, " +%d", s.SourceCount)
				}
			}
			if s.Disabled {
				fmt.Fprint(w, "  [disabled]")
			}
			if len(s.Tools) > 0 {
				fmt.Fprintf(w, "  tools:%d", len(s.Tools))
			}
			fmt.Fprintln(w)
		}
	}
	fmt.Fprintf(w, "\n%d config(s) with servers, %d missing, %d unreadable/parse errors, %d server(s)\n",
		found, missing, broken, len(res.Servers))
	for _, n := range res.Notes {
		fmt.Fprintf(w, "note: %s\n", n)
	}
}

func commandLine(s Server) string {
	parts := []string{}
	if s.Command != "" {
		parts = append(parts, s.Command)
	}
	parts = append(parts, s.Args...)
	if s.URL != "" {
		parts = append(parts, s.URL)
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " ")
}

func cmdAudit(args []string, stdout, stderr io.Writer) int {
	var jsonOut *bool
	var rulesPath, root *string
	var demo *bool
	_, ok := parseFlags("audit", args, stderr, func(fs *flag.FlagSet) {
		jsonOut = fs.Bool("json", false, "emit JSON")
		rulesPath = fs.String("rules", "", "rules file (default: embedded rules.json)")
		root = fs.String("root", "", "scan a fake home tree instead of the real machine")
		demo = fs.Bool("demo", false, "use embedded demo fixtures instead of real configs")
	})
	if !ok {
		return 2
	}
	rules, err := LoadRules(*rulesPath)
	if err != nil {
		fmt.Fprintf(stderr, "mcp-lint audit: %v\n", err)
		return 2
	}
	res := Scan(selectEnv(*root, *demo))
	audits := Audit(res, rules)
	if *jsonOut {
		return writeJSON(stdout, stderr, audits)
	}
	printAudit(stdout, rules, audits)
	return 0
}

func printAudit(w io.Writer, rules Rules, audits []ServerAudit) {
	fmt.Fprintf(w, "mcp-lint audit  rules=%s\n\n", rules.Source)
	for _, a := range audits {
		fmt.Fprintf(w, "%s/%s  risk=%s  transport=%s", a.Client, a.Name, a.Risk, a.Transport)
		if a.Disabled {
			fmt.Fprint(w, "  [disabled in config]")
		}
		fmt.Fprintf(w, "\n  config: %s\n", a.ConfigPath)
		if len(a.Capabilities) == 0 {
			fmt.Fprintln(w, "  capabilities: unknown")
		} else {
			fmt.Fprintf(w, "  capabilities: %s\n", strings.Join(a.Capabilities, ", "))
		}
		for _, e := range a.Evidence {
			fmt.Fprintf(w, "  evidence: %s <= %s (%s)\n", e.Capability, e.Source, e.Detail)
		}
		for _, t := range a.Tools {
			src := t.Source
			if t.Source == ToolHitRule {
				src = "rule: " + t.Detail
			}
			fmt.Fprintf(w, "  tool: %s [%s] caps=%s\n", t.Name, src, strings.Join(t.Capabilities, ","))
		}
		fmt.Fprintln(w)
	}
}

func cmdReport(args []string, stdout, stderr io.Writer) int {
	var outPath, rulesPath, root *string
	var demo *bool
	_, ok := parseFlags("report", args, stderr, func(fs *flag.FlagSet) {
		outPath = fs.String("out", "", "write markdown to FILE")
		rulesPath = fs.String("rules", "", "rules file (default: embedded rules.json)")
		root = fs.String("root", "", "scan a fake home tree instead of the real machine")
		demo = fs.Bool("demo", false, "use embedded demo fixtures instead of real configs")
	})
	if !ok {
		return 2
	}
	rules, err := LoadRules(*rulesPath)
	if err != nil {
		fmt.Fprintf(stderr, "mcp-lint report: %v\n", err)
		return 2
	}
	res := Scan(selectEnv(*root, *demo))
	md := RenderMarkdown(res, Audit(res, rules))
	if *outPath == "" {
		fmt.Fprint(stdout, md)
		return 0
	}
	if err := os.WriteFile(*outPath, []byte(md), 0o644); err != nil {
		fmt.Fprintf(stderr, "mcp-lint report: write %s: %v\n", *outPath, err)
		return 2
	}
	fmt.Fprintf(stdout, "wrote %s (%d bytes)\n", *outPath, len(md))
	return 0
}

// Hit is one ci gate violation.
type Hit struct {
	Client     string `json:"client"`
	Server     string `json:"server"`
	Capability string `json:"capability"`
	Risk       string `json:"risk"`
	ConfigPath string `json:"configPath,omitempty"`
}

// CheckGate returns every (server, capability) pair that trips the gate.
func CheckGate(audits []ServerAudit, failOn []string) []Hit {
	want := map[string]bool{}
	for _, c := range failOn {
		want[c] = true
	}
	var hits []Hit
	for _, a := range audits {
		for _, cap := range a.Capabilities {
			if want[cap] {
				hits = append(hits, Hit{
					Client:     a.Client,
					Server:     a.Name,
					Capability: cap,
					Risk:       a.Risk,
					ConfigPath: a.ConfigPath,
				})
			}
		}
	}
	return hits
}

// ParseCapabilities parses "fs.write,shell" into a deduped, validated list.
func ParseCapabilities(s string) ([]string, error) {
	known := map[string]bool{}
	for _, c := range KnownCapabilities {
		known[c] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, raw := range strings.Split(s, ",") {
		cap := strings.ToLower(strings.TrimSpace(raw))
		if cap == "" || seen[cap] {
			continue
		}
		if !known[cap] {
			return nil, fmt.Errorf("unknown capability %q (known: %s)", cap, strings.Join(KnownCapabilities, ", "))
		}
		seen[cap] = true
		out = append(out, cap)
	}
	return out, nil
}

func cmdCI(args []string, stdout, stderr io.Writer) int {
	var jsonOut *bool
	var failOn, rulesPath, root *string
	_, ok := parseFlags("ci", args, stderr, func(fs *flag.FlagSet) {
		jsonOut = fs.Bool("json", false, "emit JSON hits")
		failOn = fs.String("fail-on", "fs.write,shell,destructive", "comma-separated capabilities that fail the gate")
		rulesPath = fs.String("rules", "", "rules file (default: embedded rules.json)")
		root = fs.String("root", "", "scan a fake home tree instead of the real machine")
	})
	if !ok {
		return 2
	}
	caps, err := ParseCapabilities(*failOn)
	if err != nil {
		fmt.Fprintf(stderr, "mcp-lint ci: %v\n", err)
		return 2
	}
	rules, err := LoadRules(*rulesPath)
	if err != nil {
		fmt.Fprintf(stderr, "mcp-lint ci: %v\n", err)
		return 2
	}
	res := Scan(envFromRoot(*root))
	hits := CheckGate(Audit(res, rules), caps)

	for _, h := range hits {
		fmt.Fprintf(stderr, "mcp-lint ci: FAIL %s/%s capability=%s risk=%s config=%s\n",
			h.Client, h.Server, h.Capability, h.Risk, h.ConfigPath)
	}
	if *jsonOut {
		payload := struct {
			FailOn []string `json:"failOn"`
			Hits   []Hit    `json:"hits"`
		}{FailOn: caps, Hits: hits}
		if hits == nil {
			payload.Hits = []Hit{}
		}
		if code := writeJSON(stdout, stderr, payload); code != 0 {
			return code
		}
	} else {
		fmt.Fprintf(stdout, "gate: fail-on=%s hits=%d\n", strings.Join(caps, ","), len(hits))
	}
	if len(hits) > 0 {
		return 1
	}
	return 0
}

func writeJSON(stdout, stderr io.Writer, v any) int {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "mcp-lint: marshal: %v\n", err)
		return 2
	}
	fmt.Fprintf(stdout, "%s\n", data)
	return 0
}
