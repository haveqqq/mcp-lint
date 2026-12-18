package main

import (
	"fmt"
	"sort"
	"strings"
)

// RenderMarkdown builds the human-readable report. Deterministic: no timestamps.
func RenderMarkdown(res ScanResult, audits []ServerAudit) string {
	var b strings.Builder
	b.WriteString("# mcp-lint report\n\n")
	b.WriteString("只读扫描报告：只解析配置文件，不启动任何 MCP server，也不读取或打印 env 值。\n\n")
	fmt.Fprintf(&b, "- Home: `%s`\n- Project: `%s`\n\n", res.Home, res.Cwd)

	b.WriteString("## 配置发现\n\n")
	b.WriteString("| Client | Path | Status | 说明 |\n| --- | --- | --- | --- |\n")
	for _, c := range res.Clients {
		note := c.Error
		if note == "" && len(c.Servers) > 0 {
			note = fmt.Sprintf("%d server(s)", len(c.Servers))
		}
		fmt.Fprintf(&b, "| %s | `%s` | %s | %s |\n", c.Client, c.Path, c.Status, cell(note))
	}

	b.WriteString("\n## 服务器与能力\n\n")
	b.WriteString("| Client | Server | Transport | Capabilities | 依据 (Evidence) | Risk | 声明位置 | Config |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, a := range audits {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | `%s` |\n",
			a.Client, a.Name, dash(a.Transport), capsCell(a), evidenceCell(a), a.Risk, dash(a.Source), a.ConfigPath)
	}

	counts := map[string]int{}
	for _, a := range audits {
		for _, cap := range a.Capabilities {
			counts[cap]++
		}
	}
	b.WriteString("\n## 能力统计\n\n| Capability | Servers |\n| --- | --- |\n")
	keys := make([]string, 0, len(counts))
	for cap := range counts {
		keys = append(keys, cap)
	}
	sort.Strings(keys)
	for _, cap := range keys {
		fmt.Fprintf(&b, "| %s | %d |\n", cap, counts[cap])
	}

	var unknown []string
	for _, a := range audits {
		if a.Risk == RiskUnknown {
			unknown = append(unknown, fmt.Sprintf("- %s/%s (`%s`)", a.Client, a.Name, a.ConfigPath))
		}
	}
	b.WriteString("\n## 未分类（unknown）\n\n")
	if len(unknown) == 0 {
		b.WriteString("无：所有 server 至少命中一条规则或名称启发。\n")
	} else {
		b.WriteString(strings.Join(unknown, "\n") + "\n")
	}

	var unclassifiedTools []string
	for _, a := range audits {
		for _, t := range a.Tools {
			if t.Source == ToolHitUnknown {
				unclassifiedTools = append(unclassifiedTools, fmt.Sprintf("- %s/%s → `%s`", a.Client, a.Name, t.Name))
			}
		}
	}
	b.WriteString("\n## 未分类工具（unknown）\n\n")
	if len(unclassifiedTools) == 0 {
		b.WriteString("无。\n")
	} else {
		b.WriteString(strings.Join(unclassifiedTools, "\n") + "\n")
	}

	b.WriteString("\n## 已知局限\n\n")
	b.WriteString("- tool 级依据只来自客户端自带的只读 tool 缓存（例如 pi 的 `mcp-cache.json`）；没有缓存时只按 server 名/命令/参数匹配。\n")
	b.WriteString("- 名称启发是整词匹配，不猜同义词；匹配不到即 unknown，不做猜测。\n")
	b.WriteString("- env 值从不读取不进输出，但写在 `args` 里的内联凭据不在 v0 覆盖范围内。\n")
	if len(res.Notes) > 0 {
		b.WriteString("- 扫描备注：\n")
		for _, n := range res.Notes {
			fmt.Fprintf(&b, "  - %s\n", n)
		}
	}
	return b.String()
}

func capsCell(a ServerAudit) string {
	if len(a.Capabilities) == 0 {
		return "unknown"
	}
	return strings.Join(a.Capabilities, ", ")
}

func evidenceCell(a ServerAudit) string {
	if len(a.Evidence) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(a.Evidence))
	for _, e := range a.Evidence {
		parts = append(parts, fmt.Sprintf("%s←%s", e.Capability, e.Source))
	}
	return strings.Join(parts, "; ")
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// cell keeps markdown table rows intact.
func cell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}
