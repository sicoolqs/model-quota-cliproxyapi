package main

import (
	"regexp"
	"strings"
	"testing"
)

// emptyStatePattern 匹配空状态节点的当前文本。
var emptyStatePattern = regexp.MustCompile(`(?s)<div\s+id="empty-state"[^>]*>(.*?)</div>`)

// TestPanelEmptyStateTextIsNotLoading 锁定空状态文案：
// 空状态表示「查询成功但没有可展示条目」，不能写成「正在获取数据...」——
// 否则查询失败时页面会同时出现加载提示和错误提示，看起来像卡住。
func TestPanelEmptyStateTextIsNotLoading(t *testing.T) {
	page := readPanel(t)
	match := emptyStatePattern.FindStringSubmatch(page)
	if match == nil {
		t.Fatal("找不到 #empty-state 节点；若重构了面板结构，请同步更新本测试")
	}
	text := strings.TrimSpace(match[1])
	if text == "" {
		t.Fatal("#empty-state 不能为空：加载中与空结果必须由不同文案区分")
	}
	for _, forbidden := range []string{"正在获取", "加载中", "Loading"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("#empty-state 的静态文案不应是加载提示（%q），得到 %q", forbidden, text)
		}
	}
	if !strings.Contains(text, "暂无") {
		t.Errorf("#empty-state 应说明没有可展示的数据，得到 %q", text)
	}
	// 加载提示只允许出现在脚本里，并且必须由 refresh() 写完后再撤掉。
	if !strings.Contains(page, "正在获取数据...") {
		t.Error("脚本里应保留加载提示文案，供 refresh() 在请求期间显示")
	}
	if !strings.Contains(page, "hint.style.display = 'none'") {
		t.Error("refresh() 必须在请求结束（成功或失败）后撤掉加载提示")
	}
}

// TestPanelRendersNoticeEntries 锁定退订信息态条目的渲染方式：
// 条目带 notice 时必须走灰色样式且不画进度条，badge 显示「未订阅」而不是告警色。
func TestPanelRendersNoticeEntries(t *testing.T) {
	page := readPanel(t)
	checks := []struct {
		name    string
		needle  string
		message string
	}{
		{"notice 行样式", "item.notice ? 'quota-row notice' : 'quota-row'", "notice 条目应使用独立的 quota-row notice 样式"},
		{"notice 灰底样式", ".quota-row.notice", "样式表应定义 .quota-row.notice"},
		{"notice badge", "badge.className = 'status-badge muted'", "退订时 badge 应使用灰色 muted 样式"},
		{"notice badge 文案", "badge.textContent = 'Go 未订阅'", "退订时 badge 应显示「Go 未订阅」"},
		{"合并卡片副标题", "provider === 'opencode' ? 'Go 套餐 · Zen 余额'", "合并卡片的副标题应说明 Go 套餐与 Zen 余额"},
	}
	for _, check := range checks {
		if !strings.Contains(page, check.needle) {
			t.Errorf("%s：面板缺少 %q", check.message, check.needle)
		}
	}
}

// TestPanelMergesOpenCodeCards 锁定 OpenCode Go 与 Zen 合并为一张标题为 opencode 的卡片，
// 卡内分别展示 Go 套餐与 Zen 余额，两者共用同一个 opencode_api_key。
func TestPanelMergesOpenCodeCards(t *testing.T) {
	page := readPanel(t)
	checks := []struct {
		name    string
		needle  string
		message string
	}{
		{"合并卡片键", "const OPENCODE_CARD_KEY = 'opencode';", "应定义合并卡片标识 opencode"},
		{"分组映射", "provider === 'opencode-go' || provider === 'opencode-zen' ? OPENCODE_CARD_KEY : provider", "Go 与 Zen 两个 provider 应映射到同一张卡片"},
		{"分组调用", "const key = cardGroupKey(entry.provider);", "渲染分组应走 cardGroupKey"},
		{"卡片标题", "provider === 'opencode' ? 'OpenCode'", "卡片标题应显示为 OpenCode"},
		{"高度收紧样式", ".provider-card.opencode-card", "合并卡片应使用更紧凑的样式降低高度"},
		{"Go 分区标题", "heading.textContent = 'Go 套餐'", "合并卡片应包含 Go 套餐分区"},
		{"Zen 分区标题", "heading.textContent = 'Zen 余额'", "合并卡片应包含 Zen 余额分区"},
		{"Go 条目过滤", "items.filter(i => i.provider === 'opencode-go')", "Go 分区应只渲染 Go 条目"},
		{"Zen 条目过滤", "items.filter(i => i.provider === 'opencode-zen')", "Zen 分区应只渲染 Zen 条目"},
		{"Trae 额度明细", "provider === 'trae' && item.detail", "Trae 条目在显示重置时间时也应显示 token 已用/总量"},
		{"Trae 明细缩短", "function shortenTraeDetail(detail)", "Trae 明细应缩短为「已用 x / y」"},
		{"Trae 明细正则", ".replace(/\\s+tokens[（(][^）)]*[）)]$/, '')", "应去掉 tokens 单位与百分比后缀"},
	}
	for _, check := range checks {
		if !strings.Contains(page, check.needle) {
			t.Errorf("%s：面板缺少 %q", check.message, check.needle)
		}
	}
}

// readPanel 读取经 go:embed 编入动态库的面板页面。
func readPanel(t *testing.T) string {
	t.Helper()
	pageBytes, err := resourceFS.ReadFile("resources/index.html")
	if err != nil {
		t.Fatalf("读取面板页面失败: %v", err)
	}
	return string(pageBytes)
}
