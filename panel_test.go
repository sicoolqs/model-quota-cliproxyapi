package main

import (
	"regexp"
	"strings"
	"testing"
)

// providerIcons 列出 runQuotaQueries 会下发的全部供应商标识（面板把 OpenCode Go/Zen 合并渲染为 opencode）；面板必须为每一个准备内联图标。
var providerIcons = []string{"glm", "deepseek", "opencode", "trae"}

var (
	imgTagPattern           = regexp.MustCompile(`<img\b[^>]*>`)
	imgSourcePattern        = regexp.MustCompile(`\bsrc="([^"]*)"`)
	externalTagPattern      = regexp.MustCompile(`(?i)<(?:link|iframe|object|embed)\b|<script\b[^>]*\bsrc\s*=`)
	anchorPattern           = regexp.MustCompile(`(?s)<a\b[^>]*>.*?</a>`)
	svgNamespacePattern     = regexp.MustCompile(`xmlns(?::[A-Za-z]+)?="https?://www\.w3\.org/[^"]*"`)
	absoluteURLPattern      = regexp.MustCompile(`https?://`)
	protocolRelativePattern = regexp.MustCompile(`["'(]\s*//`)
	iconsBlockPattern       = regexp.MustCompile("(?s)\\bconst ICONS\\s*=\\s*\\{(.*?)\\n\\};")
	iconsKeyPattern         = regexp.MustCompile(`(?m)^[ \t]*(?:"([^"]+)"|([A-Za-z_$][A-Za-z0-9_$]*))[ \t]*:[ \t]*`)
	inlineIconPattern       = regexp.MustCompile("^[\"'`]?(?:<svg\\b|<img\\b[^>]*\\bsrc=\"data:image/)")
	iconsAliasPattern       = regexp.MustCompile(`ICONS\[["']([^"']+)["']\]\s*=\s*ICONS\[["']([^"']+)["']\]\s*;`)
)

// TestPanelIconsAreEmbedded 锁定面板图标的内嵌约束（AGENTS.md「图标内嵌规范」）：
// 面板页面经 go:embed 编入动态库，页面里的图标必须全部随页面内联——矢量用内联 <svg>，
// 位图用 data URL——不得加载任何外部资源（GitHub raw、CDN、图床、外链字体与图标库）。
func TestPanelIconsAreEmbedded(t *testing.T) {
	pageBytes, err := resourceFS.ReadFile("resources/index.html")
	if err != nil {
		t.Fatalf("读取面板页面失败: %v", err)
	}
	if problems := panelIconProblems(string(pageBytes)); len(problems) != 0 {
		t.Errorf("面板违反图标内嵌规范：\n%s", strings.Join(problems, "\n"))
	}
}

// TestPanelIconRulesDetectViolations 用最小违规样例逐条验证规则确实会触发，避免守卫形同虚设。
func TestPanelIconRulesDetectViolations(t *testing.T) {
	const compliant = "const ICONS = {\n" +
		"  glm: `<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>`,\n" +
		"  deepseek: `<svg></svg>`,\n" +
		"  \"opencode-go\": `<svg></svg>`,\n" +
		"  trae: `<img src=\"data:image/png;base64,AAAA\">`,\n" +
		"};\nICONS['opencode'] = ICONS['opencode-go'];\nICONS['opencode-zen'] = ICONS['opencode-go'];\n" +
		"<a href=\"https://github.com/example/plugin\">source</a>\n"
	if problems := panelIconProblems(compliant); len(problems) != 0 {
		t.Fatalf("合规样例不应报错，得到：\n%s", strings.Join(problems, "\n"))
	}

	// 涉及图标表本身的样例不能叠加在合规图标表之后：检查只读取页面里的第一个图标表。
	cases := []struct {
		name    string
		page    string
		problem string
	}{
		{"外链位图", compliant + `<img src="https://cdn.example/glm.png">`, "非内嵌图片"},
		{"同源位图文件", compliant + `<img src="/static/glm.png">`, "非内嵌图片"},
		{"外链样式表", compliant + `<link rel="stylesheet" href="https://fonts.example/ui.css">`, "外部资源标签"},
		{"外链脚本", compliant + `<script src="https://cdn.example/icons.js"></script>`, "外部资源标签"},
		{"CSS 外链图标", compliant + `<div style="background-image:url(https://cdn.example/glm.svg)"></div>`, "外部网址"},
		{"协议相对网址", compliant + `<div style="background-image:url(//cdn.example/glm.svg)"></div>`, "协议相对网址"},
		{"CSS import", compliant + `<style>@import url(icon.css);</style>`, "@import"},
		{"图标表缺失", "<p>panel</p>\n", "找不到 ICONS 图标表"},
		{"图标表外链", "const ICONS = {\n  glm: \"https://cdn.example/glm.svg\",\n};\n", `ICONS["glm"] 不是内联图标`},
		{"缺少供应商图标", "const ICONS = {\n  glm: `<svg></svg>`,\n};\n", `供应商 "deepseek" 没有内联图标`},
	}
	for _, testCase := range cases {
		problems := strings.Join(panelIconProblems(testCase.page), "\n")
		if !strings.Contains(problems, testCase.problem) {
			t.Errorf("%s：期望报错包含 %q，得到：\n%s", testCase.name, testCase.problem, problems)
		}
	}
}

// panelIconProblems 检查面板页面是否满足图标内嵌约束，返回全部违规说明；空切片表示通过。
func panelIconProblems(page string) []string {
	var problems []string

	// 1. 位图只能是内嵌的 data URL。
	for _, tag := range imgTagPattern.FindAllString(page, -1) {
		source := imgSourcePattern.FindStringSubmatch(tag)
		if source == nil || !strings.HasPrefix(source[1], "data:image/") {
			problems = append(problems, "面板存在非内嵌图片 "+shorten(tag)+"：<img> 的 src 必须是 data:image/… data URL")
		}
	}

	// 2. 不得通过标签引入外部样式表、脚本、字体或子页面。
	if tag := externalTagPattern.FindString(page); tag != "" {
		problems = append(problems, "面板不得引入外部资源标签 "+shorten(tag))
	}

	// 3. 除导航链接与 SVG 命名空间声明外，页面任何位置都不得出现外部网址。
	rest := svgNamespacePattern.ReplaceAllString(anchorPattern.ReplaceAllString(page, ""), "")
	for _, location := range absoluteURLPattern.FindAllStringIndex(rest, -1) {
		problems = append(problems, "面板引用了外部网址 "+snippet(rest, location[0])+"：图标与静态资源必须内嵌")
	}
	for _, location := range protocolRelativePattern.FindAllStringIndex(rest, -1) {
		problems = append(problems, "面板引用了协议相对网址 "+snippet(rest, location[0])+"：图标与静态资源必须内嵌")
	}
	if strings.Contains(rest, "@import") {
		problems = append(problems, "面板不得使用 @import 引入外部样式")
	}

	// 4. 每个供应商卡片都有内联图标。
	iconsBlock := iconsBlockPattern.FindStringSubmatch(page)
	if iconsBlock == nil {
		return append(problems, "找不到 ICONS 图标表；若重构了图标表，请同步更新本测试")
	}
	inline := map[string]bool{}
	keyIndexes := iconsKeyPattern.FindAllStringSubmatchIndex(iconsBlock[1], -1)
	if len(keyIndexes) == 0 {
		problems = append(problems, "ICONS 图标表为空")
	}
	for _, key := range keyIndexes {
		// 带引号的键命中第 1 组，裸标识符命中第 2 组；未参与匹配的组下标为 -1。
		name := ""
		if key[2] >= 0 {
			name = iconsBlock[1][key[2]:key[3]]
		} else {
			name = iconsBlock[1][key[4]:key[5]]
		}
		if !inlineIconPattern.MatchString(iconsBlock[1][key[1]:]) {
			problems = append(problems, "ICONS[\""+name+"\"] 不是内联图标：必须以 <svg 或 <img src=\"data:image/…\" 开头")
			continue
		}
		inline[name] = true
	}
	for _, alias := range iconsAliasPattern.FindAllStringSubmatch(page, -1) {
		if inline[alias[2]] {
			inline[alias[1]] = true
		}
	}
	for _, provider := range providerIcons {
		if !inline[provider] {
			problems = append(problems, "供应商 \""+provider+"\" 没有内联图标")
		}
	}
	return problems
}

// shorten 截断过长的标签（内嵌位图的 data URL 很长），只保留足以定位问题的开头。
func shorten(text string) string {
	if len(text) > 120 {
		return text[:120] + "…"
	}
	return text
}

// snippet 取命中位置附近的一小段原文，便于定位违规的外部网址。
func snippet(text string, index int) string {
	start := max(index-40, 0)
	end := min(index+80, len(text))
	return text[start:end]
}
